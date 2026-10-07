package api

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"github.com/mst/charplatform/internal/adapters"
)

// lorebookEntry is one entry from a character card's world-info book.
//
// Two shapes exist in the wild: the V2/V3 spec's {"keys": [...], "content": ...}
// with an optional "constant" flag, and the older [{"key": ..., "content": ...}]
// array. Both are accepted because cards in the wild use both.
type lorebookEntry struct {
	Keys     []string `json:"keys"`
	Key      string   `json:"key"`
	Content  string   `json:"content"`
	Enabled  *bool    `json:"enabled"`
	Constant *bool    `json:"constant"`
}

type lorebookV3 struct {
	Entries []struct {
		Keys    []string        `json:"keys"`
		Key     string          `json:"key"`
		Content json.RawMessage `json:"content"`
		Enabled *bool           `json:"enabled"`
		Const   *bool           `json:"constant"`
	} `json:"entries"`
}

// parseLorebook extracts the enabled entries from a card's lorebook text.
//
// Returns nil for anything unparseable: a lorebook is enrichment, and a card
// whose lorebook is malformed must still chat rather than fail its first turn.
func parseLorebook(raw string) []lorebookEntry {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	var out []lorebookEntry

	// V3: {"entries": [...]}
	var v3 lorebookV3
	if err := json.Unmarshal([]byte(raw), &v3); err == nil && len(v3.Entries) > 0 {
		for _, e := range v3.Entries {
			if e.Enabled != nil && !*e.Enabled {
				continue
			}
			out = append(out, lorebookEntry{
				Keys:     append(append([]string{}, e.Keys...), pick(e.Key)),
				Content:  lenientText(e.Content),
				Constant: e.Const,
			})
		}
		return out
	}

	// V2: a bare array of entries.
	var arr []lorebookEntry
	if err := json.Unmarshal([]byte(raw), &arr); err == nil {
		for _, e := range arr {
			if e.Enabled != nil && !*e.Enabled {
				continue
			}
			out = append(out, lorebookEntry{
				Keys:     append(append([]string{}, e.Keys...), pick(e.Key)),
				Content:  strings.TrimSpace(e.Content),
				Constant: e.Constant,
			})
		}
		return out
	}

	// Plain text: treat the whole thing as one always-on entry rather than
	// discarding it -- but only when it actually reads as prose. Binary junk
	// would otherwise become a permanent always-on instruction block.
	if !strings.HasPrefix(raw, "{") && !strings.HasPrefix(raw, "[") && looksLikeProse(raw) {
		return []lorebookEntry{{Content: raw, Constant: boolPtr(true)}}
	}
	return out
}

func pick(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return s
}

func boolPtr(b bool) *bool { return &b }

// lenientText pulls the readable text out of a content field that may be a
// string, or an object with a "text"/"value" member.
func lenientText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil {
		for _, k := range []string{"text", "value", "content"} {
			if v, ok := obj[k].(string); ok {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

// selectLorebook picks the entries worth spending budget on.
//
// An entry marked constant, or one with no keys at all, is background the card
// author always wanted present. A keyed entry earns its place by appearing in
// the recent transcript or in the card itself, which is the usual "world info"
// behaviour: a place named in the fiction should bring its facts with it.
func selectLorebook(entries []lorebookEntry, haystack string, budget int) string {
	if len(entries) == 0 || budget <= 0 {
		return ""
	}
	hay := strings.ToLower(haystack)

	type scored struct {
		entry lorebookEntry
		rank  int
	}
	var hits []scored
	for _, e := range entries {
		content := strings.TrimSpace(e.Content)
		if content == "" {
			continue
		}
		// An entry that declared no keys is background the author always wanted.
		// An entry whose keys were all too short to trust is not: dropping its
		// keys must not promote it to always-on, or a one-character key becomes
		// a permanent injection of its own text.
		declared := declaredKeys(e.Keys)
		keys := cleanKeys(e.Keys)
		if declared && len(keys) == 0 {
			continue
		}
		if len(keys) == 0 || (e.Constant != nil && *e.Constant) {
			hits = append(hits, scored{e, 0})
			continue
		}
		for _, k := range keys {
			if k != "" && strings.Contains(hay, k) {
				hits = append(hits, scored{e, len(k)})
				break
			}
		}
	}
	if len(hits) == 0 {
		return ""
	}

	// Longer keys are the more specific trigger, so they win ties and come first.
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank > hits[j].rank })

	var b strings.Builder
	used := 0
	for _, h := range hits {
		body := clampToRunes(h.entry.Content, budget-used)
		if strings.TrimSpace(body) == "" {
			break
		}
		if used > 0 {
			b.WriteString("\n\n")
		}
		fmtKeyedEntry(&b, h.entry, body)
		used += utf8Len(body)
		if used >= budget {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func fmtKeyedEntry(b *strings.Builder, e lorebookEntry, body string) {
	if keys := cleanKeys(e.Keys); len(keys) > 0 && !(e.Constant != nil && *e.Constant) {
		b.WriteString("[" + strings.Join(keys, ", ") + "] ")
	}
	b.WriteString(body)
}

// declaredKeys reports whether the entry specified any keys at all, before
// short ones are discarded.
func declaredKeys(in []string) bool {
	for _, k := range in {
		if strings.TrimSpace(k) != "" {
			return true
		}
	}
	return false
}

// looksLikeProse is a cheap sanity gate for the plain-text fallback: mostly
// printable, and containing actual letters.
func looksLikeProse(s string) bool {
	letters, printable, total := 0, 0, 0
	for _, r := range s {
		total++
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			printable++
		case r >= 0x20 && r != 0x7f:
			printable++
		}
		if unicode.IsLetter(r) {
			letters++
		}
	}
	if total == 0 || letters < 8 {
		return false
	}
	return printable*10 >= total*9
}

func cleanKeys(in []string) []string {
	out := make([]string, 0, len(in))
	for _, k := range in {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		// A key of one or two letters matches almost any text and would drag in
		// the whole book.
		if len([]rune(k)) < 3 {
			continue
		}
		out = append(out, k)
	}
	return out
}

func utf8Len(s string) int { return len([]rune(s)) }

// lorebookBudgetFraction is the share of the card budget the world book may use.
// It comes out of the same envelope as the rest of the card, so a lorebook-heavy
// card cannot push the prompt past the window.
const lorebookBudgetFraction = 0.25

// lorebookSection renders the part of the card's lorebook that this turn needs.
func lorebookSection(in promptInput, user, name string) string {
	entries := parseLorebook(in.Char.Lorebook)
	if len(entries) == 0 {
		return ""
	}
	// Match against the card and the recent turns, not the whole transcript: an
	// old mention should not drag a place into a scene that has left it.
	hay := in.Char.Description + "\n" + in.Char.Scenario + "\n" + recentText(in.History, 12)
	budget := int(float64(cardBudgetTokens(in.ContextTokens)*charsPerToken) * lorebookBudgetFraction)
	body := selectLorebook(entries, hay, budget)
	if strings.TrimSpace(body) == "" {
		return ""
	}
	return labelled("World", body)
}

// recentText renders the last n turns as one lowercase blob for keyword scanning.
func recentText(msgs []adapters.ChatMessage, n int) string {
	if len(msgs) > n {
		msgs = msgs[len(msgs)-n:]
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}
