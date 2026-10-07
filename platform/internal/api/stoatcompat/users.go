package stoatcompat

import (
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
)

// resolveUser maps a user compat id (or @me) to a projectable identity: the
// caller themselves or one of their character-users. Anything else is a 404,
// so account ids are not enumerable through this endpoint.
func (f *Facade) resolveUser(r *http.Request, u *domain.User) (self map[string]any, selfCompat string, char *domain.Character, ok bool) {
	ctx := r.Context()
	target := r.PathValue("id")
	selfCompat, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		return nil, "", nil, false
	}
	if target == "@me" || target == selfCompat {
		dto, _, err := f.selfDTO(ctx, u)
		if err != nil {
			return nil, "", nil, false
		}
		return dto, selfCompat, nil, true
	}
	platformID, err := f.store.PlatformIDByCompatID(ctx, "character-user", target)
	if err != nil {
		return nil, "", nil, false
	}
	c, err := f.store.CharacterForUser(ctx, u.ID, platformID)
	if err != nil {
		return nil, "", nil, false
	}
	dto, _, err := f.charUserDTO(ctx, selfCompat, *c)
	if err != nil {
		return nil, "", nil, false
	}
	return dto, selfCompat, c, true
}

func (f *Facade) handleGetUser(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	dto, _, _, ok := f.resolveUser(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownUser")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (f *Facade) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	_, _, char, ok := f.resolveUser(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownUser")
		return
	}
	// Profiles carry the public card blurb only. Personality, scenario, and
	// lorebook are prompt material and never cross this boundary.
	content := ""
	if char != nil {
		content = strings.TrimSpace(char.Description)
	}
	if content == "" {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"content": content})
}

// handleOpenDM returns the 1:1 room with a character-user, creating it when
// this is the first visit. The fork calls this from profile cards and member
// lists, so it is the front door of every direct room.
func (f *Facade) handleOpenDM(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	_, _, char, ok := f.resolveUser(r, u)
	if !ok || char == nil {
		compatErr(w, http.StatusNotFound, "UnknownUser")
		return
	}
	ctx := r.Context()
	convs, err := f.store.Conversations(ctx, u.ID, 200)
	if err != nil {
		f.fail(w, "list conversations", err)
		return
	}
	for _, c := range convs {
		if c.Kind == domain.ConversationDirect && c.CharacterID != nil && *c.CharacterID == char.ID {
			dto, err := f.channelDTO(ctx, u.ID, c, char.ID, char.Name, strings.TrimSpace(char.Description), false)
			if err != nil {
				f.fail(w, "project channel", err)
				return
			}
			writeJSON(w, http.StatusOK, dto)
			return
		}
	}
	conv := &domain.Conversation{
		ID: newPlatformID(), UserID: u.ID, CharacterID: &char.ID,
		Kind: domain.ConversationDirect, Title: char.Name,
	}
	if err := f.store.CreateConversation(ctx, conv); err != nil {
		f.fail(w, "create direct room", err)
		return
	}
	dto, err := f.channelDTO(ctx, u.ID, *conv, char.ID, char.Name, strings.TrimSpace(char.Description), false)
	if err != nil {
		f.fail(w, "project channel", err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleListDMs answers the DM index. This projection has no DM-typed
// channels (every room is a server text channel), so the honest answer is an
// empty list rather than a mistyped one.
func (f *Facade) handleListDMs(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.sessionUser(r); !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, []string{})
}

func (f *Facade) handleGetChannel(w http.ResponseWriter, r *http.Request) {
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
	owner, isGroup := roomFiling(conv)
	directName := ""
	directDesc := ""
	if !isGroup && owner != "" {
		if c, err := f.store.CharacterForUser(ctx, u.ID, owner); err == nil {
			directName = c.Name
			directDesc = strings.TrimSpace(c.Description)
		}
	}
	dto, err := f.channelDTO(ctx, u.ID, *conv, owner, directName, directDesc, isGroup)
	if err != nil {
		f.fail(w, "project channel", err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// roomFiling centralises the Ready/openDM/channel agreement on which server a
// room belongs to and whether it is a group room.
func roomFiling(conv *domain.Conversation) (owner string, isGroup bool) {
	if conv.Kind == domain.ConversationGroup {
		if len(conv.CharacterIDs) == 0 {
			return "", true
		}
		return conv.CharacterIDs[0], true
	}
	if conv.CharacterID != nil && *conv.CharacterID != "" {
		return *conv.CharacterID, false
	}
	return "", true
}

// handleChannelMembers lists the room's visible members: the caller plus the
// participating character-users. Server member entries in Ready already cover
// these ids; this endpoint serves the member-list panels that fetch lazily.
func (f *Facade) handleChannelMembers(w http.ResponseWriter, r *http.Request) {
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
	selfDTO, self, err := f.selfDTO(ctx, u)
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	out := []any{selfDTO}
	ids := []string{}
	if conv.Kind == domain.ConversationGroup {
		ids = conv.CharacterIDs
	} else if conv.CharacterID != nil {
		ids = []string{*conv.CharacterID}
	}
	for _, id := range ids {
		c, err := f.store.CharacterForUser(ctx, u.ID, id)
		if err != nil {
			continue
		}
		dto, _, err := f.charUserDTO(ctx, self, *c)
		if err != nil {
			f.fail(w, "project member", err)
			return
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, out)
}
