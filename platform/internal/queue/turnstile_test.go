package queue

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestPriorityBeatsStandard(t *testing.T) {
	ts := New(1)
	// Lane occupied.
	rel, err := ts.Wait(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()

	var mu sync.Mutex
	proceeded := []string{}
	started := make(chan struct{})

	go func() {
		_, _ = ts.Wait(context.Background(), false) // standard, queued first
		mu.Lock()
		proceeded = append(proceeded, "standard")
		mu.Unlock()
		close(started)
	}()
	time.Sleep(30 * time.Millisecond) // let the standard waiter queue

	go func() {
		prel, _ := ts.Wait(context.Background(), true) // priority, queues behind
		mu.Lock()
		proceeded = append(proceeded, "priority")
		mu.Unlock()
		prel() // hand the pass on: standard must proceed next
	}()
	time.Sleep(30 * time.Millisecond)

	rel() // free the lane: priority must go first

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(proceeded) == 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(proceeded) != 2 || proceeded[0] != "priority" {
		t.Fatalf("priority must precede standard: %v", proceeded)
	}
}

func TestStandardDrainsWhenPriorityEmpty(t *testing.T) {
	ts := New(1)
	rel, _ := ts.Wait(context.Background(), true)
	go func() {
		time.Sleep(20 * time.Millisecond)
		rel()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rel2, err := ts.Wait(ctx, false)
	if err != nil {
		t.Fatalf("standard must proceed when priority lane empty: %v", err)
	}
	rel2()
}

func TestCancelledWaiterSkipped(t *testing.T) {
	ts := New(1)
	rel, _ := ts.Wait(context.Background(), true)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	_, _ = ts.Wait(ctx, false) // will cancel
	time.Sleep(80 * time.Millisecond)
	cancel()

	rel()
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	rel2, err := ts.Wait(ctx2, false)
	if err != nil {
		t.Fatalf("queue must skip the cancelled waiter: %v", err)
	}
	rel2()
}

func TestCapacityTwo(t *testing.T) {
	ts := New(2)
	r1, _ := ts.Wait(context.Background(), false)
	r2, _ := ts.Wait(context.Background(), false)
	// Both proceed immediately under capacity 2.
	r1()
	r2()
}
