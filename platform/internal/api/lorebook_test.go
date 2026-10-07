package api

import (
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/domain"
)

const v3Lorebook = `{"entries":[
 {"keys":["marlene"],"content":"Marlene is the guildmaster of the eastern quarter.","constant":false},
 {"keys":["the capital"],"content":"The capital sits on a salt flat.","constant":false},
 {"keys":[],"content":"The story is set in a lowland kingdom at dusk.","constant":true},
 {"keys":["unused"],"content":"This should not appear.","enabled":false}
]}`

func lorebookInput(lb string) promptInput {
	return promptInput{
		Char:          &domain.Character{Name: "Aria", Lorebook: lb},
		ContextTokens: 8192,
	}
}

// The lorebook used to be stored and never sent, so a card that shipped with a
// world book silently lost it.
func TestLorebookReachesThePrompt(t *testing.T) {
	in := lorebookInput(v3Lorebook)
	in.History = []adapters.ChatMessage{{Role: "user", Content: "Take me to Marlene, please."}}
	got := lorebookSection(in, "user", "Aria")

	if !strings.Contains(got, "guildmaster of the eastern quarter") {
		t.Errorf("a keyed entry named in the transcript was not selected:\n%s", got)
	}
	if !strings.Contains(got, "lowland kingdom") {
		t.Errorf("a constant entry should always be present:\n%s", got)
	}
	if strings.Contains(got, "This should not appear") {
		t.Error("a disabled entry was selected")
	}
}

// A key that has not come up must not spend budget: that is what world-info
// scanning is for.
func TestLorebookSkipsUnmentionedKeys(t *testing.T) {
	in := lorebookInput(v3Lorebook)
	in.History = []adapters.ChatMessage{{Role: "user", Content: "What is the weather?"}}
	got := lorebookSection(in, "user", "Aria")

	if strings.Contains(got, "salt flat") {
		t.Errorf("an unmentioned entry was pulled in:\n%s", got)
	}
}

// Very short keys match almost any text and would drag in the whole book.
func TestLorebookIgnoresTinyKeys(t *testing.T) {
	entries := selectLorebook(parseLorebook(`[{"key":"a","content":"noise"}]`), "a b c d e f", 500)
	if strings.Contains(entries, "noise") {
		t.Error("a one-character key matched and pulled in its entry")
	}
}

// A malformed lorebook must not take the first turn down with it: it is
// enrichment, not a requirement.
func TestLorebookMalformedIsNotFatal(t *testing.T) {
	for _, bad := range []string{"{not json", "[{,]", "\x00\x01"} {
		if got := lorebookSection(lorebookInput(bad), "user", "Aria"); got != "" {
			t.Errorf("malformed lorebook %q produced output: %q", bad, got)
		}
	}
	if entries := parseLorebook("just some prose about the world"); len(entries) != 1 {
		t.Errorf("plain-text lorebook should become one always-on entry, got %d", len(entries))
	}
}

func TestLorebookEmptyIsCheap(t *testing.T) {
	if got := lorebookSection(lorebookInput(""), "user", "Aria"); got != "" {
		t.Errorf("empty lorebook produced output: %q", got)
	}
}
