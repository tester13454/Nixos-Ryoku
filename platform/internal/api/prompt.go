package api

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/domain"
)

// Character prompt assembly.
//
// The previous prompt was one sentence plus two card fields, which is why replies
// read as a generic assistant: the card's `description` -- where most cards
// actually keep the character -- was never sent, `{{user}}` was never resolved,
// the opening message and the author's own example dialogue were ignored, and
// nothing told the model what "in character" was supposed to mean.
//
// The stack below follows the order the major roleplay frontends converged on,
// which is also the order the models were tuned on:
//
//	role instruction  -> what kind of reply is wanted, and in what shape
//	character block   -> who they are (description, personality, scenario)
//	example dialogue  -> the author's demonstration of their voice
//	recalled memory   -> what is already established between us
//	transcript        -> what has been said
//	post-history      -> a final reminder, sitting closest to the generation
//
// The trailing instruction is last on purpose: models weight the end of a long
// prompt most heavily, which is exactly what a style reminder needs and what the
// single leading sentence could not do.

// promptStyle is the shape we ask for when the card does not override it.
//
// These are phrased as instructions to follow rather than prohibitions to avoid.
// That is not a stylistic choice: instruction-tuned models follow "write it this
// way" considerably more reliably than "do not do that", and a rule list of
// don'ts reads to a small model as a list of things to mention.
const promptStyle = `Write %[1]s's next reply in a fictional chat between %[1]s and %[2]s.

- Write only %[1]s. Never decide, speak, or act for %[2]s, and never assume what %[2]s does next; leave %[2]s free to answer.
- Show %[1]s acting rather than reporting on %[1]s: physical actions, gestures and expressions go in *asterisks*, spoken words in quotation marks.
- Answer what %[2]s just said or did. Pick up the specific thing that was raised instead of restating the scene or asking a generic question back.
- Let the length follow the moment. A short answer can be the right answer; do not pad to fill space.
- Keep %[1]s's voice consistent with how %[1]s has already spoken in this chat.
- Write prose only. No lists, headings, stage directions, or remarks outside the character.
- Keep clichés out: no "little did I know", no "a mix of", no "I can't help but", no narrating what was just said back at %[2]s.`

// promptAntiSlop is the trailing reminder. It repeats the highest-value rules
// immediately before generation, which is where a small model's attention is
// most available, and says how to recover rather than only what to avoid.
const promptAntiSlop = `Remember: reply only as %[1]s, in %[1]s's own voice, acting rather than explaining. %[2]s`

// expandMacros resolves the card macros that carry meaning in a prompt.
//
// The character-card specs require `{{user}}` and `{{char}}` to be resolved in
// every prompt-bearing field, and cards rely on it: a card that says "{{user}} is
// the only person who can make her nervous" is meaningless to a model that
// receives the braces literally. Comment forms are stripped rather than left in
// place, since a leftover `{{// note}}` is noise the model may try to honour.
//
// Only the deterministic macros are handled here. The randomising ones
// (`{{random:}}`, `{{pick:}}`, `{{roll:}}`) are deliberately not implemented: a
// value that changed per call would make one character's description differ
// between the system prompt and a later re-read of the same card.
var (
	macroUser    = regexp.MustCompile(`(?i)\{\{\s*user\s*\}\}`)
	macroChar    = regexp.MustCompile(`(?i)\{\{\s*char\s*\}\}`)
	macroNick    = regexp.MustCompile(`(?i)\{\{\s*nickname\s*\}\}`)
	macroCharVar = regexp.MustCompile(`(?i)\{\{\s*char\s*:\s*([^}]*)\}\}`)
	macroComment = regexp.MustCompile(`(?i)\{\{\s*(?://|comment)[^}]*\}\}`)
)

// expandMacros resolves card macros against the two names that matter here.
func expandMacros(text, userName, charName string) string {
	if text == "" {
		return ""
	}
	// `{{char:Whatever}}` picks a specific field form of the name; the default is
	// the character's own name.
	text = macroCharVar.ReplaceAllStringFunc(text, func(m string) string {
		field := macroCharVar.FindStringSubmatch(m)[1]
		if strings.EqualFold(strings.TrimSpace(field), "user") {
			return userName
		}
		return charName
	})
	text = macroComment.ReplaceAllString(text, "")
	text = macroUser.ReplaceAllString(text, userName)
	text = macroNick.ReplaceAllString(text, charName)
	text = macroChar.ReplaceAllString(text, charName)
	return strings.TrimSpace(text)
}

// promptInput is everything the builder needs. Passing a struct keeps the
// argument list honest as the prompt grows.
type promptInput struct {
	Char     *domain.Character
	UserName string
	Group    bool
	Memory   string
	History  []adapters.ChatMessage
	// Greeting is the card's opening message, supplied when the chat has no
	// character turn of its own yet.
	Greeting *adapters.ChatMessage
	// ContextTokens is the model's window, used to give the card a budget.
	//
	// Card text is stored whole rather than trimmed on the way in, because a
	// card is a document and truncating it at import time loses the author's
	// words permanently, with no way to get them back. The prompt is where a
	// budget belongs: it is a working document assembled per turn, and being
	// generous with it costs nothing.
	ContextTokens int
	// StylePack carries the active steering pack's directives (empty for
	// the house default). It is injected at both ends of the prompt —
	// after the card's style block and inside the trailing reminder —
	// because small models weight the prompt ends most heavily.
	StylePack string
}

// cardBudgetFraction is the share of the window available for *static* character
// material -- the card and the lorebook together. The transcript takes
// historyBudgetFraction and the reply needs the remainder, so the two together
// are held to 0.8 and neither is given the lion's share.
//
// The lorebook is drawn from this same pool rather than added beside it. It used
// to be budgeted as a percentage of the card and appended on top, which put the
// envelope at 0.32 + 0.08 + 0.15 + 0.48 = 1.03 of the window -- an overflow
// that only appeared for characters that actually shipped a world book, so the
// envelope test could not see it.
//
// This was raised from 0.2 because a card's example dialogue is where its voice
// is demonstrated, and at 0.2 a card with a long dialogue lost roughly four
// fifths of it -- enough to make the character reply off-theme, which reads as
// the model "not knowing" the character. The history it was taken from is
// summarised further back by the memory engine (L2 summaries), so the raw
// transcript is the cheaper thing to shrink.
const cardBudgetFraction = 0.32

// memoryBudgetFraction is the share of the window the recalled-memory block may
// occupy. Together with the card and the transcript it is held to the envelope
// in TestThePromptFitsTheWindow.
//
// On a settled conversation the greeting is absent -- it only opens a chat that
// has no assistant turn yet -- so card + history + memory is the binding sum,
// and 0.18 leaves the remainder for the trailing reminder and the packer.
const memoryBudgetFraction = 0.15

// cardFieldWeights is what the card budget is divided by. The post-history
// instruction is included even though it is emitted after the transcript, so its
// allowance is reserved from the same pool rather than added on top.
const (
	cardWeightSystem      = 0.5
	cardWeightDescription = 0.35
	cardWeightPersonality = 0.2
	cardWeightScenario    = 0.2
	cardWeightExample     = 0.4
	cardWeightPostHistory = 0.15
)

var cardWeightTotal = cardWeightSystem + cardWeightDescription + cardWeightPersonality +
	cardWeightScenario + cardWeightExample + cardWeightPostHistory

// postHistoryAllowance is the trailing card instruction's share of the card
// budget.
func postHistoryAllowance(contextTokens int) int {
	budget := staticCardBudgetTokens(contextTokens) * charsPerToken
	return int(float64(budget) * cardWeightPostHistory / cardWeightTotal)
}

// memoryBudgetChars is the memory block's allowance in characters.
func memoryBudgetChars(contextTokens int) int {
	if contextTokens <= 0 {
		contextTokens = defaultContextBudget
	}
	return int(float64(contextTokens) * memoryBudgetFraction * charsPerToken)
}

// greetingShare is how much of the card budget the opening scene may take. It is
// generous because a scene is what the reply has to continue, and cutting one in
// the middle leaves the model writing after a cliff edge.
const greetingShare = 0.6

// minimumCardBudgetTokens keeps a small model from starving the card. At 3
// characters per token this is a little over 1,500 characters, which is enough
// for a description and an example dialogue but not for a novel.
const minimumCardBudgetTokens = 512

// staticCardBudgetTokens is the card's own share of the static budget, after the
// lorebook's allowance has been set aside.
//
// Lorebook entries are the same kind of material as the card -- world facts and
// voice the author wrote by hand -- so they compete for the same pool instead of
// consuming a pool of their own on top of it.
func staticCardBudgetTokens(contextTokens int) int {
	return int(float64(cardBudgetTokens(contextTokens)) * (1 - lorebookBudgetFraction))
}

// cardBudgetTokens is how much of the window the static material (card and
// lorebook together) may use.
func cardBudgetTokens(contextTokens int) int {
	if contextTokens <= 0 {
		contextTokens = defaultContextBudget
	}
	tokens := int(float64(contextTokens) * cardBudgetFraction)
	if tokens < minimumCardBudgetTokens {
		tokens = minimumCardBudgetTokens
	}
	return tokens
}

// clampToRunes shortens text to a rune budget, marking that it was cut.
//
// The ellipsis matters more here than anywhere else in the prompt: a block that
// simply stops reads to the model as a deliberate ending, and it will happily
// write the character's next scene to match.
func clampToRunes(text string, max int) string {
	if max <= 0 {
		return ""
	}
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= max {
		return text
	}
	if max <= 1 {
		return "…"
	}
	// The ellipsis is part of the text, so it has to come out of the allowance
	// rather than be added on top -- otherwise every clamped field came back one
	// rune over its own budget.
	return strings.TrimSpace(string([]rune(text)[:max-1])) + "…"
}

// buildPrompt assembles the prompt for one turn and packs it for the model.
//
// The parts are built rich and then arranged for the model's template, because
// the arrangement is family-specific and several families reject anything but
// strict alternation. See promptpack.go.
func buildPrompt(in promptInput, model string) []adapters.ChatMessage {
	user := strings.TrimSpace(in.UserName)
	if user == "" {
		user = "the user"
	}
	name := strings.TrimSpace(in.Char.Name)
	if name == "" {
		name = "the character"
	}

	leading := []adapters.ChatMessage{{
		Role:    "system",
		Content: characterBlock(in, user, name),
	}}

	// Lorebook sits between the card and the recalled memory, which is the order
	// the plan specifies: static card, then world facts, then what was recalled,
	// then the transcript. It used to be accepted on import, stored, and never
	// sent -- so a card that shipped with a world book lost it silently.
	//
	// Keyed entries are only worth their tokens if the fiction is actually
	// talking about them, so they are matched against the recent transcript as
	// well as the card itself.
	if lore := lorebookSection(in, user, name); lore != "" {
		leading = append(leading, adapters.ChatMessage{Role: "system", Content: lore})
	}

	// The recalled memory block is budgeted like everything else. It used to be
	// appended verbatim, bounded only by how many cards recall happened to
	// return, so a user with five verbose memories could push the assembled
	// prompt past the model's window -- and a backend answers that by erroring
	// rather than by quietly dropping the oldest turns.
	if mem := memorySection(in, in.ContextTokens); mem != "" {
		leading = append(leading, adapters.ChatMessage{Role: "system", Content: mem})
	}

	// The closing reminder, after the transcript so it is the last thing read.
	tail := fmt.Sprintf(promptAntiSlop, name, user)
	if pack := expandMacros(clampToRunes(strings.TrimSpace(in.StylePack), 400), user, name); pack != "" {
		// The pack's reminder sits between the card's post-history and the
		// anti-slop line: closest to generation short of card-author prose.
		tail = clampToRunes(pack, 400) + "\n\n" + tail
	}
	if phi := expandMacros(strings.TrimSpace(in.Char.PostHistoryInstructions), user, name); phi != "" {
		// A card author's own trailing instruction outranks our default: the
		// spec gives it precedence for exactly this slot.
		//
		// It is clamped here, which it never was. It sits outside characterBlock
		// because it belongs after the transcript, but it is still card prose, and
		// appending it raw meant a card with a long trailing instruction could add
		// thousands of tokens on top of a prompt that had already spent its
		// budget. The allowance is a share of the card budget, taken as though it
		// were one more weighted field.
		tail = clampToRunes(phi, postHistoryAllowance(in.ContextTokens)) + "\n\n" + tail
	}
	// The transcript is trimmed here as well as by the callers. Every other part
	// of the prompt is budgeted in this function, so leaving this one to the
	// caller meant the envelope held only as long as every caller remembered --
	// and a caller that passed raw history produced a prompt of eight million
	// tokens. Trimming is idempotent, so doing it twice costs nothing.
	trailing := &adapters.ChatMessage{Role: "system", Content: tail}

	// Budget the transcript against what is actually left, not against a fixed
	// fraction of the window.
	//
	// Every block above is clamped against its own nominal share, but those
	// shares are independent: headings, the role preamble, the group note, the
	// trailing reminder and the greeting all sit outside any field's allowance.
	// So the static side can finish modestly over its share while the transcript
	// still took its full 0.48, and the assembled prompt crossed the window.
	// Measuring what was actually written -- and letting the transcript absorb
	// the difference -- is what makes the sum hold rather than approximately
	// hold.
	window := in.ContextTokens
	if window <= 0 {
		window = defaultContextBudget
	}
	staticTokens := tailReserveTokens()
	for _, m := range leading {
		staticTokens += estimateTokens(m.Content) + 4
	}
	transcript := budgetHistoryTo(in.History, window-staticTokens-replyReserveTokens)

	// Hand the ceiling to the packer so the assembled result is verified, not
	// assumed to fit.
	promptWindow = window
	defer func() { promptWindow = 0 }()

	return packPrompt(model, leading, in.Greeting, transcript, trailing)
}

// characterBlock is the role instruction plus everything known about the
// character. Only card content the owner controls goes in here -- never backend
// configuration, model routing, or another character's card.
func characterBlock(in promptInput, user, name string) string {
	var b strings.Builder

	// The card shares one budget, split by how much each field changes the
	// reply. Description wins because it is what the character *is*; the example
	// dialogue comes next because demonstrated voice beats described voice.
	budget := staticCardBudgetTokens(in.ContextTokens) * charsPerToken

	// The card's own main prompt replaces ours when the author supplied one, and
	// it is budgeted alongside the rest rather than added on top: a full card
	// used to spend its whole share on the descriptive fields *and* the same
	// share again on the system prompt, so it came out at 1.65x its budget and
	// quietly pushed everything else out of the window.
	type section struct {
		heading string
		body    string
		weight  float64
	}
	var populated []section

	sys := expandMacros(strings.TrimSpace(in.Char.SystemPrompt), user, name)
	if sys != "" {
		populated = append(populated, section{"How " + name + " is to be treated", sys, cardWeightSystem})
	}

	if desc := expandMacros(strings.TrimSpace(in.Char.Description), user, name); desc != "" {
		populated = append(populated, section{"About " + name, desc, cardWeightDescription})
	}
	if p := expandMacros(strings.TrimSpace(in.Char.Personality), user, name); p != "" {
		populated = append(populated, section{"Personality", p, cardWeightPersonality})
	}
	if sc := expandMacros(strings.TrimSpace(in.Char.Scenario), user, name); sc != "" {
		populated = append(populated, section{"Setting", sc, cardWeightScenario})
	}
	if ex := expandMacros(strings.TrimSpace(in.Char.MesExample), user, name); ex != "" {
		populated = append(populated, section{"How " + name + " speaks", exampleBlock(ex, user, name), cardWeightExample})
	}

	// Divide the one budget between whichever fields the card actually has, so
	// an absent personality or scenario hands its share to what is there.
	if total := 0.0; true {
		for _, sec := range populated {
			total += sec.weight
		}
		// The post-history slice is reserved even though it is written elsewhere,
		// so it must come off the total the other fields divide between.
		total += cardWeightPostHistory
		if total <= 0 {
			total = 1
		}
		for i, sec := range populated {
			allowance := int(float64(budget) * sec.weight / total)
			body := sec.body
			if sec.heading == "How "+name+" speaks" {
				// Sampled rather than merely truncated: see sampleExample.
				body = sampleExample(body, user, allowance)
			} else {
				body = clampToRunes(body, allowance)
			}
			populated[i].body = body
		}
	}

	// Our own style block only appears when the author did not write one, and it
	// is a fixed sentence rather than card prose, so it does not compete for the
	// budget.
	if sys == "" {
		b.WriteString(fmt.Sprintf(promptStyle, name, user))
		b.WriteString("\n\n")
	}
	b.WriteString(fmt.Sprintf("You are %s, in a private roleplay chat with %s.\n", name, user))

	// The purchased steering pack sits after the card, before the memory and
	// transcript: it shapes the whole scene, and it is short enough (a handful
	// of lines, clamped) that it does not compete for the card budget.
	if pack := expandMacros(clampToRunes(strings.TrimSpace(in.StylePack), 900), user, name); pack != "" {
		b.WriteString("\n")
		b.WriteString(labelled("Style", pack))
		b.WriteString("\n")
	}

	for _, sec := range populated {
		b.WriteString("\n")
		b.WriteString(labelled(sec.heading, sec.body))
		b.WriteString("\n")
	}

	if in.Group {
		b.WriteString("\nThis is a group chat: each turn is prefixed with its speaker's name. " +
			"Reply as yourself only, in your own voice, and do not write the other members' lines.")
	}
	return strings.TrimSpace(b.String())
}

// labelled gives a block a heading. Headings are how the reference frontends
// mark where background ends and the transcript begins, and they measurably help
// a small model keep the two apart.
func labelled(label, body string) string {
	return label + ":\n" + body
}

// exampleBlock formats the author's example dialogue for few-shot use.
//
// Cards write examples as alternating `{{char}}:` / `{{user}}:` lines, sometimes
// with the legacy `<START>` marker between blocks. Those markers are a
// front-end convention with no meaning to a model, so they are dropped, and the
// speaker prefixes are resolved to the real names.
func exampleBlock(raw, user, charName string) string {
	text := strings.ReplaceAll(raw, "<START>", "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, strings.ToLower(charName)+":"):
			trimmed = charName + ":" + trimmed[len(charName)+1:]
		case strings.HasPrefix(lower, strings.ToLower(user)+":"):
			trimmed = user + ":" + trimmed[len(user)+1:]
		}
		out = append(out, trimmed)
	}
	return strings.Join(out, "\n")
}

// sampleExample fits an example dialogue into a budget by keeping its head and
// its tail rather than its head alone.
//
// Taking only the head quietly cost the card its voice: a model's register is at
// its most settled in the later exchanges, where the character has stopped
// introducing themselves, so a head-only cut kept the introduction and threw
// away the demonstration. Both ends are kept, cut on exchange boundaries so a
// reply is never separated from the line that prompted it.
func sampleExample(text string, user string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if utf8.RuneCountInString(text) <= budget {
		return text
	}

	lines := strings.Split(text, "\n")
	// A dialogue with no line structure has no exchange boundaries to cut on, so
	// there is nothing to sample: fall back to a plain head cut rather than
	// returning nothing at all.
	if len(lines) < 2 {
		return clampToRunes(text, budget)
	}
	// rune offset of each line start, so a character budget becomes line indices.
	offset := make([]int, len(lines)+1)
	for i, l := range lines {
		offset[i+1] = offset[i] + utf8.RuneCountInString(l) + 1 // +1 for the newline
	}
	n := len(lines)

	// This card's marker for the reader: either the display name it uses, or the
	// generic one. Exchange boundaries are the lines that start with it.
	reader := strings.ToLower(strings.TrimSpace(user)) + ":"
	if reader == ":" {
		reader = "user:"
	}
	isBoundary := func(l string) bool {
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(l)), reader)
	}

	headBudget := budget * 55 / 100
	tailBudget := budget - headBudget

	// Walk in from the head, then back off to the nearest exchange boundary at or
	// before the limit so a turn is never cut in half.
	headEnd := 0
	for headEnd < n && offset[headEnd+1] <= headBudget {
		headEnd++
	}
	for headEnd > 0 && headEnd < n && !isBoundary(lines[headEnd]) && offset[headEnd] > headBudget/2 {
		headEnd--
	}

	tailStart := n
	for tailStart > 0 && offset[n]-offset[tailStart-1] <= tailBudget {
		tailStart--
	}
	for tailStart < n && tailStart > 0 && !isBoundary(lines[tailStart]) && offset[n]-offset[tailStart] > tailBudget/2 {
		tailStart++
	}

	if tailStart <= headEnd {
		return strings.TrimSpace(strings.Join(lines[:headEnd], "\n"))
	}
	head := strings.TrimSpace(strings.Join(lines[:headEnd], "\n"))
	tail := strings.TrimSpace(strings.Join(lines[tailStart:], "\n"))
	switch {
	case head == "":
		return tail
	case tail == "":
		return head
	}
	return head + "\n\n[... earlier exchanges omitted ...]\n\n" + tail
}

// openingTurn returns the card's first message as an assistant turn, for a chat
// that has no assistant messages yet.
//
// The opening is not an instruction to imitate -- it is shown as something the
// character actually said, which is how the model learns the expected register
// and reply length. A card's own greeting is the strongest style signal it
// contains, and skipping it is why fresh chats open out of nowhere.
func openingTurn(char *domain.Character, user, charName string, contextTokens int) (adapters.ChatMessage, bool) {
	// The opening is scene-setting, so it gets its own share of the window rather
	// than competing with the card block: it is the one part of the prompt the
	// model is meant to be reading as prose rather than as instructions.
	budget := int(float64(staticCardBudgetTokens(contextTokens)) * charsPerToken * greetingShare)
	first := clampToRunes(expandMacros(strings.TrimSpace(char.FirstMes), user, charName), budget)
	if first == "" {
		return adapters.ChatMessage{}, false
	}
	return adapters.ChatMessage{Role: "assistant", Content: first}, true
}

// memorySection renders the recalled-memory block within its allowance.
//
// It exists so the clamp that buildPrompt performs is a named, testable unit
// rather than an inline call, and so a future caller cannot forget it.
// memorySection renders the recalled memory block.
//
// Macros are expanded here, and that is the substantive part of this function.
// The memory text is assembled from the engine's own extractions and from cards
// the reader wrote, and both of those can carry `{{user}}` -- an imported card
// says "{{user}} was at the beach", and a reader's own memory card can too. Every
// other block goes through expandMacros; the memory block did not, so a literal
// "{{user}}" reached the model verbatim inside the one section that describes what
// the character remembers about this person.
//
// A card that remembers something about the reader is precisely where a literal
// macro is most confusing: the model is told the reader is named "{{user}}" by the
// block that is supposed to know who they are.
func memorySection(in promptInput, contextTokens int) string {
	mem := strings.TrimSpace(in.Memory)
	if mem == "" {
		return ""
	}
	userName := strings.TrimSpace(in.UserName)
	if userName == "" {
		userName = "the user"
	}
	charName := strings.TrimSpace(in.Char.Name)
	if charName == "" {
		charName = "the character"
	}
	mem = expandMacros(mem, userName, charName)
	return clampToRunes(mem, memoryBudgetChars(contextTokens))
}

// tailReserveTokens is how much of the window the trailing reminder occupies.
//
// Measured from the real text rather than assumed, so tightening or lengthening
// the reminder cannot silently eat into another part's budget.
// replyReserveTokens is what the window leaves for the model's own reply. The
// transcript is budgeted against the remainder after this, because a prompt that
// fills the window completely leaves the model nothing to answer with, and the
// backend rejects that.
const replyReserveTokens = 256

func tailReserveTokens() int {
	return estimateTokens(strings.ReplaceAll(promptAntiSlop, "%s", "Aria"))
}
