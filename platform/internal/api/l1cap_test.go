package api

import (
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/adapters"
)

func turn(i int) adapters.ChatMessage {
	return adapters.ChatMessage{Role: "user", Content: "short turn " + strings.Repeat("z", 40)}
}

// The token budget alone waves a whole transcript through when the turns are
// short: forty two-word messages cost almost nothing against an 8k window, so
// before the L1 cap this returned all forty and the episodic buffer had become
// the entire conversation.
func TestL1CapBoundsShortTurnedChats(t *testing.T) {
	var msgs []adapters.ChatMessage
	for i := 0; i < 40; i++ {
		msgs = append(msgs, turn(i))
	}
	got := budgetHistory(msgs, 8192)

	if len(got) == 0 {
		t.Fatal("everything was dropped")
	}
	if len(got) > l1MessageCap {
		t.Fatalf("kept %d messages; the L1 buffer holds at most %d", len(got), l1MessageCap)
	}
	// The cap has to bite somewhere below the cap -- otherwise it is not binding
	// and the number above proves nothing.
	if len(got) >= len(msgs) {
		t.Fatalf("a 40-turn chat kept all %d turns; the cap did nothing", len(got))
	}
}

// The newest turn is the one being answered. Dropping it to satisfy the cap
// would answer the wrong question.
func TestL1CapKeepsTheTurnBeingAnswered(t *testing.T) {
	var msgs []adapters.ChatMessage
	for i := 0; i < 40; i++ {
		msgs = append(msgs, turn(i))
	}
	got := budgetHistory(msgs, 8192)
	if !strings.Contains(got[len(got)-1].Content, "zzz") {
		t.Fatalf("the newest turn was dropped: %q", got[len(got)-1].Content)
	}
}

// The opening is reserved, and it costs a slot rather than overriding the cap.
func TestL1CapKeepsTheOpeningWithinTheCap(t *testing.T) {
	msgs := []adapters.ChatMessage{{Role: "user", Content: "the opening scene begins here"}}
	for i := 0; i < 40; i++ {
		msgs = append(msgs, turn(i))
	}
	got := budgetHistory(msgs, 8192)

	if !strings.Contains(got[0].Content, "the opening scene") {
		t.Fatalf("the opening was dropped: %q", got[0].Content)
	}
	if len(got) > l1MessageCap {
		t.Fatalf("opening plus recent turns came to %d; the cap is %d", len(got), l1MessageCap)
	}
}

// A conversation shorter than the cap is not truncated to fit it.
func TestL1CapLeavesShortChatsAlone(t *testing.T) {
	var msgs []adapters.ChatMessage
	for i := 0; i < 6; i++ {
		msgs = append(msgs, turn(i))
	}
	got := budgetHistory(msgs, 8192)
	if len(got) != 6 {
		t.Fatalf("a 6-turn chat came back with %d turns", len(got))
	}
}

// A single turn is not deleted by the cap. This is the case that broke the first
// implementation: with one message, the window start and the newest message are
// the same index, and the loop that dropped everything older than the window
// dropped it too.
func TestL1CapKeepsASingleTurn(t *testing.T) {
	got := budgetHistory([]adapters.ChatMessage{turn(0)}, 8192)
	if len(got) != 1 {
		t.Fatalf("a single-turn chat came back with %d messages", len(got))
	}
}

// The cap and the token budget are independent ceilings: neither may be
// exceeded because the other allowed it.
func TestL1CapDoesNotExcuseTheTokenBudget(t *testing.T) {
	var msgs []adapters.ChatMessage
	for i := 0; i < 40; i++ {
		msgs = append(msgs, adapters.ChatMessage{
			Role: "user", Content: strings.Repeat("q", 3000),
		})
	}
	got := budgetHistory(msgs, 1024)
	total := 0
	for _, m := range got {
		total += estimateTokens(m.Content) + 4
	}
	if total > 1024 {
		t.Fatalf("kept %d tokens against a 1024 budget; the L1 cap let the window overflow", total)
	}
}
