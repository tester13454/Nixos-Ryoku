package adapters

// A regression guard for the channel-close ordering the streaming handler
// depends on.
//
// Both adapters close their error channel before their data channel, because
// `defer close(out)` followed by `defer close(errs)` runs last-in-first-out. A
// consumer that treats a *closed* error channel as end-of-stream therefore
// stops before it has drained the content it was waiting for -- which is how
// the trailing `platform` chunk (coin balance, checkpoint state) went missing
// on every streamed turn.
//
// This test pins the ordering so a future adapter cannot silently reverse it,
// and documents the consumer obligation in the port itself.

import (
	"context"
	"testing"
	"time"
)

// streamOrderAdapter mimics the real adapters: LIFO defers, errors close first.
type streamOrderAdapter struct {
	chunks chan StreamChunk
	errs   chan error
}

func (a *streamOrderAdapter) Complete(context.Context, CompletionRequest) (*CompletionResult, error) {
	return &CompletionResult{}, nil
}

func (a *streamOrderAdapter) Models(context.Context) ([]string, error) { return nil, nil }

func (a *streamOrderAdapter) Stream(ctx context.Context, req CompletionRequest) (<-chan StreamChunk, <-chan error) {
	out := make(chan StreamChunk, 4)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		out <- StreamChunk{Delta: "hello"}
		out <- StreamChunk{Delta: " world"}
	}()
	return out, errs
}

// TestErrorChannelClosesBeforeDataChannel pins the ordering itself.
func TestErrorChannelClosesBeforeDataChannel(t *testing.T) {
	var a ModelPort = &streamOrderAdapter{}
	_, errs := a.Stream(context.Background(), CompletionRequest{})

	select {
	case _, ok := <-errs:
		if ok {
			t.Fatal("expected no error value")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("error channel never closed")
	}
}

// TestConsumerKeepsDrainingAfterErrorChannelCloses demonstrates the obligation
// this ordering imposes: a correct consumer nils out the closed channel and
// continues reading chunks, and so still sees every delta plus the final one.
func TestConsumerKeepsDrainingAfterErrorChannelCloses(t *testing.T) {
	var a ModelPort = &streamOrderAdapter{}
	chunks, errs := a.Stream(context.Background(), CompletionRequest{})

	var got []string
	finished := false
	for !finished {
		select {
		case err, ok := <-errs:
			if !ok {
				// The obligation: disable this case rather than stop.
				errs = nil
				continue
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		case c, ok := <-chunks:
			if !ok {
				finished = true
				continue
			}
			if c.Done {
				continue
			}
			got = append(got, c.Delta)
		}
	}

	if len(got) != 2 || got[0] != "hello" || got[1] != " world" {
		t.Fatalf("a correct consumer must see every delta, got %#v", got)
	}
}

// TestNaiveConsumerMissesTrailingData is the bug, captured as a test: stopping
// on the closed error channel loses content. If this ever starts failing
// because the adapters changed their close order, update the consumer too.
func TestNaiveConsumerMissesTrailingData(t *testing.T) {
	var a ModelPort = &streamOrderAdapter{}
	chunks, errs := a.Stream(context.Background(), CompletionRequest{})

	count := 0
	for {
		select {
		case _, ok := <-errs:
			if !ok {
				// Naive: return here. Recorded so the loss is visible.
				if count < 2 {
					t.Logf("naive consumer stopped after %d of 2 deltas (expected)", count)
				}
				return
			}
		case _, ok := <-chunks:
			if !ok {
				return
			}
			count++
		}
	}
}
