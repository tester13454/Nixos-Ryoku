package store

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// A card carries more than prose. The example dialogue is the single strongest
// signal a card has for how its voice is meant to sound, and alternate greetings
// are what let a reset start differently. Both were mapped correctly and then
// dropped by the INSERT, so every cloned character lost them silently.

// cardPromptFields is the full prompt material a clone must carry over.
type cardPromptFields struct {
	MesExample              string
	AlternateGreetings      []string
	SystemPrompt            string
	PostHistoryInstructions string
}

// The prompt-bearing fields are compared against the *sanitised* expectation:
// import now fences a card's own system prompt so it cannot impersonate the
// system role. What is being tested here is that the fields survive the
// round trip, not that they survive verbatim -- sanitisation has its own tests.
func assertPromptFields(t *testing.T, got *domain.Character, want cardPromptFields) {
	t.Helper()
	if got.MesExample != SanitizeCardText(want.MesExample, false) {
		t.Fatalf("mes_example = %q, want %q", got.MesExample, want.MesExample)
	}
	if got.SystemPrompt != SanitizeCardText(want.SystemPrompt, true) {
		t.Fatalf("system_prompt = %q, want %q (sanitised)", got.SystemPrompt, want.SystemPrompt)
	}
	if got.PostHistoryInstructions != SanitizeCardText(want.PostHistoryInstructions, true) {
		t.Fatalf("post_history_instructions = %q, want %q (sanitised)",
			got.PostHistoryInstructions, want.PostHistoryInstructions)
	}
	if len(got.AlternateGreetings) != len(want.AlternateGreetings) {
		t.Fatalf("alternate_greetings = %v, want %v", got.AlternateGreetings, want.AlternateGreetings)
	}
	for i := range want.AlternateGreetings {
		if got.AlternateGreetings[i] != SanitizeCardText(want.AlternateGreetings[i], false) {
			t.Fatalf("alternate_greetings[%d] = %q, want %q", i,
				got.AlternateGreetings[i], want.AlternateGreetings[i])
		}
	}
}

func TestImportRemoteCardPersistsThePromptFields(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	want := cardPromptFields{
		MesExample:              "<START>\n{{user}}: Are you awake?\n{{char}}: Barely.",
		AlternateGreetings:      []string{"You came up the stairs too quietly."},
		SystemPrompt:            "Speak as Wren, terse and watchful.",
		PostHistoryInstructions: "Never narrate Wren's feelings for her.",
	}
	char, err := s.ImportRemoteCard(ctx, u, RemoteCard{
		Name:                    "Wren",
		FirstMes:                "The lamp still turns.",
		MesExample:              want.MesExample,
		AlternateGreetings:      want.AlternateGreetings,
		SystemPrompt:            want.SystemPrompt,
		PostHistoryInstructions: want.PostHistoryInstructions,
	})
	if err != nil {
		t.Fatalf("ImportRemoteCard: %v", err)
	}

	// Read it back from the database rather than trusting the returned struct:
	// the bug was in the INSERT, and the struct already held the right values.
	back, err := s.CharacterForUser(ctx, u, char.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertPromptFields(t, back, want)
}

func TestClonePublicCharacterPersistsThePromptFields(t *testing.T) {
	s := testStore(t)
	author := seedUser(t, s)
	reader := seedUser(t, s)
	ctx := context.Background()

	want := cardPromptFields{
		MesExample:              "An example only the author wrote.",
		AlternateGreetings:      []string{"Second way in.", "Third way in."},
		SystemPrompt:            "Stay in Wren's voice.",
		PostHistoryInstructions: "Do not speak for the reader.",
	}
	published, err := s.ImportRemoteCard(ctx, author, RemoteCard{
		Name:                    "Wren",
		FirstMes:                "The lamp still turns.",
		MesExample:              want.MesExample,
		AlternateGreetings:      want.AlternateGreetings,
		SystemPrompt:            want.SystemPrompt,
		PostHistoryInstructions: want.PostHistoryInstructions,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishCharacter(ctx, author, published.ID, "public", nil); err != nil {
		t.Fatalf("PublishCharacter: %v", err)
	}

	clone, err := s.ClonePublicCharacter(ctx, reader, published.ID)
	if err != nil {
		t.Fatalf("ClonePublicCharacter: %v", err)
	}

	back, err := s.CharacterForUser(ctx, reader, clone.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertPromptFields(t, back, want)
}

// The clone's alternate greetings are what make a reset able to start somewhere
// else. If they are lost in the clone, every reset of that character opens the
// same way forever.
func TestClonedAlternateGreetingsDriveReset(t *testing.T) {
	s := testStore(t)
	author := seedUser(t, s)
	reader := seedUser(t, s)
	ctx := context.Background()

	published, err := s.ImportRemoteCard(ctx, author, RemoteCard{
		Name:               "Wren",
		FirstMes:           "Default opener.",
		AlternateGreetings: []string{"Second opener.", "Third opener."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishCharacter(ctx, author, published.ID, "public", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClonePublicCharacter(ctx, reader, published.ID); err != nil {
		t.Fatal(err)
	}

	convs, err := s.Conversations(ctx, reader, 10)
	if err != nil || len(convs) != 1 {
		t.Fatalf("expected one cloned chat, got %d (%v)", len(convs), err)
	}
	child, err := s.SoftReset(ctx, reader, convs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	got := greetingOf(t, s, child.ID)
	if len(got) != 1 {
		t.Fatalf("expected one greeting, got %v", got)
	}
	if got[0] == "Default opener." {
		t.Fatalf("reset should use an alternate the clone kept, got the default")
	}
}
