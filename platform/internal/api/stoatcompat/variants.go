package stoatcompat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/reqctx"
	"github.com/mst/charplatform/internal/store"
)

// Re-rolling a reply and stepping between takes.
//
// The transcript shows exactly one row per turn. A re-roll therefore does not
// edit the reply it replaces: it supersedes that take, generates a new one
// beside it, and leaves both reachable so the reader can switch back. Every take
// is a real generation and is billed as one.
//
// Live clients are told to swap takes with the pair of events the client
// already handles -- MessageDelete for the take leaving the transcript, Message
// for the one taking its place -- so this needs no client-side protocol.

func (f *Facade) handleRegenerateMessage(w http.ResponseWriter, r *http.Request) {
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
	ctx := reqctx.WithClientIP(r.Context(), peerIP(r))
	platformID, err := f.store.PlatformIDByCompatID(ctx, "message", r.PathValue("msg"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	target, err := f.store.MessageForUser(ctx, u.ID, conv.ID, platformID)
	if err != nil || target.Role != domain.RoleAssistant {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	state, err := f.store.MessageVariant(ctx, u.ID, conv.ID, platformID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	// Only the newest character reply can be re-rolled. Rewriting an older turn
	// in place would silently orphan every exchange after it, so the server
	// refuses rather than quietly producing a transcript that contradicts
	// itself.
	last, err := f.store.LastAssistantMessage(ctx, u.ID, conv.ID)
	if err != nil {
		f.fail(w, "last assistant message", err)
		return
	}
	if last == nil || last.ID != platformID {
		compatErr(w, http.StatusBadRequest, "NotLatestAssistant")
		return
	}
	char, err := f.store.CharacterForUser(ctx, u.ID, *last.CharacterID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	previous := state.Active
	group := state.Group

	// A reply that was never re-rolled has no group yet, and a group is what
	// makes its siblings addressable. Adopt it into a group named after itself
	// before anything supersedes it, so the first re-roll is not the one case
	// that cannot find its own takes.
	if target.VariantGroup == nil {
		if err := f.store.SetMessageVariantGroup(ctx, u.ID, conv.ID, platformID, platformID); err != nil {
			f.fail(w, "group reply", err)
			return
		}
		group = platformID
	}

	// Retire the current take before generating. Generation reads the
	// transcript, so this is what keeps the replacement from being primed by the
	// very reply it is replacing; hiding it now also means the reader watches
	// the old take leave while the new one is written.
	superseded, err := f.store.ActivateMessageVariant(ctx, u.ID, conv.ID, group, "")
	if err != nil {
		f.fail(w, "retire reply", err)
		return
	}
	f.hideTakes(ctx, u, self, conv, superseded)
	reply, err := f.regenerateTake(ctx, w, u, self, conv, char)
	if err != nil {
		// Nothing was generated, so the reader must not be left without a
		// reply: put the previous take back in the transcript and re-broadcast
		// it, since it was just announced gone.
		if _, restoreErr := f.store.ActivateMessageVariant(ctx, u.ID, conv.ID, group, previous); restoreErr != nil {
			f.log.Error("stoatcompat restore superseded reply", "err", restoreErr)
		} else if restored, lookupErr := f.store.MessageForUser(ctx, u.ID, conv.ID, previous); lookupErr != nil {
			f.log.Error("stoatcompat reload restored reply", "err", lookupErr)
		} else {
			f.emit(ctx, u, self, conv, *restored, "Message")
		}
		return // response already written
	}
	if err := f.store.SetMessageVariantGroup(ctx, u.ID, conv.ID, reply.ID, group); err != nil {
		f.log.Error("stoatcompat group regenerate reply", "err", err)
	} else {
		// Keep the in-memory row in step with what was just written, so the
		// response reports the take it belongs to instead of a lone reply.
		reply.VariantGroup = &group
	}
	f.emit(ctx, u, self, conv, *reply, "Message")
	f.writeProjected(ctx, w, http.StatusCreated, u, self, conv, *reply)
}

// regenerateTake produces one replacement take for the turn whose takes were
// just retired, with the same typing signal a normal reply gets.
func (f *Facade) regenerateTake(ctx context.Context, w http.ResponseWriter, u *domain.User, self string, conv *domain.Conversation, char *domain.Character) (*domain.Message, error) {
	speaker, err := f.store.CompatID(ctx, "character-user", char.ID, f.now())
	if err != nil {
		f.fail(w, "speaker compat id", err)
		return nil, err
	}
	chID, err := f.store.CompatID(ctx, "channel", conv.ID, f.now())
	if err != nil {
		f.fail(w, "channel compat id", err)
		return nil, err
	}
	f.emitTyping(ctx, self, chID, speaker, "ChannelStartTyping")
	stop := make(chan struct{})
	go f.holdTyping(ctx, self, chID, speaker, stop)
	defer func() {
		close(stop)
		f.emitTyping(ctx, self, chID, speaker, "ChannelStopTyping")
	}()

	history, err := f.store.ChannelMessages(ctx, u.ID, conv.ID, store.ChannelMessageQuery{
		Limit: 50, Sort: "Latest",
	})
	if err != nil {
		f.fail(w, "reply history", err)
		return nil, err
	}
	for a, b := 0, len(history)-1; a < b; a, b = a+1, b-1 {
		history[a], history[b] = history[b], history[a]
	}
	reply, err := f.gen.GenerateReply(ctx, u, conv, char, history)
	if err != nil {
		var quota *QuotaError
		if errors.As(err, &quota) {
			// A refused re-roll costs nothing and changes nothing.
			compatErr(w, http.StatusPaymentRequired, "InsufficientQuota")
			return nil, err
		}
		f.log.Error("stoatcompat regenerate reply", "character", char.ID, "err", err)
		compatErr(w, http.StatusBadGateway, "GenerationFailed")
		return nil, err
	}
	if reply == nil {
		compatErr(w, http.StatusBadGateway, "GenerationFailed")
		return nil, errors.New("regenerate: no reply produced")
	}
	return reply, nil
}

// handleSwitchVariant puts one take of a turn back in the transcript, hiding the
// take it replaces.
func (f *Facade) handleSwitchVariant(w http.ResponseWriter, r *http.Request) {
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
		Message string `json:"message"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "UnknownMessage")
		return
	}
	target := strings.TrimSpace(req.Message)
	if target == "" {
		compatErr(w, http.StatusBadRequest, "UnknownMessage")
		return
	}
	ctx := r.Context()
	current := strings.TrimSpace(r.PathValue("msg"))
	currentPlatform, err := f.store.PlatformIDByCompatID(ctx, "message", current)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	state, err := f.store.MessageVariant(ctx, u.ID, conv.ID, currentPlatform)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	targetPlatform, err := f.store.PlatformIDByCompatID(ctx, "message", target)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	// Only a sibling take of the same turn may be restored; anything else is a
	// message the caller is trying to splice into this one.
	if state.Index(targetPlatform) < 0 {
		compatErr(w, http.StatusBadRequest, "UnknownMessage")
		return
	}
	message, err := f.store.MessageForUser(ctx, u.ID, conv.ID, targetPlatform)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownMessage")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	if state.Active != targetPlatform {
		superseded, err := f.store.ActivateMessageVariant(ctx, u.ID, conv.ID, state.Group, targetPlatform)
		if err != nil {
			f.fail(w, "switch reply", err)
			return
		}
		f.hideTakes(ctx, u, self, conv, superseded)
	}
	f.emit(ctx, u, self, conv, *message, "Message")
	f.writeProjected(ctx, w, http.StatusOK, u, self, conv, *message)
}

// handleDeleteChannel removes a chat from the sidebar. The room and its
// transcript are kept, so re-adding the character later starts from a clean
// history rather than a resurrected one.
func (f *Facade) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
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
	if err := f.store.ArchiveConversation(ctx, u.ID, conv.ID); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	chID, err := f.store.CompatID(ctx, "channel", conv.ID, f.now())
	if err != nil {
		f.fail(w, "channel compat id", err)
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"type": "ChannelDelete", "id": chID})
	f.hub.Broadcast(self, func(ws *websocket.Conn) error {
		return ws.Write(ctx, websocket.MessageText, payload)
	})
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleDeleteServer removes a character and every chat belonging to it.
//
// Deleting one chat only archives that storyline, so a character with siblings
// survives its lane being deleted and still occupies the rail. This is the
// destructive path the rail's "Delete character" action uses: the character and
// its transcript go together, and the frontend learns about it from the
// ServerDelete event the same way it learns about ChannelDelete.
func (f *Facade) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	ctx := r.Context()
	srvID := r.PathValue("id")
	characterID, err := f.store.PlatformIDByCompatID(ctx, "server", srvID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownServer")
		return
	}
	if err := f.store.DeleteCharacter(ctx, u.ID, characterID); err != nil {
		compatErr(w, http.StatusNotFound, "UnknownServer")
		return
	}
	self, err := f.store.CompatID(ctx, "user", u.ID, f.now())
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"type": "ServerDelete", "id": srvID})
	f.hub.Broadcast(self, func(ws *websocket.Conn) error {
		return ws.Write(ctx, websocket.MessageText, payload)
	})
	writeJSON(w, http.StatusOK, map[string]any{})
}

// hideTakes removes superseded takes from every live transcript. The client
// already handles MessageDelete, so switching takes needs no new client events.
func (f *Facade) hideTakes(ctx context.Context, u *domain.User, self string, conv *domain.Conversation, platformIDs []string) {
	if len(platformIDs) == 0 {
		return
	}
	chID, err := f.store.CompatID(ctx, "channel", conv.ID, f.now())
	if err != nil {
		f.log.Error("stoatcompat hide takes", "err", err)
		return
	}
	for _, platformID := range platformIDs {
		compat, err := f.store.CompatID(ctx, "message", platformID, f.now())
		if err != nil {
			f.log.Error("stoatcompat hide take", "err", err)
			continue
		}
		payload, _ := json.Marshal(map[string]any{
			"type": "MessageDelete", "id": compat, "channel": chID,
		})
		f.hub.Broadcast(self, func(ws *websocket.Conn) error {
			return ws.Write(ctx, websocket.MessageText, payload)
		})
	}
}

// writeProjected renders one message as the response body, including its take
// metadata so the client updates its counter without refetching the transcript.
func (f *Facade) writeProjected(ctx context.Context, w http.ResponseWriter, status int, u *domain.User, self string, conv *domain.Conversation, m domain.Message) {
	p := f.projectorFor(ctx, u, self, conv)
	if err := p.withVariants(); err != nil {
		f.log.Error("stoatcompat variant metadata", "err", err)
	}
	dto, err := p.project(m, true)
	if err != nil {
		f.fail(w, "project message", err)
		return
	}
	writeJSON(w, status, dto)
}
