package stoatcompat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/reqctx"
	"github.com/mst/charplatform/internal/store"
)

// newPlatformID mints a canonical hyphenated UUIDv4 for message rows, mirroring
// the api package's newID so in-memory values match read-back form.
func newPlatformID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

// resolveChannel maps a channel compat id to the caller's conversation,
// proving ownership in the same step. Unknown ids and foreign rooms both
// surface as 404 so room existence is not oracle-able across accounts.
func (f *Facade) resolveChannel(r *http.Request, u *domain.User) (*domain.Conversation, bool) {
	platformID, err := f.store.PlatformIDByCompatID(r.Context(), "channel", r.PathValue("id"))
	if err != nil {
		return nil, false
	}
	conv, err := f.store.ConversationForUser(r.Context(), u.ID, platformID)
	if err != nil {
		return nil, false
	}
	return conv, true
}

// msgProjector caches character cards across one projection batch so history
// windows do not pay a lookup per message.
type msgProjector struct {
	f          *Facade
	ctx        context.Context
	u          *domain.User
	selfCompat string
	conv       *domain.Conversation
	chars      map[string]domain.Character
	// variants is the conversation's take state, loaded in one query per
	// projection batch. Nil means the caller does not need it.
	variants map[string]store.MessageVariantState
	// lastAssistantID is the only message that may be re-rolled.
	lastAssistantID string
}

// withVariants loads take metadata for the whole conversation: which takes
// exist, which is visible, and which message can be re-rolled. Two queries for
// a batch, rather than a lookup per message.
func (p *msgProjector) withVariants() error {
	if p.variants != nil {
		return nil
	}
	states, err := p.f.store.ConversationVariants(p.ctx, p.conv.ID)
	if err != nil {
		return err
	}
	p.variants = states
	last, err := p.f.store.LastAssistantMessage(p.ctx, p.u.ID, p.conv.ID)
	if err != nil {
		return err
	}
	if last != nil {
		p.lastAssistantID = last.ID
	}
	return nil
}

// attachVariants describes a message's takes on the wire: how many exist, which
// one this is, and whether it can be re-rolled. The client steps between takes
// with these alone, without refetching the transcript.
//
// Group and take ids are protocol ids like every other id on this wire: the
// variant group is itself a message, so it has a compat id and nothing about the
// store leaks.
func (p *msgProjector) attachVariants(dto map[string]any, m domain.Message) error {
	if p.variants == nil {
		return nil
	}
	if m.ID == p.lastAssistantID {
		dto["can_regenerate"] = true
	}
	// The group is looked up by membership rather than read off the row: a
	// message reloaded on its own -- switched back into view, fetched singly --
	// has no group column populated, and it still has to report its place among
	// its takes.
	group := ""
	for candidate, state := range p.variants {
		if state.Index(m.ID) >= 0 {
			group = candidate
			break
		}
	}
	if group == "" {
		return nil
	}
	state := p.variants[group]
	if len(state.IDs) < 2 {
		// A lone take is not a choice; nothing to offer.
		return nil
	}
	takes := make([]string, 0, len(state.IDs))
	for _, id := range state.IDs {
		compat, err := p.f.messageCompatID(p.ctx, p.u.ID, p.conv.ID, id)
		if err != nil {
			return err
		}
		takes = append(takes, compat)
	}
	group, err := p.f.messageCompatID(p.ctx, p.u.ID, p.conv.ID, state.Group)
	if err != nil {
		return err
	}
	dto["variant_group"] = group
	dto["variant_ids"] = takes
	dto["variant_index"] = state.Index(m.ID)
	dto["variant_count"] = len(takes)
	return nil
}

func (f *Facade) projectorFor(ctx context.Context, u *domain.User, selfCompat string, conv *domain.Conversation) *msgProjector {
	return &msgProjector{f: f, ctx: ctx, u: u, selfCompat: selfCompat, conv: conv, chars: map[string]domain.Character{}}
}

func (p *msgProjector) char(id string) (domain.Character, error) {
	if c, ok := p.chars[id]; ok {
		return c, nil
	}
	c, err := p.f.store.CharacterForUser(p.ctx, p.u.ID, id)
	if err != nil {
		return domain.Character{}, err
	}
	p.chars[id] = *c
	return *c, nil
}

// project renders one transcript row as a Stoat Message. Author identity is
// the privacy hinge: human turns name the caller, character turns name the
// character-user (with a masquerade carrying the display name), and nothing
// else — no prompts, no model names, no internal ids.
func (p *msgProjector) project(m domain.Message, withUser bool) (map[string]any, error) {
	id, err := p.f.messageCompatID(p.ctx, p.u.ID, p.conv.ID, m.ID)
	if err != nil {
		return nil, err
	}
	chID, err := p.f.store.CompatID(p.ctx, "channel", p.conv.ID, p.f.now())
	if err != nil {
		return nil, err
	}
	dto := map[string]any{
		"_id":     id,
		"channel": chID,
		// Stored content predates macro substitution, so {{user}} appears in
		// transcripts written before the generation path started expanding
		// it. Resolve it here, at the boundary where raw text becomes a client
		// payload, so the reader never sees a literal token.
		"content":   expandDisplayMacros(m.Content, p.u),
		"mentions":  []string{},
		"pinned":    m.Pinned,
		"reactions": map[string][]string{},
	}
	// The nonce lets the client match a confirmed message back to its
	// outbox entry: without it the "sending" row and the broadcast row
	// render side by side until the send call itself returns.
	if m.ClientNonce != nil && *m.ClientNonce != "" {
		dto["nonce"] = *m.ClientNonce
	}
	if m.EditedAt != nil {
		dto["edited"] = m.EditedAt.UTC().Format(time.RFC3339)
	}
	author := p.selfCompat
	var authorDTO map[string]any
	if m.CharacterID != nil && *m.CharacterID != "" {
		c, err := p.char(*m.CharacterID)
		if err != nil {
			return nil, err
		}
		cu, err := p.f.store.CompatID(p.ctx, "character-user", c.ID, p.f.now())
		if err != nil {
			return nil, err
		}
		author = cu
		dto["masquerade"] = map[string]any{"name": c.Name}
		if withUser {
			authorDTO, _, err = p.f.charUserDTO(p.ctx, p.selfCompat, c)
			if err != nil {
				return nil, err
			}
		}
	} else if withUser {
		authorDTO, _, err = p.f.selfDTO(p.ctx, p.u)
		if err != nil {
			return nil, err
		}
	}
	dto["author"] = author
	if withUser {
		dto["user"] = authorDTO
	}
	if len(m.Replies) > 0 {
		replies := make([]string, 0, len(m.Replies))
		for _, target := range m.Replies {
			compat, err := p.f.messageCompatID(p.ctx, p.u.ID, p.conv.ID, target)
			if err != nil {
				return nil, err
			}
			replies = append(replies, compat)
		}
		dto["replies"] = replies
	}
	// Reaction rows name platform user ids; the wire form must name protocol
	// users instead, so translate (only the caller can react) and drop
	// anything unrecognised rather than leaking storage ids.
	reacts, err := p.f.store.Reactions(p.ctx, p.u.ID, p.conv.ID, m.ID)
	if err != nil {
		return nil, err
	}
	if len(reacts) > 0 {
		mapped := map[string][]string{}
		for emoji, reactors := range reacts {
			for _, reactor := range reactors {
				if reactor == p.u.ID {
					mapped[emoji] = append(mapped[emoji], p.selfCompat)
				}
			}
		}
		if len(mapped) > 0 {
			dto["reactions"] = mapped
		}
	}
	if err := p.attachVariants(dto, m); err != nil {
		return nil, err
	}
	return dto, nil
}

// emit pushes one typed event carrying a projected message to every live
// socket of the room owner.
func (f *Facade) emit(ctx context.Context, u *domain.User, selfCompat string, conv *domain.Conversation, m domain.Message, typ string) {
	p := f.projectorFor(ctx, u, selfCompat, conv)
	if m.Role == domain.RoleAssistant {
		if err := p.withVariants(); err != nil {
			f.log.Error("stoatcompat variant metadata", "err", err)
		}
	}
	dto, err := p.project(m, true)
	if err != nil {
		f.log.Error("stoatcompat project event", "err", err)
		return
	}
	dto["type"] = typ
	payload, err := json.Marshal(dto)
	if err != nil {
		f.log.Error("stoatcompat marshal event", "err", err)
		return
	}
	f.hub.Broadcast(selfCompat, func(ws *websocket.Conn) error {
		return ws.Write(ctx, websocket.MessageText, payload)
	})
}

// --- history -------------------------------------------------------------

// clampLimit parses a page size, tolerating stray punctuation: the client's
// HTTP layer appends its own "?" to a path that already has a query string, so
// the last parameter can arrive as e.g. "24?". Strict parsing there silently
// falls back to the default and hands every page the same rows.
func clampLimit(v string, def int) int {
	n := looseInt(v)
	if n <= 0 {
		return def
	}
	if n > 100 {
		return 100
	}
	return n
}

// reverseAnchor maps a message compat id from the query string back to its
// platform id. Empty stays empty; unknown ids are a 404, not silent truncation.
func (f *Facade) reverseAnchor(ctx context.Context, compat string) (string, error) {
	if compat == "" {
		return "", nil
	}
	return f.store.PlatformIDByCompatID(ctx, "message", compat)
}

func (f *Facade) handleListMessages(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	before, err := f.reverseAnchor(ctx, q.Get("before"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	after, err := f.reverseAnchor(ctx, q.Get("after"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	nearby, err := f.reverseAnchor(ctx, q.Get("nearby"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	sort := q.Get("sort")
	if sort == "" {
		sort = "Latest"
	}
	msgs, err := f.store.ChannelMessages(ctx, u.ID, conv.ID, store.ChannelMessageQuery{
		Limit:  clampLimit(q.Get("limit"), 50),
		Before: before,
		After:  after,
		Nearby: nearby,
		Sort:   sort,
	})
	if err != nil {
		f.fail(w, "list messages", err)
		return
	}
	withUser := q.Get("include_users") == "true"
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	p := f.projectorFor(ctx, u, self, conv)
	// Take metadata is per conversation, so one load covers the whole page and
	// the transcript can show which replies have alternatives.
	if err := p.withVariants(); err != nil {
		f.fail(w, "variant metadata", err)
		return
	}
	out := make([]any, 0, len(msgs))
	seenUsers := map[string]any{}
	for _, m := range msgs {
		dto, err := p.project(m, withUser)
		if err != nil {
			f.fail(w, "project message", err)
			return
		}
		out = append(out, dto)
		if author, ok := dto["user"].(map[string]any); ok {
			seenUsers[author["_id"].(string)] = author
		}
	}
	if !withUser {
		writeJSON(w, http.StatusOK, out)
		return
	}
	// The client's hydration path for history expects the bundled shape, so
	// authors are collected exactly like the search endpoint does.
	users := make([]any, 0, len(seenUsers))
	for _, author := range seenUsers {
		users = append(users, author)
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out, "users": users})
}

func (f *Facade) handleGetMessage(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	m, err := f.store.MessageForUser(ctx, u.ID, conv.ID, platformID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	p := f.projectorFor(ctx, u, self, conv)
	if err := p.withVariants(); err != nil {
		f.log.Error("stoatcompat variant metadata", "err", err)
	}
	dto, err := p.project(*m, true)
	if err != nil {
		f.fail(w, "project message", err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// --- send ----------------------------------------------------------------

type sendRequest struct {
	Content string `json:"content"`
	Nonce   string `json:"nonce"`
	Replies []struct {
		ID      string `json:"id"`
		Mention bool   `json:"mention"`
	} `json:"replies"`
}

// handleSendMessage persists the caller's turn, produces the room's replies,
// and returns the persisted user message. Generation runs synchronously so a
// 402 quota refusal or a backend failure maps to the send itself; on failure
// the just-written user turn is retracted so a send is always a full turn or
// nothing visible.
func (f *Facade) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	var req sendRequest
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidMessage")
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" || len([]rune(content)) > 4000 {
		compatErr(w, http.StatusBadRequest, "InvalidMessage")
		return
	}
	nonce := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if nonce == "" {
		nonce = strings.TrimSpace(req.Nonce)
	}
	// The billing gate resolves a pricing tier from the caller's address, and the
	// generation interface has nowhere to pass one, so it travels on the context.
	ctx := reqctx.WithClientIP(r.Context(), peerIP(r))
	replies := make([]string, 0, len(req.Replies))
	for _, reply := range req.Replies {
		platformID, err := f.store.PlatformIDByCompatID(ctx, "message", reply.ID)
		if err != nil {
			compatErr(w, http.StatusNotFound, "UnknownMessage")
			return
		}
		replies = append(replies, platformID)
	}
	start := f.now()
	m := &domain.Message{
		ID:             newPlatformID(),
		ConversationID: conv.ID,
		Role:           domain.RoleUser,
		Content:        content,
		Replies:        replies,
	}
	if nonce != "" {
		m.ClientNonce = &nonce
	}
	if err := f.store.AddMessage(ctx, u.ID, m); err != nil {
		f.fail(w, "persist message", err)
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}

	if m.CreatedAt.Before(start) {
		// Nonce replay: the store returned the original row. Hand it back
		// without minting a second turn or a second round of replies.
		dto, err := f.projectorFor(ctx, u, self, conv).project(*m, true)
		if err != nil {
			f.fail(w, "project message", err)
			return
		}
		writeJSON(w, http.StatusOK, dto)
		return
	}
	f.emit(ctx, u, self, conv, *m, "Message")

	if err := f.generateReplies(ctx, w, u, self, conv, m); err != nil {
		if errors.Is(err, errQuotaAbort) {
			// Fan-out stopped early on quota: fall through and report the
			// accepted user turn normally. The missing replies are simply
			// absent; nothing was billed for them.
		} else {
			return // response already written
		}
	}
	dto, err := f.projectorFor(ctx, u, self, conv).project(*m, true)
	if err != nil {
		f.fail(w, "project message", err)
		return
	}
	writeJSON(w, http.StatusCreated, dto)
}

// generateReplies fans one turn out to every participant in roster order. Each
// reply sees the turns before it, is persisted on its own, and is broadcast
// as it lands so the client renders a live multi-speaker exchange. A quota
// refusal on the first reply aborts the whole send (the user turn is
// retracted); later failures leave the replies already produced in place.
func (f *Facade) generateReplies(ctx context.Context, w http.ResponseWriter, u *domain.User, self string, conv *domain.Conversation, userMsg *domain.Message) error {
	roster := []string{}
	if conv.Kind == domain.ConversationGroup {
		ids, err := f.store.ConversationParticipants(ctx, u.ID, conv.ID)
		if err != nil {
			f.fail(w, "group roster", err)
			_ = f.store.DeleteMessage(ctx, u.ID, conv.ID, userMsg.ID)
			return err
		}
		roster = ids
	} else if conv.CharacterID != nil && *conv.CharacterID != "" {
		roster = []string{*conv.CharacterID}
	}
	if len(roster) == 0 || f.gen == nil {
		return nil
	}
	chID, err := f.store.CompatID(ctx, "channel", conv.ID, f.now())
	if err != nil {
		f.fail(w, "channel compat id", err)
		_ = f.store.DeleteMessage(ctx, u.ID, conv.ID, userMsg.ID)
		return err
	}
	for i, charID := range roster {
		char, err := f.store.CharacterForUser(ctx, u.ID, charID)
		if err != nil {
			f.log.Error("stoatcompat roster character", "err", err)
			continue
		}
		speaker, err := f.store.CompatID(ctx, "character-user", char.ID, f.now())
		if err != nil {
			f.fail(w, "speaker compat id", err)
			_ = f.store.DeleteMessage(ctx, u.ID, conv.ID, userMsg.ID)
			return err
		}
		// Typing runs for the whole turn, with a heartbeat so the
		// indicator survives turns longer than the client's 4s window.
		// The opening frame is synchronous so ordering is exact.
		f.emitTyping(ctx, self, chID, speaker, "ChannelStartTyping")
		stopTyping := make(chan struct{})
		go f.holdTyping(ctx, self, chID, speaker, stopTyping)
		reply, err := f.generateOne(ctx, w, u, self, conv, char, userMsg, i == 0)
		close(stopTyping)
		f.emitTyping(ctx, self, chID, speaker, "ChannelStopTyping")
		if err != nil {
			return err // response already written
		}
		if reply == nil {
			// A non-fatal per-speaker failure (logged inside generateOne):
			// skip the turn, keep the replies already produced.
			continue
		}
		f.emit(ctx, u, self, conv, *reply, "Message")
	}
	return nil
}

// errQuotaAbort stops a group fan-out quietly after the response was already
// decided: earlier replies stand, later speakers are skipped, and the send
// resolves normally. Billing stays exact — refused turns are never debited.
var errQuotaAbort = errors.New("quota abort fan-out")

// retractTurn takes a just-persisted user turn back out of the transcript and
// tells the client so.
//
// The retraction was server-side only: the turn had already been broadcast as a
// Message before generation ran, so the client's transcript kept showing a turn
// the server had withdrawn. It vanished on the next history read, which made the
// same message look like it had been sent twice -- and it did get sent twice,
// because the refusal the client saw was an opaque failure rather than "you are
// out of coins".
func (f *Facade) retractTurn(ctx context.Context, userID, self string, conv *domain.Conversation, userMsg *domain.Message) {
	if err := f.store.DeleteMessage(ctx, userID, conv.ID, userMsg.ID); err != nil {
		f.log.Error("stoatcompat retract turn", "err", err)
		return
	}
	msgID, err := f.store.CompatID(ctx, "message", userMsg.ID, f.now())
	if err != nil {
		f.log.Error("stoatcompat retract turn compat id", "err", err)
		return
	}
	chID, err := f.store.CompatID(ctx, "channel", conv.ID, f.now())
	if err != nil {
		f.log.Error("stoatcompat retract turn channel id", "err", err)
		return
	}
	// `id`, not `_id`: the client's delete reader looks for `id`, which is the
	// same trap the explicit delete handler documents.
	payload, _ := json.Marshal(map[string]any{
		"type": "MessageDelete", "id": msgID, "channel": chID,
	})
	f.hub.Broadcast(self, func(ws *websocket.Conn) error {
		return ws.Write(ctx, websocket.MessageText, payload)
	})
}

// generateOne produces a single participant's reply against reloaded history
// so each speaker sees the turns before it.
//
//   - Quota refusal on the first speaker aborts the whole send: the user
//     turn is retracted and the caller gets 402.
//   - Quota refusal later stops the fan-out with errQuotaAbort: the replies
//     already produced stand and no further coins are spent.
//   - Any other failure on the first speaker withdraws the user turn and reports
//     the error, so a send is never left half-delivered. On later speakers one
//     drops out and the rest continue.
func (f *Facade) generateOne(ctx context.Context, w http.ResponseWriter, u *domain.User, self string, conv *domain.Conversation, char *domain.Character, userMsg *domain.Message, first bool) (*domain.Message, error) {
	history, err := f.store.ChannelMessages(ctx, u.ID, conv.ID, store.ChannelMessageQuery{
		Limit: 50, Sort: "Latest",
	})
	if err != nil {
		f.fail(w, "reply history", err)
		_ = f.store.DeleteMessage(ctx, u.ID, conv.ID, userMsg.ID)
		return nil, err
	}
	for a, b := 0, len(history)-1; a < b; a, b = a+1, b-1 {
		history[a], history[b] = history[b], history[a]
	}
	reply, err := f.gen.GenerateReply(ctx, u, conv, char, history)
	if err != nil {
		var quota *QuotaError
		if errors.As(err, &quota) && first {
			// Withdraw the turn from the transcript *and* from the client. The
			// send is all-or-nothing: a turn left on screen with no reply is
			// what made an out-of-coins refusal look like a duplicate message.
			f.retractTurn(ctx, u.ID, self, conv, userMsg)
			compatErr(w, http.StatusPaymentRequired, "InsufficientQuota")
			return nil, err
		}
		if errors.As(err, &quota) {
			f.log.Error("stoatcompat fan-out stopped by quota", "character", char.ID)
			return nil, errQuotaAbort
		}
		f.log.Error("stoatcompat generate reply", "character", char.ID, "err", err)
		// A backend failure on the only (or first) speaker is still a failed
		// send. Leaving the user turn on screen with nothing after it looks
		// identical to a half-delivered message, so withdraw it and report the
		// failure rather than answering 201 with an empty reply.
		if first {
			f.retractTurn(ctx, u.ID, self, conv, userMsg)
			f.fail(w, "generate reply", err)
			return nil, err
		}
		// Later speakers in a fan-out drop out quietly; the turns already
		// produced stand.
		return nil, nil
	}
	return reply, nil
}

// --- edit / delete ---------------------------------------------------------

func (f *Facade) handleEditMessage(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidMessage")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	// The store only lets a caller edit their own visible user turns;
	// character turns and foreign rows surface as 404, never as 403, so edit
	// capability is not oracle-able.
	m, err := f.store.EditMessage(ctx, u.ID, conv.ID, platformID, req.Content)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	f.emit(ctx, u, self, conv, *m, "MessageUpdate")
	dto, err := f.projectorFor(ctx, u, self, conv).project(*m, true)
	if err != nil {
		f.fail(w, "project message", err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (f *Facade) handleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	if err := f.store.DeleteMessage(ctx, u.ID, conv.ID, platformID); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	chID, err := f.store.CompatID(ctx, "channel", conv.ID, f.now())
	if err != nil {
		f.fail(w, "channel compat id", err)
		return
	}
	// `id`, not `_id`: the client's event reader looks for `id` here even though
	// Message events carry `_id`. Sending `_id` meant the removal never reached
	// the transcript and delete silently did nothing.
	payload, _ := json.Marshal(map[string]any{
		"type": "MessageDelete", "id": r.PathValue("msg"), "channel": chID,
	})
	f.hub.Broadcast(self, func(ws *websocket.Conn) error {
		return ws.Write(ctx, websocket.MessageText, payload)
	})
	writeJSON(w, http.StatusOK, map[string]any{})
}

// --- pins ------------------------------------------------------------------

func (f *Facade) handlePinMessage(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	if err := f.store.PinMessage(ctx, u.ID, conv.ID, platformID); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	m, err := f.store.MessageForUser(ctx, u.ID, conv.ID, platformID)
	if err != nil {
		f.fail(w, "reload pinned message", err)
		return
	}
	f.emit(ctx, u, self, conv, *m, "MessageUpdate")
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (f *Facade) handleUnpinMessage(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	if err := f.store.UnpinMessage(ctx, u.ID, conv.ID, platformID); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	m, err := f.store.MessageForUser(ctx, u.ID, conv.ID, platformID)
	if err != nil {
		f.fail(w, "reload unpinned message", err)
		return
	}
	f.emit(ctx, u, self, conv, *m, "MessageUpdate")
	writeJSON(w, http.StatusOK, map[string]any{})
}

// --- reactions ---------------------------------------------------------------

func (f *Facade) handleAddReaction(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	if err := f.store.AddReaction(ctx, u.ID, conv.ID, platformID, r.PathValue("emoji")); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	m, err := f.store.MessageForUser(ctx, u.ID, conv.ID, platformID)
	if err != nil {
		f.fail(w, "reload reacted message", err)
		return
	}
	f.emit(ctx, u, self, conv, *m, "MessageUpdate")
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (f *Facade) handleRemoveReaction(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	var req struct {
		RemoveAll bool `json:"remove_all"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	_ = dec.Decode(&req) // empty body means a single un-react
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	if err := f.store.RemoveReaction(ctx, u.ID, conv.ID, platformID, r.PathValue("emoji"), req.RemoveAll); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	m, err := f.store.MessageForUser(ctx, u.ID, conv.ID, platformID)
	if err != nil {
		f.fail(w, "reload unreacted message", err)
		return
	}
	f.emit(ctx, u, self, conv, *m, "MessageUpdate")
	writeJSON(w, http.StatusOK, map[string]any{})
}

// --- ack / search ------------------------------------------------------------

func (f *Facade) handleAck(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	ctx := r.Context()
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	// The store anchors reads to visible rows only, so acking a tombstone or
	// a foreign id fails closed here.
	if err := f.store.SetConversationRead(ctx, u.ID, conv.ID, platformID); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (f *Facade) handleSearchMessages(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	var req struct {
		Query        string `json:"query"`
		Pinned       bool   `json:"pinned"`
		Limit        int    `json:"limit"`
		Before       string `json:"before"`
		After        string `json:"after"`
		Sort         string `json:"sort"`
		IncludeUsers bool   `json:"include_users"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidSearch")
		return
	}
	ctx := r.Context()
	before, err := f.reverseAnchor(ctx, req.Before)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	after, err := f.reverseAnchor(ctx, req.After)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	msgs, err := f.store.ChannelSearch(ctx, u.ID, conv.ID, store.ChannelSearchQuery{
		Query: req.Query, PinnedOnly: req.Pinned, Limit: req.Limit,
		Before: before, After: after, Sort: req.Sort,
	})
	if err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidSearch")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	p := f.projectorFor(ctx, u, self, conv)
	out := make([]any, 0, len(msgs))
	seenUsers := map[string]any{}
	for _, m := range msgs {
		dto, err := p.project(m, req.IncludeUsers)
		if err != nil {
			f.fail(w, "project message", err)
			return
		}
		out = append(out, dto)
		if author, ok := dto["user"].(map[string]any); ok {
			seenUsers[author["_id"].(string)] = author
		}
	}
	users := make([]any, 0, len(seenUsers))
	for _, author := range seenUsers {
		users = append(users, author)
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out, "users": users})
}

// expandDisplayMacros resolves {{user}} in a stored message for a reader.
// {{char}} is left alone because it names the character, which is usually
// already visible in the UI as the bot's name, not the reader's name.
func expandDisplayMacros(content string, u *domain.User) string {
	if strings.TrimSpace(content) == "" {
		return content
	}
	name := ""
	if u.Username != nil {
		name = strings.TrimSpace(*u.Username)
	}
	if name == "" {
		if u.DisplayName != "" && !strings.Contains(u.DisplayName, "@") {
			name = u.DisplayName
		} else {
			name = "Friend"
		}
	}
	return strings.ReplaceAll(content, "{{user}}", name)
}
