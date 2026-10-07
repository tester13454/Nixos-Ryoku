package api

import (
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/domain"
)

func strp(s string) *string { return &s }

// The reader's chosen name wins, and it is what reaches the model.
func TestChosenUsernameIsWhatTheModelCallsThem(t *testing.T) {
	u := &domain.User{ID: "u", Email: "mst@example.com", Username: strp("mst"), DisplayName: "MST"}
	if got := promptUserName(u); got != "mst" {
		t.Fatalf("got %q, want %q", got, "mst")
	}
}

// The exact example from the request: the card says {{user}} was at the beach and
// the model must be told "mst was at the beach".
func TestUserMacroResolvesInsideCardText(t *testing.T) {
	got := expandMacros("{{user}} was at the beach, and {{char}} watched.", "mst", "Aria")
	if strings.Contains(got, "{{user}}") || strings.Contains(got, "{{char}}") {
		t.Fatalf("a macro survived expansion: %q", got)
	}
	if got != "mst was at the beach, and Aria watched." {
		t.Fatalf("got %q", got)
	}
}

// The memory block is where a literal macro does the most damage: it is the
// section that tells the model what the character remembers about this person.
func TestUserMacroResolvesInsideMemory(t *testing.T) {
	in := promptInput{
		Char:     &domain.Character{Name: "Aria"},
		UserName: "mst",
		Memory:   "{{user}} is a lamplighter. {{user}} was at the beach. {{char}} remembers.",
	}
	got := memorySection(in, 8192)
	if strings.Contains(got, "{{user}}") || strings.Contains(got, "{{char}}") {
		t.Fatalf("a macro reached the memory block unexpanded: %q", got)
	}
	if !strings.Contains(got, "mst is a lamplighter") || !strings.Contains(got, "mst was at the beach") {
		t.Fatalf("memory text wrong: %q", got)
	}
}

// The whole prompt, assembled the way a turn actually is.
func TestUserMacroResolvesThroughoutTheAssembledPrompt(t *testing.T) {
	in := promptInput{
		Char: &domain.Character{
			Name:                    "Aria",
			Description:             "{{user}} trusts {{char}} completely.",
			Personality:             "warm",
			Scenario:                "the coast",
			MesExample:              "user: hi\nAria: hello {{user}}",
			FirstMes:                "{{user}} arrives at the gate.",
			SystemPrompt:            "Speak to {{user}} directly.",
			PostHistoryInstructions: "Keep {{char}} in voice for {{user}}.",
		},
		UserName:      "mst",
		ContextTokens: 8192,
		Memory:        "{{user}} lives by the sea.",
	}
	for _, m := range buildPrompt(in, "rp-8b") {
		if strings.Contains(m.Content, "{{user}}") || strings.Contains(m.Content, "{{char}}") {
			t.Fatalf("unexpanded macro in the %s block: %q", m.Role, m.Content)
		}
	}
}

// A display name that is an email address must never be spoken to the model. It
// used to be the registration default, so this was the normal case, not an edge.
func TestEmailIsNeverUsedAsTheName(t *testing.T) {
	u := &domain.User{ID: "u", Email: "reader@example.com", DisplayName: "reader@example.com"}
	if got := promptUserName(u); strings.Contains(got, "@") {
		t.Fatalf("the model would be told an email address: %q", got)
	}
}

// A real display name is still honoured, because it is not an address.
func TestRealDisplayNameIsHonoured(t *testing.T) {
	u := &domain.User{ID: "u", Email: "r@example.com", DisplayName: "Rowan"}
	if got := promptUserName(u); got != "Rowan" {
		t.Fatalf("got %q, want Rowan", got)
	}
}

// Nobody gets a blank name: an empty stored value, an email-only account with no
// local part, and a completely empty account all fall back rather than producing
// "" or a stray "@".
func TestThereIsAlwaysAName(t *testing.T) {
	cases := []*domain.User{
		{ID: "a", Email: "reader@example.com", Username: strp("   "), DisplayName: ""},
		{ID: "b", Email: "@example.com"},
		{ID: "c"},
	}
	for _, u := range cases {
		got := promptUserName(u)
		if strings.TrimSpace(got) == "" {
			t.Errorf("account %s resolved to an empty name", u.ID)
		}
		if strings.Contains(got, "@") {
			t.Errorf("account %s resolved to %q, which contains an @", u.ID, got)
		}
	}
}

// A stored name with a control character could inject a line into the prompt, so
// the store refuses it. The shape check here is the belt to that braces.
func TestLooksLikeEmailRejectsTheObvious(t *testing.T) {
	for _, s := range []string{"a@b.com", "reader@localhost", "x@y"} {
		if !looksLikeEmail(s) {
			t.Errorf("%q should look like an address", s)
		}
	}
	for _, s := range []string{"mst", "Rowan", "a b", "@nodomain", "trailing@"} {
		if looksLikeEmail(s) {
			t.Errorf("%q should not look like an address", s)
		}
	}
}

// Unchanged behaviour: an assistant message with no reader turn still packs.
func TestUnrelatedPackingStillWorks(t *testing.T) {
	in := promptInput{
		Char:     &domain.Character{Name: "Aria"},
		UserName: "mst",
		History:  []adapters.ChatMessage{{Role: "user", Content: "hello"}},
	}
	if len(buildPrompt(in, "rp-8b")) == 0 {
		t.Fatal("empty prompt")
	}
}
