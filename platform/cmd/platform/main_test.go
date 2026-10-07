package main

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The request logger wraps every ResponseWriter on the server, including the
// one handed to the WebSocket upgrade endpoint. If the wrapper ever stops
// forwarding Hijack again, upgrades fail with 501 and the whole client goes
// dark — this test pins the forwarding.
func TestStatusRecorderForwardsHijack(t *testing.T) {
	rec := httptest.NewRecorder()
	var w http.ResponseWriter = rec
	// httptest.ResponseRecorder does not hijack; wrap it in a hijacking
	// writer the way the real server does.
	hw := &hijackWriter{ResponseWriter: w}
	var wrapped http.ResponseWriter = &statusRecorder{ResponseWriter: hw, status: http.StatusOK}

	h, ok := wrapped.(http.Hijacker)
	if !ok {
		t.Fatal("statusRecorder must implement http.Hijacker")
	}
	conn, rw, err := h.Hijack()
	if err != nil {
		t.Fatalf("hijack through wrapper: %v", err)
	}
	if conn == nil || rw == nil {
		t.Fatal("hijack returned nil conn/rw")
	}
	if unw, ok := wrapped.(interface{ Unwrap() http.ResponseWriter }); !ok || unw.Unwrap() != hw {
		t.Fatal("statusRecorder must unwrap to the underlying writer")
	}
}

type hijackWriter struct {
	http.ResponseWriter
	hijacked bool
}

func (h *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	c1, c2 := net.Pipe()
	go func() {
		_ = c2.SetDeadline(time.Now().Add(100 * time.Millisecond))
		_, _ = c2.Read(make([]byte, 1))
	}()
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}
