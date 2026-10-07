package api

import (
	"strings"

	"github.com/mst/charplatform/internal/adapters"
)

// Prompt packing by model family.
//
// The rich prompt this builder assembles -- a character block, memory, a greeting,
// the transcript, and a closing reminder -- is not a shape every model can accept.
// Several families ship a chat template that *refuses* anything but strict
// alternation, and they fail loudly rather than degrading: a template with
// `raise_exception` rejects an assistant turn before the first user turn, and
// rejects a system message once the transcript has started. Both are things a
// roleplay prompt naturally wants to do.
//
// So the prompt is assembled rich and packed per family here, which is the layer
// every inference stack has and the one hand-written prompts usually skip:
//
//	strict  -- one leading system message, the transcript strictly alternating
//	           from the user, and the closing reminder folded into the last user
//	           turn. Accepted by every family, so it is the safe default.
//	lenient -- system messages anywhere and an assistant greeting turn, which
//	           several instruct families do allow and which places the card's
//	           opening in the role it was written for.
//
// The greeting is worth the distinction: as a real assistant turn it is the
// strongest style signal a card contains, because the model continues in kind
// rather than being told about it.

// promptFamily is how a model's chat template wants its messages arranged.
type promptFamily int

const (
	// familyLenient allows system messages after the transcript starts and an
	// assistant turn before the first user turn.
	familyLenient promptFamily = iota
	// familyStrict allows at most one leading system message and requires the
	// remaining turns to alternate user, assistant, user, ...
	familyStrict
)

// familyFor classifies a model by name.
//
// The default is strict, and that default is the whole point: strict is the only
// shape every template accepts, so an unrecognised model still works. Inferring
// the family the other way round -- guessing "lenient unless it looks like a
// Mistral" -- breaks on any alias that hides its lineage, which is most of them,
// and it breaks as a hard generation error rather than as degraded output.
//
// Lenient is therefore opt-in, for the families whose templates are known to
// allow a system message after the transcript and an assistant turn before the
// first user turn. The benefit of lenient is real -- the card's greeting can
// occupy the assistant role it was written for -- so the list is explicit and
// grows as models are verified.
func familyFor(model string) promptFamily {
	name := strings.ToLower(model)
	for _, stem := range []string{
		"llama", "gemma", "qwen", "olmo", "phi", "gpt-oss", "nemotron",
		"hermes", "openhermes", "aya", "command-r", "devstral", "granite",
	} {
		if strings.Contains(name, stem) {
			return familyLenient
		}
	}
	return familyStrict
}

// packPrompt arranges an assembled prompt for the model's template.
//
// input is the rich shape: leading system blocks, an optional greeting turn, the
// transcript, and an optional trailing reminder.
func packPrompt(model string, leading []adapters.ChatMessage, greeting *adapters.ChatMessage,
	transcript []adapters.ChatMessage, trailing *adapters.ChatMessage) []adapters.ChatMessage {

	var out []adapters.ChatMessage
	if familyFor(model) == familyStrict {
		out = packStrict(leading, greeting, transcript, trailing)
	} else {
		out = packLenient(leading, greeting, transcript, trailing)
	}
	return enforceWindow(out, promptWindow)
}

// promptWindow is the ceiling enforceWindow holds the assembled prompt to. It is
// a package variable rather than a parameter so the existing packPrompt
// signature, which several tests call directly, stays as it was.
var promptWindow int

// enforceWindow is the last line of defence.
//
// Every other budget in this package is a nominal share held against a block, and
// shares can be wrong in aggregate: blocks get added, a greeting joins the system
// block, the packer merges and concatenates messages in ways that add framing a
// block-level estimate never saw. Measuring the finished prompt and shedding
// transcript turns until it fits means an envelope bug shows up as a slightly
// shorter conversation instead of a backend rejection.
//
// Only transcript turns are dropped. The system block is the character, and
// truncating it would be worse than the error this prevents.
func enforceWindow(msgs []adapters.ChatMessage, window int) []adapters.ChatMessage {
	if window <= 0 {
		return msgs
	}
	total := func(in []adapters.ChatMessage) int {
		n := 0
		for _, m := range in {
			n += estimateTokens(m.Content) + 4
		}
		return n
	}
	for total(msgs) > window {
		// Drop the oldest transcript turn. roleOf returns "" for a system block,
		// so testing for a non-empty role is what actually excludes the character
		// -- testing for a role that is not "system" does not, because "system" is
		// not one of the roles roleOf can return. Getting that backwards meant a
		// prompt whose system block alone was over the window lost the character
		// instead of the turns.
		idx := -1
		for i := len(msgs) - 1; i >= 0; i-- {
			if roleOf(msgs[i]) != "" {
				idx = i
				break
			}
		}
		if idx < 0 {
			return msgs // only system blocks left; nothing safe to drop
		}
		msgs = append(msgs[:idx], msgs[idx+1:]...)
		if len(msgs) == 0 {
			break
		}
	}
	return msgs
}

// packStrict produces the shape every template accepts.
func packStrict(leading []adapters.ChatMessage, greeting *adapters.ChatMessage,
	transcript []adapters.ChatMessage, trailing *adapters.ChatMessage) []adapters.ChatMessage {

	// One system message, since a second one after the transcript would be
	// rejected -- and after the transcript starts even the first is rejected, so
	// everything goes up front.
	system := mergeSystem(leading)

	// The greeting cannot occupy an assistant turn before the user has spoken,
	// so it becomes scene-setting context in the system block. Still far more
	// effective than omitting it.
	if greeting != nil && strings.TrimSpace(greeting.Content) != "" {
		system = appendBlock(system, "The scene opens like this:\n"+strings.TrimSpace(greeting.Content))
	}

	out := make([]adapters.ChatMessage, 0, len(transcript)+2)
	if system != "" {
		out = append(out, adapters.ChatMessage{Role: "system", Content: system})
	}

	// Strict alternation from the user. The first transcript turn must be a user
	// turn, so an assistant turn that somehow leads is dropped rather than
	// merged backwards into nothing.
	for _, m := range transcript {
		r := roleOf(m)
		if r == "" {
			continue
		}
		switch prev := lastRole(out); {
		case prev == r:
			// Two turns in a row would be rejected. Merge rather than drop: an
			// unmerged turn loses information, a merged one only loses the role
			// boundary that could not be expressed anyway.
			out[len(out)-1].Content += "\n\n" + m.Content
		case prev == "" && r != "user":
			// A transcript that opens with the character cannot be expressed here.
			continue
		default:
			out = append(out, adapters.ChatMessage{Role: r, Content: m.Content})
		}
	}

	// The reminder has to live in the last user turn: it cannot be a system
	// message here, and a trailing user turn of its own would break alternation.
	if trailing != nil && strings.TrimSpace(trailing.Content) != "" {
		reminder := strings.TrimSpace(trailing.Content)
		if n := len(out) - 1; n >= 0 && out[n].Role == "user" {
			out[n].Content += "\n\n(" + reminder + ")"
		} else {
			out = append(out, adapters.ChatMessage{Role: "user", Content: reminder})
		}
	}
	return out
}

// packLenient keeps the richer arrangement for templates that allow it.
func packLenient(leading []adapters.ChatMessage, greeting *adapters.ChatMessage,
	transcript []adapters.ChatMessage, trailing *adapters.ChatMessage) []adapters.ChatMessage {

	out := make([]adapters.ChatMessage, 0, len(leading)+len(transcript)+2)
	out = append(out, leading...)
	if greeting != nil && strings.TrimSpace(greeting.Content) != "" {
		out = append(out, *greeting)
	}
	out = append(out, transcript...)
	if trailing != nil && strings.TrimSpace(trailing.Content) != "" {
		out = append(out, *trailing)
	}
	return out
}

func roleOf(m adapters.ChatMessage) string {
	switch strings.ToLower(strings.TrimSpace(m.Role)) {
	case "user":
		return "user"
	case "assistant", "model":
		return "assistant"
	}
	return ""
}

func lastRole(msgs []adapters.ChatMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	return roleOf(msgs[len(msgs)-1])
}

// mergeSystem folds every leading system message into one, in order.
func mergeSystem(leading []adapters.ChatMessage) string {
	parts := make([]string, 0, len(leading))
	for _, m := range leading {
		if content := strings.TrimSpace(m.Content); content != "" {
			parts = append(parts, content)
		}
	}
	return strings.Join(parts, "\n\n")
}

func appendBlock(block, addition string) string {
	block = strings.TrimSpace(block)
	if block == "" {
		return addition
	}
	return block + "\n\n" + addition
}
