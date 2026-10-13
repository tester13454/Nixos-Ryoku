// Package queue: the busy-hours turnstile for inference requests.
//
// When the load detector reports busy, the model backend is the
// bottleneck and every turn competes for it. The turnstile gives
// priority holders the fast lane: their requests proceed
// immediately, while non-priority requests wait behind them (bounded
// by the request's own context, so a slow turn never hangs).
//
// Correctness property (pinned by test): a non-priority waiter NEVER
// proceeds while a priority waiter is queued. Priority order is
// FIFO within each lane — no starvation spiral, and the non-priority
// lane still drains whenever the priority lane is empty.
package queue

import (
	"context"
	"sync"
)

type waiter struct {
	notify chan struct{}
}

// Turnstile is a two-lane FIFO queue.
type Turnstile struct {
	mu   sync.Mutex
	fast []*waiter // priority lane
	slow []*waiter // standard lane
	cap  int       // concurrent passes
	live int
}

// New builds a turnstile allowing `capacity` concurrent passes.
// Capacity 1 models a single serial inference backend.
func New(capacity int) *Turnstile {
	if capacity < 1 {
		capacity = 1
	}
	return &Turnstile{cap: capacity}
}

// Wait acquires a pass. priority=true joins the fast lane: it is
// served before every non-priority waiter already queued. Returns
// release; callers must defer it.
func (t *Turnstile) Wait(ctx context.Context, priority bool) (func(), error) {
	t.mu.Lock()
	if t.live < t.cap && (priority || len(t.fast) == 0) {
		t.live++
		t.mu.Unlock()
		return t.release, nil
	}
	w := &waiter{notify: make(chan struct{}, 1)}
	if priority {
		t.fast = append(t.fast, w)
	} else {
		t.slow = append(t.slow, w)
	}
	t.mu.Unlock()

	select {
	case <-w.notify:
		return t.release, nil
	case <-ctx.Done():
		t.abandon(w)
		return nil, ctx.Err()
	}
}

func (t *Turnstile) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.live--
	t.pumpLocked()
}

func (t *Turnstile) abandon(w *waiter) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, x := range t.fast {
		if x == w {
			t.fast = append(t.fast[:i], t.fast[i+1:]...)
			return
		}
	}
	for i, x := range t.slow {
		if x == w {
			t.slow = append(t.slow[:i], t.slow[i+1:]...)
			return
		}
	}
}

// pumpLocked hands the freed pass to the next waiter: the whole
// priority lane first, then the standard lane. Cancelled waiters are
// skipped and dropped.
func (t *Turnstile) pumpLocked() {
	for t.live < t.cap {
		if len(t.fast) > 0 {
			w := t.fast[0]
			t.fast = t.fast[1:]
			t.live++
			w.notify <- struct{}{}
			continue
		}
		if len(t.slow) > 0 {
			w := t.slow[0]
			t.slow = t.slow[1:]
			t.live++
			w.notify <- struct{}{}
			continue
		}
		return
	}
}
