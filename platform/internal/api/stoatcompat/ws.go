package stoatcompat

import (
	"encoding/json"
	"net/http"

	"github.com/coder/websocket"
)

// handleEvents is the facade's WebSocket endpoint. The fork connects to the
// configured ws URL with ?format=json&token=<session token> and blocks its
// boot on two frames:
//
//  1. {"type":"Authenticated"} — proves the token.
//  2. {"type":"Ready", ...} — the world snapshot built by buildReady.
//
// Afterwards the socket stays open as the push channel for live Message,
// MessageUpdate, and ChannelUnread events (wired in a later unit); until
// then the read loop simply holds the connection so reconnect storms do
// not start.
func (f *Facade) handleEvents(w http.ResponseWriter, r *http.Request) {
	if format := r.URL.Query().Get("format"); format != "" && format != "json" {
		http.Error(w, "unsupported event format", http.StatusBadRequest)
		return
	}
	raw := r.URL.Query().Get("token")
	u, err := f.store.UserBySessionHash(r.Context(), f.auth.Hash(raw))
	if raw == "" || err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	ws.SetReadLimit(1 << 15)

	self, err := f.store.CompatID(r.Context(), "user", u.ID, f.now())
	if err != nil {
		f.log.Error("stoatcompat self id", "err", err)
		return
	}
	conn := f.hub.add(self, ws)
	defer f.hub.remove(self, conn)

	ctx := r.Context()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"Authenticated"}`)); err != nil {
		return
	}
	rd, err := f.buildReady(ctx, u)
	if err != nil {
		f.log.Error("stoatcompat ready", "err", err)
		_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"InternalError"}`))
		return
	}
	payload, err := json.Marshal(struct {
		Type string `json:"type"`
		*ready
	}{Type: "Ready", ready: rd})
	if err != nil {
		f.log.Error("stoatcompat ready marshal", "err", err)
		return
	}
	if err := ws.Write(ctx, websocket.MessageText, payload); err != nil {
		return
	}
	// Hold the socket open; client-to-server frames carry no semantics yet.
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
	}
}
