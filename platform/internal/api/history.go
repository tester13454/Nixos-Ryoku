package api

import (
	"strings"
	"unicode/utf8"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/domain"
)

// History windowing.
//
// The transcript used to be a flat "last 50 messages", which silently assumes a
// context window big enough to hold a card, recalled memories and fifty exchanges
// -- fine for a 128k hosted model, fatal for the 8k local ones this deployment
// actually runs. When a prompt exceeds the window the backend truncates it, and
// the oldest thing lost is usually the opening message: the model then has no idea
// where the scene is and starts inventing one.
//
// So the window is built here instead, with three rules:
//
//	the newest turns always fit -- they are what the reply answers
//	the opening always fits -- it is what makes the rest legible
//	the middle is dropped newest-first until the remainder fits the budget
//
// Dropping from the middle keeps continuity at both ends, which is what readers
// notice. A chat that has lost its opening is worse than one that has lost three
// exchanges in the middle.

// charsPerToken is a deliberately conservative ratio. English averages closer to
// four characters per token, but roleplay text is full of names, asterisks and
// punctuation that tokenise badly, and undershooting the budget only costs a
// little context -- overshooting overflows the window.
const charsPerToken = 3

// defaultContextBudget is what a model is assumed to have when the backend does
// not say otherwise. It fits the local 8k models with room for the prompt.
const defaultContextBudget = 8192

// historyBudget is the share of the window the transcript may use. The card and
// the trailing reminder need the rest, and they are the parts that must not be
// squeezed.
//
// Reduced from 0.6 alongside the card's increase, so card + history still sums to
// 0.8 and the prompt cannot grow past the window. Raw turns are the cheapest
// thing to lose here: the memory engine summarises earlier turns into L2 cards
// and injects those, so what falls out of the tail is what the summary covers.
const historyBudgetFraction = 0.48

// historyBudgetTokens is the transcript's allowance. It is a function rather than
// inline arithmetic so the budget has exactly one definition: the constant
// multiplication does not survive being written out at a call site as a constant
// expression.
func historyBudgetTokens(contextTokens int) int {
	if contextTokens <= 0 {
		contextTokens = defaultContextBudget
	}
	limit := int(float64(contextTokens) * historyBudgetFraction)
	if limit < 256 {
		limit = 256
	}
	return limit
}

// estimateTokens approximates a token count without a tokenizer. Only the
// relative size of the parts matters for budgeting.
func estimateTokens(text string) int {
	if text == "" {
		return 0
	}
	return utf8.RuneCountInString(text)/charsPerToken + 1
}

// budgetHistory trims a rendered transcript to fit an approximate token budget.
//
// A single oversized turn is kept even if it breaks the budget: truncating the
// message being replied to would be worse than a tight window, and backends
// already handle an over-long prompt by erroring rather than by silently
// truncating mid-sentence.
func budgetHistory(msgs []adapters.ChatMessage, contextTokens int) []adapters.ChatMessage {
	if contextTokens <= 0 {
		contextTokens = defaultContextBudget
	}
	return budgetHistoryTo(msgs, historyBudgetTokens(contextTokens))
}

// l1MessageCap is how many raw messages the episodic layer holds.
//
// The plan's L1 buffer is "the last 15-20 raw messages", which is a cap on
// *messages*, not on tokens. Token budgeting alone does not implement that: a
// conversation of thirty two-word messages spends nowhere near the window and
// still sends every one of them, so the episodic layer silently became the whole
// transcript on short turns and the older part of it never reached the summary
// job that is supposed to have taken over for it.
//
// The window budget still applies on top -- this is a ceiling on how much history
// is treated as recent, not a licence to exceed the token budget.
const l1MessageCap = 18

// budgetHistoryTo trims the transcript to an explicit token allowance.
//
// The allowance is a parameter rather than being derived from the window here,
// because the transcript is not the only thing in the window. Budgeting it from
// contextTokens on its own meant the static side -- card, lorebook, memory, and
// the trailing reminder -- could grow past its own nominal share while the
// transcript carried on at a fixed fraction, and nothing anywhere reconciled
// the two. The envelope then held only for characters whose static material
// happened to land under budget.
func budgetHistoryTo(msgs []adapters.ChatMessage, limit int) []adapters.ChatMessage {
	if len(msgs) == 0 {
		return msgs
	}

	// A single turn longer than the whole budget is clamped rather than kept
	// whole. The intent of keeping an oversized turn is to avoid truncating the
	// message being answered, but a turn that exceeds the window on its own is
	// not that case -- it just evicts every other turn, including the context the
	// reply depends on, and hands the backend a prompt it must reject.
	oversized := limit / 2

	used, kept := 0, make([]bool, len(msgs))
	clamped := make([]string, len(msgs))
	take := func(i int) {
		body := msgs[i].Content
		if estimateTokens(body) > oversized {
			body = clampToRunes(body, oversized*charsPerToken)
			clamped[i] = body
		}
		used += estimateTokens(body) + 4 // role and framing overhead
		kept[i] = true
	}

	// The opening gets its own reserved share of the budget, filled first.
	//
	// Filling newest-first and then topping up from the front does not work: a
	// long chat exhausts the whole budget before the second pass begins, so the
	// opening is dropped precisely when it is most needed -- and a transcript
	// missing its opening leaves the model inventing a new scene, which is the
	// failure this whole function exists to prevent.
	headLimit := limit / 4
	for i := 0; i < len(msgs) && used < headLimit; i++ {
		take(i)
	}
	// Then the newest, because that is the turn being answered.
	//
	// A turn is only taken if it actually fits. Testing `used < limit` first let
	// the loop overshoot by an entire turn, so a chat whose turns were long spent
	// up to a quarter more than its budget -- which is exactly how a prompt that
	// looks bounded on paper ends up over the window in practice.
	for i := len(msgs) - 1; i >= 0; i-- {
		cost := estimateTokens(msgs[i].Content) + 4
		if estimateTokens(msgs[i].Content) > oversized {
			cost = oversized + 4
		}
		if used > 0 && used+cost > limit {
			continue
		}
		take(i)
	}

	// L1: bound how many raw messages go to the model.
	//
	// Two things want this and they disagreed. The token budget says how much
	// will fit; the plan's episodic buffer says at most 15-20 *messages*, which
	// is what actually keeps the recent window from quietly becoming the entire
	// transcript on short turns -- thirty two-word messages cost almost nothing,
	// so the token budget waved all of them through and the older part never got
	// summarised out of the way.
	//
	// The opening turn is the one exception, and it costs a slot rather than
	// overriding the cap. The reservation above exists because a transcript
	// missing its opening makes the model invent a new scene, which is worse
	// than losing the 18th most recent turn. So: the newest cap-1 messages, plus
	// the opening if it is not already among them -- never more than cap in total.
	{
		opening := -1
		for i, k := range kept {
			if k {
				opening = i
				break
			}
		}
		count := 0
		for i := len(msgs) - 1; i >= 0; i-- {
			if !kept[i] {
				continue
			}
			count++
			if count > l1MessageCap-1 {
				kept[i] = false
			}
		}
		if opening >= 0 && !kept[opening] {
			kept[opening] = true
		}
	}

	out := make([]adapters.ChatMessage, 0, len(msgs))
	for i, m := range msgs {
		if !kept[i] {
			continue
		}
		if body := clamped[i]; body != "" {
			m.Content = body
		}
		out = append(out, m)
	}
	return out
}

// trimTranscript applies the transcript budget for this deployment.
//
// The window is a property of the model rather than of the request, so it is
// resolved once here instead of being threaded through every call site. A future
// per-model window only has to change this function.
func (s *Server) trimTranscript(msgs []adapters.ChatMessage) []adapters.ChatMessage {
	window := s.cfg.ModelContextTokens
	if window <= 0 {
		window = defaultContextBudget
	}
	return budgetHistory(msgs, window)
}

// hasAssistantTurn reports whether the transcript already contains a character
// reply. Used to decide whether the card's opening message still needs seeding.
func hasAssistantTurn(history []domain.Message) bool {
	for _, m := range history {
		if m.Role == domain.RoleAssistant && strings.TrimSpace(m.Content) != "" {
			return true
		}
	}
	return false
}
