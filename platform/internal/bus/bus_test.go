package bus

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestDisabledBusReports(t *testing.T) {
	b := NewBus("", "", testLogger())
	if b.RedisUp() || b.AMQPUp() {
		t.Fatal("empty URLs must leave both halves down")
	}
	ctx := context.Background()
	if err := b.EnqueueInspect(ctx, Job{UserID: "u"}); err != ErrDisabled {
		t.Fatalf("enqueue on disabled bus = %v, want ErrDisabled", err)
	}
	if _, err := b.PollInspect(ctx); err != ErrDisabled {
		t.Fatalf("poll on disabled bus = %v, want ErrDisabled", err)
	}
	if err := b.PublishEvent(ctx, Event{Type: EventQuarantineHeld}); err != ErrDisabled {
		t.Fatalf("publish on disabled bus = %v, want ErrDisabled", err)
	}
	if err := b.ConsumeAudit(ctx, testLogger()); err != ErrDisabled {
		t.Fatalf("consume on disabled bus = %v, want ErrDisabled", err)
	}
	var nilBus *Bus
	if nilBus.RedisUp() || nilBus.AMQPUp() {
		t.Fatal("nil bus must read down")
	}
	nilBus.Close() // must not panic
}

func TestRedisAddrParsing(t *testing.T) {
	for in, want := range map[string]struct {
		addr string
		db   int
	}{
		"127.0.0.1:6379":              {"127.0.0.1:6379", 0},
		"redis://127.0.0.1:6379/2":    {"127.0.0.1:6379", 2},
		"redis://127.0.0.1:6379/":     {"127.0.0.1:6379", 0},
		"redis://127.0.0.1:6379/nope": {"127.0.0.1:6379", 0},
	} {
		if got := redisAddr(in); got != want.addr {
			t.Errorf("redisAddr(%q) = %q, want %q", in, got, want.addr)
		}
		if got := redisDB(in); got != want.db {
			t.Errorf("redisDB(%q) = %d, want %d", in, got, want.db)
		}
	}
}

func TestJobEventRoundTrip(t *testing.T) {
	job := Job{UserID: "u", SessionTokenHash: "h", EnqueuedAt: time.Now().UTC().Truncate(time.Second)}
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	var back Job
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back != job {
		t.Fatalf("job round-trip = %+v, want %+v", back, job)
	}
}
