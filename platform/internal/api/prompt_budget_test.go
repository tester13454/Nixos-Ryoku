package api

import (
	"encoding/json"
	"github.com/mst/charplatform/internal/adapters"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// Card prose is stored whole now, so the prompt is the only thing standing
// between a long card and an overflowing context window. These pin that budget.

func longText(n int) string { return strings.Repeat("word ", n) }

// A card far larger than any real one must still produce a prompt that fits the
// window it was told about.
func TestCardProseIsBudgetedToTheContextWindow(t *testing.T) {
	huge := longText(200000) // ~1M characters

	char := &domain.Character{
		Name:                    "Wren",
		Description:             huge,
		Personality:             huge,
		Scenario:                huge,
		MesExample:              huge,
		FirstMes:                huge,
		SystemPrompt:            huge,
		PostHistoryInstructions: huge,
	}

	for _, window := range []int{4096, 8192, 32768} {
		block := characterBlock(promptInput{Char: char, ContextTokens: window}, "reader", "Wren")

		// Allow generous slack for the fixed instructions and headings, but the
		// point is that it no longer scales with the card.
		limit := window * charsPerToken
		if got := len([]rune(block)); got > limit {
			t.Fatalf("window %d: prompt block is %d runes, over the %d budget", window, got, limit)
		}
	}
}

// Truncation has to be visible. A block that simply stops reads to the model as a
// deliberate ending, and it will write the next scene to match.
func TestPromptTruncationIsMarked(t *testing.T) {
	char := &domain.Character{Name: "Wren", Description: longText(200000)}

	block := characterBlock(promptInput{Char: char, ContextTokens: 4096}, "reader", "Wren")
	if !strings.Contains(block, "…") {
		t.Fatal("a clipped card block should say that it was clipped")
	}
}

// A card that fits must not be touched, ellipsis or otherwise.
func TestShortCardIsNotTruncated(t *testing.T) {
	char := &domain.Character{
		Name:        "Wren",
		Description: "A lighthouse keeper who has not slept in a week.",
		Personality: "wry, watchful, tired",
		Scenario:    "the last winter",
	}

	block := characterBlock(promptInput{Char: char, ContextTokens: 32768}, "reader", "Wren")
	if strings.Contains(block, "…") {
		t.Fatalf("a short card was truncated:\n%s", block)
	}
	for _, want := range []string{"lighthouse keeper", "watchful", "last winter"} {
		if !strings.Contains(block, want) {
			t.Fatalf("card text missing %q", want)
		}
	}
}

// The opening scene is prose the reply has to continue, so it gets a real share
// of the budget and is marked when it does not fit.
func TestOpeningTurnIsBudgeted(t *testing.T) {
	char := &domain.Character{Name: "Wren", FirstMes: longText(200000)}

	msg, ok := openingTurn(char, "reader", "Wren", 8192)
	if !ok {
		t.Fatal("expected an opening turn")
	}
	budget := int(float64(cardBudgetTokens(8192)) * charsPerToken * greetingShare)
	if got := len([]rune(msg.Content)); got > budget+1 {
		t.Fatalf("opening turn is %d runes, over the %d budget", got, budget)
	}
	if !strings.HasSuffix(msg.Content, "…") {
		t.Fatal("a clipped opening should say so")
	}
}

// A short scene must survive whole, macros and all.
func TestOpeningTurnKeepsShortScenesIntact(t *testing.T) {
	char := &domain.Character{Name: "Wren", FirstMes: "The lamp still turns for {{user}}."}

	msg, ok := openingTurn(char, "reader", "Wren", 8192)
	if !ok {
		t.Fatal("expected an opening turn")
	}
	if msg.Content != "The lamp still turns for reader." {
		t.Fatalf("opening turn = %q", msg.Content)
	}
}

// A window of zero must not mean a budget of zero, which would strip the card
// out of every prompt on a misconfigured deployment.
func TestCardBudgetHasAFloor(t *testing.T) {
	for _, window := range []int{0, -1, 128} {
		got := cardBudgetTokens(window)
		if got < minimumCardBudgetTokens {
			t.Fatalf("window %d: budget %d is below the floor %d", window, got, minimumCardBudgetTokens)
		}
	}
}

// clampToRunes must not invent an ellipsis for text that already fits, and must
// not exceed its budget when it does cut.
func TestClampToRunes(t *testing.T) {
	if got := clampToRunes("  hello  ", 100); got != "hello" {
		t.Fatalf("short text = %q", got)
	}
	if got := clampToRunes("hello", 0); got != "" {
		t.Fatalf("zero budget = %q", got)
	}
	// The marker is part of the text and comes out of the allowance, so the result
	// is never longer than the budget it was given. Returning budget+1 made every
	// clamped field in the prompt come back over its own share.
	got := clampToRunes("abcdefghij", 4)
	if n := len([]rune(got)); n > 4 {
		t.Fatalf("clamped output is %d runes, over its 4 budget: %q", n, got)
	}
	if got != "abc…" {
		t.Fatalf("clamped = %q, want a 4-rune elision", got)
	}
	// Cutting must not split a multi-byte character.
	emoji := strings.Repeat("🎭", 10)
	if n := len([]rune(clampToRunes(emoji, 4))); n > 5 {
		t.Fatalf("multi-byte clamp produced %d runes", n)
	}
}

// The card and the transcript are both carved out of the same window, and the
// greeting plus the trailing reminder need what is left. Raising one share
// without lowering the other pushes the assembled prompt past the model's
// context, which the backend answers by erroring rather than by quietly
// truncating -- so the total is pinned here.
func TestCardAndHistorySharesFitTheWindow(t *testing.T) {
	const envelope = 0.8
	if got := cardBudgetFraction + historyBudgetFraction; got > envelope {
		t.Fatalf("card (%.2f) + history (%.2f) = %.2f of the window, over the %.2f ceiling",
			cardBudgetFraction, historyBudgetFraction, got, envelope)
	}
	// And there must be room left for the greeting and the tail.
	if cardBudgetFraction+historyBudgetFraction >= 0.95 {
		t.Fatalf("no room left for the greeting or the trailing reminder")
	}
}

// The card budget has to be big enough to carry a card's voice. This is the
// regression guard for the off-theme replies: at the old 0.2 share, a card with
// a long example dialogue lost about four fifths of it.
func TestCardBudgetCarriesAnExampleDialogue(t *testing.T) {
	ctx := 8192
	cardChars := cardBudgetTokens(ctx) * charsPerToken
	if cardChars < 7000 {
		t.Fatalf("card budget is %d chars at an %d window, too small for a card's example dialogue", cardChars, ctx)
	}
	// The greeting must still fit a long opening scene.
	greetingChars := int(float64(cardBudgetTokens(ctx)) * charsPerToken * greetingShare)
	if greetingChars < 4000 {
		t.Fatalf("greeting budget is %d chars, which would cut a long opening scene", greetingChars)
	}
}

// Every part of the prompt has to fit the window at once, or the backend errors
// rather than degrading. The parts are: the card, the transcript, the recalled
// memory, the opening scene and the trailing reminder.
func TestThePromptFitsTheWindow(t *testing.T) {
	const ctx = 8192

	// A settled conversation: card + history + memory + tail is the worst case,
	// because the opening scene is absent once the character has replied.
	tail := float64(tailReserveTokens()) / float64(ctx)
	settled := cardBudgetFraction + historyBudgetFraction + memoryBudgetFraction + tail
	if settled > 1.0 {
		t.Fatalf("card (%.3f) + history (%.3f) + memory (%.3f) + tail (%.3f) = %.3f of the window",
			cardBudgetFraction, historyBudgetFraction, memoryBudgetFraction, tail, settled)
	}

	// The opening turn instead has the scene and an empty transcript.
	opening := cardBudgetFraction + cardBudgetFraction*greetingShare + memoryBudgetFraction
	if opening > 1.0 {
		t.Fatalf("opening turn: card (%.2f) + scene (%.2f) + memory (%.2f) = %.2f of the window",
			cardBudgetFraction, cardBudgetFraction*greetingShare, memoryBudgetFraction, opening)
	}
}

// The memory block used to be appended verbatim, so five verbose cards could
// overflow the window on their own.
func TestMemoryBlockIsBudgeted(t *testing.T) {
	huge := strings.Repeat("The user lives in a city by the sea. ", 2000)
	in := promptInput{
		Char:          &domain.Character{Name: "Aria"},
		Memory:        huge,
		ContextTokens: 8192,
	}
	block := characterBlock(in, "Reader", "Aria") // warms any shared setup
	_ = block

	got := clampToRunes(in.Memory, memoryBudgetChars(8192))
	if len([]rune(got)) > memoryBudgetChars(8192) {
		t.Fatalf("memory block is %d runes, over its %d budget",
			len([]rune(got)), memoryBudgetChars(8192))
	}
	if len([]rune(in.Memory)) <= memoryBudgetChars(8192) {
		t.Fatal("the test input should exceed the budget, or nothing was clamped")
	}
	// It has to actually be applied where the prompt is assembled, not merely
	// available as a helper.
	if !strings.Contains(memorySection(in, 8192), "…") &&
		len([]rune(memorySection(in, 8192))) >= len([]rune(in.Memory)) {
		t.Fatal("memorySection returned the block unclamped")
	}
}

// The shares summing correctly is not the same as the assembled prompt fitting.
// This builds the real prompt with every part pushed to its ceiling -- a card
// filled with enormous fields, a verbose memory block, and a long conversation --
// and measures what the model would actually receive.
//
// Turn sizes are realistic (the same ceilings the send path enforces). A turn of
// 60,000 characters cannot arrive, so treating that as the design case would only
// prove arithmetic about impossible input; oversized turns have their own test.
// A character that ships a world book is the case the plain envelope test could
// not see.
//
// The lorebook is drawn from the same static pool as the card. It used to be
// budgeted as a percentage of the card and appended beside it, which put the
// envelope at 0.32 + 0.08 + 0.15 + 0.48 = 1.03 of the window. The overflow needed
// a populated lorebook to appear, so a character without one passed and the bug
// looked like a non-issue.
func TestStaticMaterialFitsItsBudgetWithAPopulatedLorebook(t *testing.T) {
	const ctx = 8192
	cardMax := strings.Repeat("x", 20000)

	// Constant entries so every one is selected regardless of what is said -- the
	// worst case, and a world book of always-on facts is how large ones are
	// actually written.
	entries := []map[string]any{{
		"keys":     []string{"gate", "river", "road"},
		"content":  strings.Repeat("y", 4000),
		"constant": true,
	}}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}

	in := promptInput{
		Char: &domain.Character{
			Name:                    "Aria",
			Description:             cardMax,
			Personality:             cardMax,
			Scenario:                cardMax,
			MesExample:              strings.Repeat("user: ask\nAria: answer\n", 2000),
			SystemPrompt:            cardMax,
			PostHistoryInstructions: cardMax,
			Lorebook:                string(raw),
		},
		UserName:      "Reader",
		ContextTokens: ctx,
		Memory:        strings.Repeat("The user lives in a coastal city and works as a lamplighter. ", 200),
	}

	// Guard the fixture: a lorebook that silently parsed to nothing would make
	// this pass for the wrong reason, which is how this kind of bug hides.
	if got := parseLorebook(in.Char.Lorebook); len(got) != 1 {
		t.Fatalf("fixture lorebook parsed to %d entries, want 1", len(got))
	}
	if lore := lorebookSection(in, "Reader", "Aria"); strings.TrimSpace(lore) == "" {
		t.Fatal("the lorebook did not reach the prompt; the budget was never exercised")
	}

	// The static side is card + lorebook + memory, against the budget those three
	// share. This is the assertion that fails when the lorebook is budgeted
	// independently of the card instead of out of the same pool.
	cardChars := len(characterBlock(in, "Reader", "Aria"))
	loreChars := len(lorebookSection(in, "Reader", "Aria"))
	memChars := len(memorySection(in, ctx))
	staticChars := cardChars + loreChars + memChars
	budgetChars := cardBudgetTokens(ctx)*charsPerToken + memoryBudgetChars(ctx)

	if staticChars > budgetChars {
		t.Fatalf("static material is %d chars against a %d budget (over by %d): "+
			"card=%d lorebook=%d memory=%d",
			staticChars, budgetChars, staticChars-budgetChars, cardChars, loreChars, memChars)
	}

	// And the finished prompt still fits the window once history is added.
	total := 0
	for _, m := range buildPrompt(in, "rp-8b") {
		total += estimateTokens(m.Content)
	}
	if total > ctx {
		t.Fatalf("assembled prompt is %d tokens against a %d window with a lorebook (over by %d)",
			total, ctx, total-ctx)
	}
}

func TestAssembledPromptFitsTheWindow(t *testing.T) {
	const ctx = 8192
	// Every card field far larger than any allowance, so each clamps.
	cardMax := strings.Repeat("x", 20000)
	// A long turn of prose, about what a full reply actually looks like.
	userTurn := strings.Repeat("The road to the north gate is closed tonight. ", 120)
	botTurn := strings.Repeat("Then we take the river road, and I will scout it first. ", 120)

	char := &domain.Character{
		Name:                    "Aria",
		Description:             cardMax,
		Personality:             cardMax,
		Scenario:                cardMax,
		MesExample:              strings.Repeat("user: ask\nAria: answer\n", 2000),
		SystemPrompt:            cardMax,
		PostHistoryInstructions: cardMax,
		FirstMes:                userTurn,
	}

	// A settled conversation: no opening scene, long transcript, verbose memory.
	history := make([]adapters.ChatMessage, 0, 80)
	for i := 0; i < 40; i++ {
		if i%2 == 0 {
			history = append(history, adapters.ChatMessage{Role: "user", Content: userTurn})
		} else {
			history = append(history, adapters.ChatMessage{Role: "assistant", Content: botTurn})
		}
	}

	in := promptInput{
		Char:          char,
		UserName:      "Reader",
		ContextTokens: ctx,
		Memory:        strings.Repeat("The user lives in a coastal city and works as a lamplighter. ", 200),
		History:       history,
	}

	total := 0
	for _, m := range buildPrompt(in, "rp-8b") {
		total += estimateTokens(m.Content)
	}
	if total > ctx {
		t.Fatalf("assembled prompt is %d tokens against a %d window (over by %d)", total, ctx, total-ctx)
	}

	// The opening turn replaces the transcript with the scene, which is the other
	// end of the envelope.
	opening := promptInput{Char: char, UserName: "Reader", ContextTokens: ctx, Memory: in.Memory}
	total = 0
	for _, m := range buildPrompt(opening, "rp-8b") {
		total += estimateTokens(m.Content)
	}
	if total > ctx {
		t.Fatalf("opening prompt is %d tokens against a %d window (over by %d)", total, ctx, total-ctx)
	}
}

// One absurd turn must not be able to consume the window on its own. The rule
// that an oversized turn is kept rather than truncated is right for a long reply
// and wrong for a pathological one, where it evicts every other turn -- including
// the context the answer depends on -- and leaves the backend with a prompt it
// must reject.
func TestOneEnormousTurnCannotSwallowTheWindow(t *testing.T) {
	const ctx = 8192
	huge := strings.Repeat("x", 200000)
	msgs := []adapters.ChatMessage{
		{Role: "user", Content: "where do we go?"},
		{Role: "assistant", Content: huge},
		{Role: "user", Content: "and then?"},
	}
	got := budgetHistory(msgs, ctx)
	limit := historyBudgetTokens(ctx)

	total := 0
	for _, m := range got {
		total += estimateTokens(m.Content)
	}
	if total > limit+200 {
		t.Fatalf("trimmed history is %d tokens against a %d limit", total, limit)
	}
	// And the newest turn has to survive: it is the one being answered.
	if n := len(got); n > 0 && !strings.Contains(got[len(got)-1].Content, "and then?") {
		t.Fatalf("the turn being answered was dropped")
	}
}
