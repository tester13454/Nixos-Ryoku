package stoatcompat

import (
	"sync"

	"github.com/coder/websocket"
)

// Hub tracks live event sockets per compat user id so mutations can push
// Message, MessageUpdate, and MessageDelete frames to every session that can
// see them. All rooms are single-owner, so fan-out is scoped to the owning
// user: no event ever crosses an account boundary.
type Hub struct {
	mu    sync.Mutex
	conns map[string]map[*hubConn]struct{}
}

type hubConn struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}

func newHub() *Hub {
	return &Hub{conns: map[string]map[*hubConn]struct{}{}}
}

func (h *Hub) add(userCompat string, ws *websocket.Conn) *hubConn {
	c := &hubConn{ws: ws}
	h.mu.Lock()
	defer h.mu.Unlock()
	set, ok := h.conns[userCompat]
	if !ok {
		set = map[*hubConn]struct{}{}
		h.conns[userCompat] = set
	}
	set[c] = struct{}{}
	return c
}

func (h *Hub) remove(userCompat string, c *hubConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if set, ok := h.conns[userCompat]; ok {
		delete(set, c)
		if len(set) == 0 {
			delete(h.conns, userCompat)
		}
	}
}

// Broadcast sends payload to all of one user's sockets.
func (h *Hub) Broadcast(userCompat string, write func(*websocket.Conn) error) {
	h.mu.Lock()
	set := make([]*hubConn, 0, len(h.conns[userCompat]))
	for c := range h.conns[userCompat] {
		set = append(set, c)
	}
	h.mu.Unlock()
	for _, c := range set {
		c.writeMu.Lock()
		err := write(c.ws)
		c.writeMu.Unlock()
		if err != nil {
			h.remove(userCompat, c)
		}
	}
}

// Count reports live sockets for one user. Tests use it to prove delivery.
func (h *Hub) Count(userCompat string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns[userCompat])
}
