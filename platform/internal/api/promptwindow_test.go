package api

import (
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/adapters"
)

// enforceWindow is what makes the envelope a guarantee rather than a sum of
// hopeful independent budgets, so it gets tested on its own terms rather than
// only through the prompts that happen to reach it.
func TestEnforceWindowShedsTranscriptNotTheCharacter(t *testing.T) {
	block := strings.Repeat("c", 3000)
	turn := strings.Repeat("t", 300)
	msgs := []adapters.ChatMessage{
		{Role: "system", Content: block},
		{Role: "user", Content: turn},
		{Role: "assistant", Content: turn},
		{Role: "user", Content: turn},
		{Role: "assistant", Content: turn},
	}

	// Too small for the system block plus everything else: transcript turns must
	// go, and the character must survive intact.
	trimmed := enforceWindow(msgs, 1200)
	if len(trimmed) == 0 {
		t.Fatal("enforceWindow returned nothing at all")
	}
	if trimmed[0].Role != "system" || trimmed[0].Content != block {
		t.Fatal("the character block was truncated; only the transcript should be shed")
	}
	if got := totalTokens(trimmed); got > 1200 {
		t.Fatalf("still over the window: %d tokens against 1200", got)
	}
	// Something must be left to answer with.
	if len(trimmed) < 2 {
		t.Fatalf("enforceWindow left %d messages; there is nothing to reply to", len(trimmed))
	}
}

func TestEnforceWindowLeavesAFittingPromptAlone(t *testing.T) {
	t.Parallel()
	msgs := []adapters.ChatMessage{
		{Role: "system", Content: "you are a character"},
		{Role: "user", Content: "hello"},
	}
	got := enforceWindow(msgs, 8192)
	if len(got) != len(msgs) {
		t.Fatalf("a prompt that fits was altered: %d messages in, %d out", len(msgs), len(got))
	}
}

// A zero or unset window means "no ceiling known", not "discard everything".
func TestEnforceWindowWithoutAWindowKeepsEverything(t *testing.T) {
	msgs := []adapters.ChatMessage{
		{Role: "system", Content: "s"},
		{Role: "user", Content: strings.Repeat("x", 10000)},
	}
	for _, window := range []int{0, -1} {
		if got := enforceWindow(msgs, window); len(got) != len(msgs) {
			t.Errorf("window %d dropped messages", window)
		}
	}
}

// If the system block alone is over the window there is no safe turn left to
// drop, so it returns what it has rather than looping or discarding the
// character. A backend rejection is the right outcome; a silently emptied
// prompt is not.
func TestEnforceWindowGivesUpWhenOnlyTheSystemBlockRemains(t *testing.T) {
	msgs := []adapters.ChatMessage{{Role: "system", Content: strings.Repeat("x", 9000)}}
	got := enforceWindow(msgs, 500)
	if len(got) != 1 || got[0].Role != "system" {
		t.Fatalf("expected the system block to be returned untouched, got %d messages", len(got))
	}
}

// Repeated calls must converge: shedding a turn has to actually reduce the
// total, or this spins forever against a prompt that cannot fit.
func TestEnforceWindowTerminates(t *testing.T) {
	msgs := []adapters.ChatMessage{{Role: "system", Content: strings.Repeat("x", 100)}}
	for i := 0; i < 20; i++ {
		msgs = append(msgs, adapters.ChatMessage{Role: "user", Content: strings.Repeat("t", 50)})
	}
	prev := totalTokens(msgs)
	for i := 0; i < 40; i++ {
		msgs = enforceWindow(msgs, 300)
		now := totalTokens(msgs)
		if now > prev {
			t.Fatalf("iteration %d grew the prompt: %d then %d", i, prev, now)
		}
		if now == prev {
			return // converged
		}
		prev = now
	}
	t.Fatal("enforceWindow did not converge")
}

func totalTokens(msgs []adapters.ChatMessage) int {
	n := 0
	for _, m := range msgs {
		n += estimateTokens(m.Content) + 4
	}
	return n
}
