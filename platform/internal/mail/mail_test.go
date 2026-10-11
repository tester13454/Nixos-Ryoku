package mail

import (
	"bufio"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Fake SMTP sink: greeting, EHLO, MAIL, RCPT, DATA, dot, QUIT. Records
// the envelope and body for assertions. No TLS, no auth: the unit under
// test is the wire protocol and the template copy, not the relay.
type sink struct {
	t        *testing.T
	from     string
	rcpts    []string
	data     string
	received chan struct{}
}

func (s *sink) serve(ln net.Listener) {
	defer ln.Close()
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	say := func(line string) {
		if _, err := rw.WriteString(line + "\r\n"); err != nil {
			s.t.Errorf("sink write: %v", err)
			return
		}
		_ = rw.Flush()
	}
	say("220 sink ready")
	var body strings.Builder
	inData := false
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				s.data = body.String()
				close(s.received)
				say("250 queued")
				continue
			}
			body.WriteString(line + "\n")
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
			say("250-sink")
			say("250 HELP")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			s.from = strings.TrimSpace(line[10:])
			say("250 ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			s.rcpts = append(s.rcpts, strings.TrimSpace(line[8:]))
			say("250 ok")
		case upper == "DATA":
			inData = true
			say("354 go")
		case upper == "QUIT":
			say("221 bye")
			return
		case upper == "RSET":
			say("250 ok")
		default:
			say("502 unimplemented")
		}
	}
}

func TestSendOneWireProtocol(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sk := &sink{t: t, received: make(chan struct{})}
	go sk.serve(ln)
	addr := ln.Addr().String()
	host, port, _ := net.SplitHostPort(addr)
	cfg := Config{Host: host, Port: mustPort(t, port), From: "noreply@example.com"}
	if err := sendOne(cfg, "owner@example.com", "Decision on your appeal", "body text"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case <-sk.received:
	case <-time.After(5 * time.Second):
		t.Fatal("sink never got DATA")
	}
	if !strings.Contains(sk.from, "noreply@example.com") {
		t.Fatalf("envelope from = %q", sk.from)
	}
	if len(sk.rcpts) != 1 || !strings.Contains(sk.rcpts[0], "owner@example.com") {
		t.Fatalf("rcpts = %v", sk.rcpts)
	}
	for _, want := range []string{"Subject: Decision on your appeal", "body text", "Content-Type: text/plain"} {
		if !strings.Contains(sk.data, want) {
			t.Fatalf("body missing %q:\n%s", want, sk.data)
		}
	}
}

func mustPort(t *testing.T, s string) int {
	t.Helper()
	var n int
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("bad port %q", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func TestTemplatesCarryReasonNotIdentity(t *testing.T) {
	subj, body := AppealGrantedBody("appeal-1", "video shows otherwise")
	if subj == "" || !strings.Contains(body, "appeal-1") || !strings.Contains(body, "video shows otherwise") {
		t.Fatalf("grant body wrong:\n%s\n%s", subj, body)
	}
	if strings.Contains(strings.ToLower(body), "reviewer id") || strings.Contains(body, "reviewer-") {
		t.Fatal("grant body must not name the reviewer")
	}
	subj, body = AppealDeniedBody("appeal-2", "no grounds")
	if !strings.Contains(body, "section 25") || !strings.Contains(body, "no grounds") {
		t.Fatalf("deny body wrong:\n%s\n%s", subj, body)
	}
}

func TestBackoffBounds(t *testing.T) {
	if backoff(0) != 5*time.Minute {
		t.Fatalf("first backoff = %v", backoff(0))
	}
	if backoff(1000) != 4*time.Hour {
		t.Fatalf("backoff uncapped: %v", backoff(1000))
	}
	prev := time.Duration(0)
	for i := 0; i < 6; i++ {
		if d := backoff(i); d < prev {
			t.Fatalf("backoff not monotonic at %d: %v < %v", i, d, prev)
		} else {
			prev = d
		}
	}
}

func TestDisabledWorkerIdles(t *testing.T) {
	// A disabled worker must return without touching the store: pass a
	// nil store and assert no panic. If it ever dials, this hangs the
	// test instead of failing fast -- the timeout is the assertion.
	w := New(nil, Config{}, discardLogger())
	done := make(chan struct{})
	go func() { w.Run(t.Context()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("disabled worker did not return")
	}
}
