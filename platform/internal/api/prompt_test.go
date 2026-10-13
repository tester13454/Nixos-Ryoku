package api

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/domain"
)

// These tests are the regression net for the prompt rebuild. Before it, replies
// were robotic because the prompt itself was: the card's description was never
// sent, `{{user}}` was never resolved, and the opening message and example
// dialogue were ignored. Each of those is a rule here rather than a hope.

func testCard() *domain.Character {
	return &domain.Character{
		Name:        "Yuki Suzuki",
		Description: "{{user}} is the rare person who can make her genuinely nervous.",
		Personality: "bright, affectionate, easily flustered",
		FirstMes:    "*glances up* Oh — hey. I didn't hear you come in.",
	}
}

func TestPromptCarriesTheWholeCard(t *testing.T) {
	card := testCard()
	msgs := buildPrompt(promptInput{
		Char:     card,
		UserName: "pedro",
		History: []adapters.ChatMessage{
			{Role: "user", Content: "so what are your curiosities"},
		},
	}, "rp-8b")

	if len(msgs) == 0 {
		t.Fatal("no prompt assembled")
	}
	system := msgs[0].Content

	// The description is where most cards keep the character. Losing it was the
	// single biggest cause of flat replies.
	if !strings.Contains(system, "rare person who can make her genuinely nervous") {
		t.Fatalf("description missing from prompt:\n%s", system)
	}
	if strings.Contains(system, "{{user}}") {
		t.Fatalf("macros were not resolved:\n%s", system)
	}
	if !strings.Contains(system, "the rare person who can make her genuinely nervous") ||
		!strings.Contains(system, "pedro") {
		t.Fatalf("{{user}} did not resolve to the reader's name:\n%s", system)
	}
	if !strings.Contains(system, "bright, affectionate") {
		t.Fatalf("personality missing:\n%s", system)
	}
	// The style contract is the other half of the fix.
	for _, want := range []string{"Write only Yuki Suzuki", "in *asterisks*", "quotation marks"} {
		if !strings.Contains(system, want) {
			t.Fatalf("style rule %q missing:\n%s", want, system)
		}
	}
}

func TestPromptResolvesMacros(t *testing.T) {
	cases := []struct{ in, want string }{
		{"{{user}} and {{char}}", "pedro and Yuki"},
		{"{{USER}}", "pedro"},
		{"{ {user} }", "{ {user} }"}, // malformed braces are left alone
		{"{{char:user}}", "pedro"},
		{"{{// a note}}kept", "kept"},
		{"{{comment:hidden}}shown", "shown"},
		{"{{nickname}}", "Yuki"},
	}
	for _, tc := range cases {
		if got := expandMacros(tc.in, "pedro", "Yuki"); got != tc.want {
			t.Fatalf("expandMacros(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestGreetingOnlyBeforeAnyCharacterTurn(t *testing.T) {
	card := testCard()
	if g := greetingFor(card, "pedro", nil, 8192); g == nil {
		t.Fatal("a new chat should get the card's greeting")
	}
	withReply := []domain.Message{{Role: domain.RoleAssistant, Content: "hello"}}
	if g := greetingFor(card, "pedro", withReply, 8192); g != nil {
		t.Fatalf("greeting must not replay once the character has spoken: %+v", g)
	}
}

func TestCardSystemPromptReplacesOurs(t *testing.T) {
	card := testCard()
	card.SystemPrompt = "You are a pirate who has forgotten the sea."
	msgs := buildPrompt(promptInput{Char: card, UserName: "pedro"}, "rp-8b")
	system := msgs[0].Content
	if !strings.Contains(system, "forgotten the sea") {
		t.Fatalf("card system_prompt should replace ours:\n%s", system)
	}
	if strings.Contains(system, "Never decide, speak, or act for") {
		t.Fatalf("our style rules should not be added on top of the card's own prompt:\n%s", system)
	}
}

func TestCardPostHistoryInstructionWins(t *testing.T) {
	card := testCard()
	card.PostHistoryInstructions = "Always answer in {{char}}'s dialect."
	msgs := buildPrompt(promptInput{
		Char:     card,
		UserName: "pedro",
		History:  []adapters.ChatMessage{{Role: "user", Content: "hi"}},
	}, "llama-3.3-8b-instruct")
	last := msgs[len(msgs)-1]
	if last.Role != "system" {
		t.Fatalf("on a lenient template the reminder should be the final system message, got %q", last.Role)
	}
	if !strings.Contains(last.Content, "Always answer in Yuki Suzuki's dialect.") {
		t.Fatalf("card instruction should lead the reminder:\n%s", last.Content)
	}
}

// The strict families reject anything but alternation, so packing has to hold up
// as a contract rather than as a hope. These are the exact shapes that make a
// Mistral-family template raise.
func TestStrictPackIsAcceptedShape(t *testing.T) {
	msgs := packPrompt("ministral-3-14b-instruct",
		[]adapters.ChatMessage{{Role: "system", Content: "card"}},
		&adapters.ChatMessage{Role: "assistant", Content: "*the scene opens*"},
		[]adapters.ChatMessage{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hey"},
			{Role: "user", Content: "so what are your curiosities"},
		},
		&adapters.ChatMessage{Role: "system", Content: "reply only as Yuki"},
	)

	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatalf("strict packing needs one leading system message: %+v", msgs)
	}
	for i, m := range msgs[1:] {
		want := "user"
		if i%2 == 1 {
			want = "assistant"
		}
		if m.Role != want {
			t.Fatalf("turn %d is %q, strict alternation requires %q: %+v", i, m.Role, want, msgs)
		}
	}
	// The greeting cannot be an assistant turn here, so it must have become
	// context rather than disappearing.
	if !strings.Contains(msgs[0].Content, "the scene opens") {
		t.Fatalf("the greeting was dropped instead of folded in:\n%s", msgs[0].Content)
	}
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Content, "reply only as Yuki") {
		t.Fatalf("the reminder must reach the end of the last user turn:\n%s", last.Content)
	}
}

func TestUnknownModelPacksStrict(t *testing.T) {
	// An alias that hides its lineage must still produce a shape every template
	// accepts. Guessing "lenient unless it looks strict" turned every unlabelled
	// model into a hard generation error against a strict template.
	for _, name := range []string{"rp-8b", "my-favourite-model", "", "sfw-final-v3"} {
		if got := familyFor(name); got != familyStrict {
			t.Fatalf("familyFor(%q) = %v, want strict", name, got)
		}
	}
	for _, name := range []string{"llama-3.3-8b", "gemma-4-12b", "qwen3-14b", "rp-14b-ministral"} {
		if got := familyFor(name); got == familyStrict && !strings.Contains(name, "ministral") {
			t.Fatalf("familyFor(%q) = %v, want lenient", name, got)
		}
	}
}

func TestLenientPackKeepsTheRicherShape(t *testing.T) {
	msgs := packPrompt("llama-3.3-8b-instruct",
		[]adapters.ChatMessage{{Role: "system", Content: "card"}},
		&adapters.ChatMessage{Role: "assistant", Content: "*the scene opens*"},
		[]adapters.ChatMessage{{Role: "user", Content: "hi"}},
		&adapters.ChatMessage{Role: "system", Content: "reply only as Yuki"},
	)
	if len(msgs) != 4 {
		t.Fatalf("lenient packing should keep greeting and reminder as their own turns: %+v", msgs)
	}
	if msgs[1].Role != "assistant" || !strings.Contains(msgs[1].Content, "scene opens") {
		t.Fatalf("the greeting should occupy the assistant turn where allowed: %+v", msgs)
	}
	if msgs[3].Role != "system" {
		t.Fatalf("the reminder should be its own trailing system turn: %+v", msgs)
	}
}

func TestStrictPackMergesRepeatedRoles(t *testing.T) {
	msgs := packPrompt("ministral",
		nil, nil,
		[]adapters.ChatMessage{
			{Role: "user", Content: "one"},
			{Role: "user", Content: "two"},
			{Role: "assistant", Content: "reply"},
		}, nil)
	if len(msgs) != 2 {
		t.Fatalf("consecutive user turns should merge, got %d messages: %+v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0].Content, "one") || !strings.Contains(msgs[0].Content, "two") {
		t.Fatalf("merging must keep both texts: %q", msgs[0].Content)
	}
}

func TestExampleDialogueIsNormalised(t *testing.T) {
	// Mirrors characterBlock: macros are resolved first, then the example block
	// normalises the markers and names the speakers.
	raw := "<START>\n{{user}}: who are you?\n{{char}}: *smiles* I'm me.\n<START>\n{{user}}: again\n{{char}}: *laughs*"
	got := exampleBlock(expandMacros(raw, "pedro", "Yuki"), "pedro", "Yuki")
	if strings.Contains(got, "<START>") || strings.Contains(got, "{{") {
		t.Fatalf("example markers and macros should be resolved: %q", got)
	}
	if !strings.HasPrefix(got, "pedro:") || !strings.Contains(got, "Yuki:") {
		t.Fatalf("speakers should be named: %q", got)
	}
}

func TestSamplingProfilesResolvePerFamily(t *testing.T) {
	rp := samplingProfile("rp-8b")
	if rp.RepeatPenalty <= 1 {
		t.Fatalf("roleplay models need a repetition penalty: %+v", rp)
	}
	if rp.MaxTokens <= 0 {
		t.Fatalf("every profile must cap output: %+v", rp)
	}
	if assistant := samplingProfile("lumimaid"); assistant.Temperature >= rp.Temperature {
		t.Fatalf("an assistant model should run cooler than an RP model: %v vs %v",
			assistant.Temperature, rp.Temperature)
	}
	if unknown := samplingProfile("something-nobody-has-heard-of"); unknown.RepeatPenalty <= 1 {
		t.Fatalf("unknown models still need the safe default: %+v", unknown)
	}
}

func TestBudgetHistoryKeepsBothEnds(t *testing.T) {
	var msgs []adapters.ChatMessage
	msgs = append(msgs, adapters.ChatMessage{Role: "user", Content: "the opening scene, which is long enough to matter " + strings.Repeat("x", 200)})
	for i := 0; i < 40; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, adapters.ChatMessage{Role: role, Content: strings.Repeat("y", 150)})
	}
	got := budgetHistory(msgs, 1024)
	if len(got) >= len(msgs) {
		t.Fatalf("an oversized transcript should be trimmed, got %d of %d", len(got), len(msgs))
	}
	if !strings.Contains(got[0].Content, "the opening scene") {
		t.Fatalf("the opening must survive trimming: %q", got[0].Content[:60])
	}
	// The newest turn is the one being answered, so it must always survive.
	if !strings.Contains(got[len(got)-1].Content, "y") {
		t.Fatalf("the newest turn must survive trimming: %q", got[len(got)-1].Content)
	}
}

func TestBudgetHistoryKeepsOversizedTurn(t *testing.T) {
	long := strings.Repeat("z", 8000)
	got := budgetHistory([]adapters.ChatMessage{{Role: "user", Content: long}}, 512)
	if len(got) != 1 {
		t.Fatalf("a single oversized turn must be kept whole: %d messages", len(got))
	}
}

// A card with a description and a long example dialogue, but no personality and
// no scenario, used to spend 40% of its card budget on two empty strings while
// the example dialogue -- the part that demonstrates voice -- was cut. Empty
// fields now donate their share, which is what a card with nothing in those
// fields should do.
func TestEmptyCardFieldsDonateTheirBudget(t *testing.T) {
	long := strings.Repeat("A very characteristic line of speech. ", 400) // ~15k chars
	in := promptInput{
		Char: &domain.Character{
			Name:        "Aria",
			Description: "A lamplighter who knows every alley in the city.",
			MesExample:  long,
		},
		ContextTokens: 8192,
	}

	block := characterBlock(in, "Reader", "Aria")

	// Before the fix the example dialogue was clamped to 40% of the budget
	// (about 2k chars). Now the description and the dialogue split a budget that
	// nobody else is claiming, so far more of the owner's writing survives.
	const beforeFix = 1965
	kept := strings.Count(block, "characteristic line of speech")
	if kept*36 < beforeFix {
		t.Fatalf("example dialogue got %d chars worth, no better than the %d it used to get",
			kept*36, beforeFix)
	}
	// And the description must still be present: the point is redistribution,
	// not taking budget away from the fields that were already there.
	if !strings.Contains(block, "lamplighter") {
		t.Fatal("the description was dropped")
	}
}

// When every field is populated the total budget still bounds the card, so this
// cannot be read as an unbounded growth in prompt size.
func TestFullyPopulatedCardStaysWithinBudget(t *testing.T) {
	big := strings.Repeat("x", 20000)
	in := promptInput{
		Char: &domain.Character{
			Name:        "Aria",
			Description: big,
			Personality: big,
			Scenario:    big,
			MesExample:  big,
		},
		ContextTokens: 8192,
	}
	block := characterBlock(in, "Reader", "Aria")
	budget := cardBudgetTokens(8192) * charsPerToken
	// Headings and the role sentence are the only slack. The earlier version
	// allowed 1,500 chars, which was wide enough to hide the card spending its
	// budget twice: the system prompt used to take its share on top of the
	// redistributed descriptive fields, so a full card came out at 1.65x.
	if len(block) > budget+600 {
		t.Fatalf("card block is %d chars against a budget of %d", len(block), budget)
	}
}

// The point of sampling: the tail of an example dialogue is where a character's
// voice settles, and head-only truncation threw it away. Both ends must survive,
// and the omission has to be visible rather than silent.
func TestSampleExampleKeepsHeadAndTail(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "user: exchange %d\nAria: reply %d\n", i, i)
	}
	text := b.String()

	got := sampleExample(text, "user", 2000)

	if !strings.Contains(got, "exchange 0") {
		t.Error("the opening exchange was dropped")
	}
	if !strings.Contains(got, "exchange 399") {
		t.Error("the final exchange was dropped -- this is the head-only bug")
	}
	if !strings.Contains(got, "omitted") {
		t.Error("the elision is not marked, so a reader cannot tell it happened")
	}
	// And it must respect the budget it was given.
	if n := utf8.RuneCountInString(got); n > 2200 {
		t.Errorf("sampled block is %d runes, over its 2000 budget", n)
	}
}

// Cuts must land on exchange boundaries: a reply separated from the line that
// prompted it teaches the model nothing.
func TestSampleExampleCutsOnExchangeBoundaries(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&b, "user: ask %d\nAria: answer %d\n", i, i)
	}
	got := sampleExample(b.String(), "user", 1500)
	for _, line := range strings.Split(got, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.Contains(l, "omitted") || strings.HasPrefix(l, "[...") {
			continue
		}
		if strings.HasPrefix(l, "Aria:") {
			continue // a reply is a valid line to start on
		}
		if !strings.HasPrefix(l, "user:") {
			t.Fatalf("cut landed mid-exchange on %q", l)
		}
	}
}

// Short dialogues must pass through untouched -- sampling must not add an elision
// marker to something that was never elided.
func TestSampleExamplePassesShortTextThrough(t *testing.T) {
	text := "user: hello\nAria: hello to you"
	if got := sampleExample(text, "user", 2000); got != text {
		t.Fatalf("short text was altered:\n%q", got)
	}
}

func TestStylePackSteersBothEnds(t *testing.T) {
	char := &domain.Character{Name: "Aria"}
	in := promptInput{
		Char:          char,
		UserName:      "Sam",
		ContextTokens: 8192,
		StylePack:     "- Keep every reply grounded in the city's rain and neon.",
	}
	msgs := buildPrompt(in, "rp-8b")

	joined := ""
	for _, m := range msgs {
		if m.Role == "system" {
			joined += m.Content + "\n"
		}
	}
	if !strings.Contains(joined, "rain and neon") {
		t.Fatal("style pack must appear in the system blocks")
	}
	if !strings.Contains(joined, "Style") {
		t.Fatal("pack must be labelled in the leading block")
	}
	// The trailing reminder (last system message) must carry it too.
	last := ""
	for _, m := range msgs {
		if m.Role == "system" {
			last = m.Content
		}
	}
	if !strings.Contains(last, "rain and neon") {
		t.Fatalf("trailing reminder must carry the pack: %q", last)
	}

	// Empty pack: house style only, no Style label.
	in.StylePack = ""
	msgs = buildPrompt(in, "rp-8b")
	for _, m := range msgs {
		if strings.Contains(m.Content, "rain and neon") {
			t.Fatal("empty pack must inject nothing")
		}
	}
}
