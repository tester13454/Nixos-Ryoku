package review

import (
	"context"
	"testing"
	"time"
)

// A bad DSN must fail as configuration, not hang the service: the review
// store opens fail-open in main, and this is the shape that path handles.
func TestOpenRejectsBadDSN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Open(ctx, "postgres://127.0.0.1:1/nonexistent?connect_timeout=1"); err == nil {
		t.Fatal("expected an error for an unreachable review database")
	}
}
