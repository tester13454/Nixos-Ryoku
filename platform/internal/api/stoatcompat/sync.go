package stoatcompat

import (
	"context"
	"net/http"
)

// handleSyncUnreads answers the fork's post-Ready unread sync. One entry per
// room that holds messages the caller has not marked read; rooms already
// caught up (or empty) are omitted so the client starts with a clean slate.
func (f *Facade) handleSyncUnreads(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	ctx := r.Context()
	convs, err := f.store.Conversations(ctx, u.ID, 200)
	if err != nil {
		f.fail(w, "list conversations", err)
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	// One entry per visible channel, carrying where the reader stopped.
	//
	// This used to list only the channels with something unread, and the client
	// treated a channel missing from the list as unread -- so on a fresh load
	// every channel that had ever been read still showed a badge. Returning the
	// read cursor for all of them is what lets the client compare it against each
	// channel's newest message and show a badge only where one is earned.
	out := []any{}
	for _, c := range convs {
		latest, err := f.store.LatestVisibleMessageID(ctx, u.ID, c.ID)
		if err != nil {
			f.fail(w, "latest message", err)
			return
		}
		if latest == "" {
			// Nothing has been said, so there is no read state to report.
			continue
		}
		cursor, err := f.store.ConversationReadCursor(ctx, u.ID, c.ID)
		if err != nil {
			f.fail(w, "read cursor", err)
			return
		}
		chID, err := f.store.CompatID(ctx, "channel", c.ID, f.now())
		if err != nil {
			f.fail(w, "channel compat id", err)
			return
		}
		var last any
		if cursor != "" {
			cur, err := f.messageCompatID(ctx, u.ID, c.ID, cursor)
			if err != nil {
				// A cursor we cannot resolve -- most often one left pointing at
				// a deleted message -- must never fail the whole sync. Skipping
				// reports the room as unread, and the client re-acknowledges.
				// Failing here instead left the user stuck on "Connecting".
				f.log.Debug("stoatcompat unread cursor unresolvable, skipping",
					"conversation", c.ID, "cursor", cursor, "err", err)
				continue
			}
			last = cur
		}
		out = append(out, map[string]any{
			"_id":      map[string]any{"channel": chID, "user": self},
			"last_id":  last,
			"mentions": []string{},
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// messageCompatID mints the protocol ID for a transcript row from the row's
// own creation time. Compat IDs are ULIDs, and the fork sorts history by
// embedded time, so minting with wall-clock-now would misorder any message
// first seen by an endpoint that only holds its id.
func (f *Facade) messageCompatID(ctx context.Context, userID, conversationID, messageID string) (string, error) {
	m, err := f.store.MessageForUser(ctx, userID, conversationID, messageID)
	if err != nil {
		return "", err
	}
	return f.store.CompatID(ctx, "message", m.ID, m.CreatedAt)
}
