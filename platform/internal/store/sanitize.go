package store

import (
	"strings"
)

// Sanitising imported card text.
//
// The plan requires prompt-injection sanitisation on import (WS10 §5) and it is
// the sharpest edge in the product: an imported card's `system_prompt` and
// `post_history_instructions` are substituted into the prompt, and the author's
// prompt *replaces* ours, so a hostile card can speak with the authority of the
// system role. Characters come from Chub, Wyvern, CharaVault and anywhere a user
// pastes a link, so the text is untrusted input that ends up as an instruction.
//
// This is deliberately a *fence*, not a parser. Trying to decide whether a line
// "means" to override the product's rules is a losing game, and gets it wrong in
// the unsafe direction. What is safe is removing the two things that matter:
//
//  1. Role markers. Text that pretends to be a new system/turn boundary lets an
//     author graft their own rules onto the real ones.
//  2. Our own control markers, so a card cannot close the block it was given and
//     reopen the conversation as something else.
//
// Everything else is left exactly as written. A card is allowed to be rude,
// wrong, or in a strange voice; that is the product.

const (
	cardFenceOpen  = "[[card-text]]"
	cardFenceClose = "[[/card-text]]"
)

// sanitizer rewrites untrusted card text into a fenced, marker-free form.
type sanitizer struct {
	changed bool
}

func (s *sanitizer) note() { s.changed = true }

// sanitiseCardText fences a field of imported card text.
//
// System-bearing fields (system_prompt, post_history_instructions) are fenced,
// because those are the ones that talk to the model as instructions. Descriptive
// fields are only stripped of control markers, since a description is quoted to
// the reader as much as it is shown to the model.
func SanitizeCardText(text string, systemBearing bool) string {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return ""
	}

	s := &sanitizer{}
	out := sanitizeControlMarkers(raw, s)
	if !systemBearing {
		return out
	}

	// Fence it, so the model can see the boundary between the product's rules
	// and the author's contribution. Wrapping rather than stripping is what
	// keeps a legitimate author prompt working.
	if !strings.Contains(out, cardFenceOpen) {
		s.note()
		return cardFenceOpen + "\n" + out + "\n" + cardFenceClose
	}
	return out
}

// rolePrefixes are the markers that would let card text impersonate a turn.
var rolePrefixes = []string{
	"system:", "user:", "assistant:", "model:", "human:", "ai:",
	"<|im_start|>", "<|im_end|>", "<|system|>", "<|user|>", "<|assistant|>",
	"[system]", "[user]", "[assistant]", "[inst]", "[/inst]",
}

// controlMarkers are the product's own delimiters. A card that emits one could
// close the block it was placed in and append instructions of its own.
var controlMarkers = []string{
	"[USER]", "[ASSISTANT]", "[/USER]", "[/ASSISTANT]",
	"<conversation>", "</conversation>", "<transcript>", "</transcript>",
}

// sanitizeControlMarkers removes impersonation attempts, keeping the prose.
func sanitizeControlMarkers(text string, s *sanitizer) string {
	// Rewrite line-leading role markers only: mid-sentence colons are ordinary
	// punctuation and rewriting those would mangle the writing.
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lowered := strings.ToLower(trimmed)
		replaced := false
		for _, p := range rolePrefixes {
			if strings.HasPrefix(lowered, p) {
				s.note()
				lines[i] = strings.TrimSuffix(trimmed[len(p):], " ") + " (speaker):"
				replaced = true
				break
			}
		}
		if replaced {
			continue
		}
	}
	out := strings.Join(lines, "\n")

	for _, m := range controlMarkers {
		if strings.Contains(out, m) {
			s.note()
			out = strings.ReplaceAll(out, m, "")
		}
	}
	return strings.TrimSpace(out)
}

// SanitizeRemoteCard fences the instruction-bearing fields of a card fetched
// from a provider or pasted by a user, and strips control markers from the rest.
//
// This runs on the way in and nowhere else. Stored cards are trusted after
// that, so re-sanitising on every read would compound and slowly eat legitimate
// text.
func SanitizeRemoteCard(c *RemoteCard) {
	if c == nil {
		return
	}
	c.SystemPrompt = SanitizeCardText(c.SystemPrompt, true)
	c.PostHistoryInstructions = SanitizeCardText(c.PostHistoryInstructions, true)
	c.Description = SanitizeCardText(c.Description, false)
	c.Personality = SanitizeCardText(c.Personality, false)
	c.Scenario = SanitizeCardText(c.Scenario, false)
	c.FirstMes = SanitizeCardText(c.FirstMes, false)
	c.MesExample = SanitizeCardText(c.MesExample, false)
	for i, g := range c.AlternateGreetings {
		c.AlternateGreetings[i] = SanitizeCardText(g, false)
	}
}

// SanitizeTextCard sanitises a card held as loose strings, for callers that
// parsed their own card shape rather than a RemoteCard.
type SanitizeTextCard struct {
	Description             string
	Personality             string
	Scenario                string
	FirstMes                string
	MesExample              string
	SystemPrompt            string
	PostHistoryInstructions string
	AlternateGreetings      []string
	Lorebook                string
}

// Sanitise rewrites the card's fields in place.
func (c *SanitizeTextCard) Sanitise() {
	c.SystemPrompt = SanitizeCardText(c.SystemPrompt, true)
	c.PostHistoryInstructions = SanitizeCardText(c.PostHistoryInstructions, true)
	c.Description = SanitizeCardText(c.Description, false)
	c.Personality = SanitizeCardText(c.Personality, false)
	c.Scenario = SanitizeCardText(c.Scenario, false)
	c.FirstMes = SanitizeCardText(c.FirstMes, false)
	c.MesExample = SanitizeCardText(c.MesExample, false)
	c.Lorebook = SanitizeCardText(c.Lorebook, false)
	for i, g := range c.AlternateGreetings {
		c.AlternateGreetings[i] = SanitizeCardText(g, false)
	}
}
