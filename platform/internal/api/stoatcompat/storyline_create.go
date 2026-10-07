package stoatcompat

import (
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// handleServerCreateChannel turns "create channel" on a character's server into a
// new storyline.
//
// In this build each character is a server with one lane, so a second channel on
// that server is not a second room -- it is another story with the same character.
// The reference frontend's context menu offers "create channel" here, so rather
// than leave that action dead it is answered with the thing the reader meant: a
// fresh conversation that opens on the character's greeting.
//
// Group rooms are refused rather than silently answered with a one-on-one reset.
// Adding a lane to a group is a different feature, and doing the wrong thing
// quietly would be worse than saying no.
func (f *Facade) handleServerCreateChannel(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	ctx := r.Context()

	characterID, err := f.store.PlatformIDByCompatID(ctx, "server", r.PathValue("id"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownServer")
		return
	}
	char, err := f.store.CharacterForUser(ctx, u.ID, characterID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownServer")
		return
	}

	// The client sends a channel name and a Text or Voice type. The name becomes
	// the storyline's title; a Voice request is refused, because there are no
	// voice rooms here and quietly making a text room instead would be worse than
	// saying so.
	var body struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if r.ContentLength > 0 {
		if err := decodeBody(r, &body); err != nil {
			compatErr(w, http.StatusBadRequest, "InvalidRequest")
			return
		}
	}
	if t := strings.TrimSpace(body.Type); t != "" && !strings.EqualFold(t, "Text") {
		compatErrReason(w, http.StatusBadRequest, "UnsupportedChannelType", "voice_not_supported")
		return
	}

	src, err := f.store.LatestDirectConversationForCharacter(ctx, u.ID, characterID)
	if err != nil {
		if store.IsNotFound(err) {
			compatErrReason(w, http.StatusNotFound, "UnknownChannel", "no_storyline_yet")
			return
		}
		f.fail(w, "find storyline", err)
		return
	}
	if src.Kind != domain.ConversationDirect {
		compatErrReason(w, http.StatusBadRequest, "UnsupportedRoom", "group_rooms_unsupported")
		return
	}

	child, err := f.store.SoftReset(ctx, u.ID, src.ID)
	if err != nil {
		f.fail(w, "create storyline", err)
		return
	}

	// The name the client asked for becomes the storyline's title, so the field
	// is not a dead input. An empty one leaves the character name in place,
	// which is what a direct room shows anyway.
	if name := strings.TrimSpace(body.Name); name != "" {
		if titled, err := f.store.UpdateConversation(ctx, u.ID, child.ID, name, ""); err == nil {
			child = titled
		}
	}

	owner, isGroup := roomFiling(child)
	directName, directDesc := "", ""
	if !isGroup && owner != "" {
		directName = char.Name
		directDesc = strings.TrimSpace(char.Description)
	}
	// A named storyline is titled by the reader, so the character name would
	// overwrite their own label in the sidebar.
	if strings.TrimSpace(child.Title) != "" {
		directName = child.Title
	}
	dto, err := f.channelDTO(ctx, u.ID, *child, owner, directName, directDesc, isGroup)
	if err != nil {
		f.fail(w, "project storyline", err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}
