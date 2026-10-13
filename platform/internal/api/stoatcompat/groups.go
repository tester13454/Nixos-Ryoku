package stoatcompat

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
)

// handleCreateGroup starts a group room over the caller's characters. The
// fork has no other way to open one: its native group modal targets friends
// and invites, neither of which exists here. Recipients are character-user
// compat ids — the only user handles the client holds — resolved against the
// caller's library so foreign characters fail closed.
func (f *Facade) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		Name       string   `json:"name"`
		Recipients []string `json:"recipients"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidGroup")
		return
	}
	ctx := r.Context()
	seen := map[string]bool{}
	ids := make([]string, 0, len(req.Recipients))
	names := make([]string, 0, len(req.Recipients))
	for _, compat := range req.Recipients {
		platformID, err := f.store.PlatformIDByCompatID(ctx, "character-user", compat)
		if err != nil {
			compatErr(w, http.StatusNotFound, "UnknownUser")
			return
		}
		if seen[platformID] {
			compatErr(w, http.StatusBadRequest, "InvalidGroup")
			return
		}
		seen[platformID] = true
		c, err := f.store.CharacterForUser(ctx, u.ID, platformID)
		if err != nil {
			compatErr(w, http.StatusNotFound, "UnknownUser")
			return
		}
		ids = append(ids, c.ID)
		names = append(names, c.Name)
	}
	if len(ids) == 0 {
		compatErr(w, http.StatusBadRequest, "InvalidGroup")
		return
	}
	// Group capacity (roster #9): 4 members free, +2 per capacity
	// purchase, hard cap 10. The owner's balance governs the group.
	bonus, berr := f.store.GroupCapacity(ctx, u.ID)
	if berr != nil {
		bonus = 0
	}
	maxMembers := 4 + bonus
	if len(ids) > maxMembers {
		compatErr(w, http.StatusPaymentRequired, "GroupCapacityExceeded")
		return
	}
	title := strings.TrimSpace(req.Name)
	if title == "" {
		title = strings.Join(names, ", ")
	}
	conv := &domain.Conversation{
		ID: newPlatformID(), UserID: u.ID, Kind: domain.ConversationGroup,
		CharacterIDs: ids, Title: title,
	}
	if err := f.store.CreateConversation(ctx, conv); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidGroup")
		return
	}
	dto, err := f.channelDTO(ctx, u.ID, *conv, ids[0], "", "", true)
	if err != nil {
		f.fail(w, "project group channel", err)
		return
	}
	writeJSON(w, http.StatusCreated, dto)
}
