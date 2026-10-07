package store

import (
	"context"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// A character chat with nothing in it looks broken: the reader sees an intro
// card and an empty box and has to guess whether anything is wrong. These pin
// the guarantee that every direct conversation is opened on the card's own
// greeting, whichever code path created it.

func greetingOf(t *testing.T, s *Store, convID string) []string {
	t.Helper()
	var out []string
	rows, err := s.pool.Query(context.Background(),
		`SELECT content FROM messages WHERE conversation_id = $1 ORDER BY created_at, id`, convID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func TestCreateConversationOpensOnTheGreeting(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-a", "The lamp still turns.")

	conv := &domain.Conversation{ID: newID(), UserID: u, CharacterID: strPtr("char-a"),
		Title: "A"}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	got := greetingOf(t, s, conv.ID)
	if len(got) != 1 || got[0] != "The lamp still turns." {
		t.Fatalf("expected one greeting, got %v", got)
	}
}

// An empty Kind is the legacy shape for a one-on-one room, and normalizes to
// direct, so it must be seeded too.
func TestCreateConversationSeedsWhenKindIsUnset(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-b", "Hello from the stairwell.")

	conv := &domain.Conversation{ID: newID(), UserID: u, CharacterID: strPtr("char-b"), Title: "B"}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if got := greetingOf(t, s, conv.ID); len(got) != 1 || got[0] == "" {
		t.Fatalf("expected a greeting, got %v", got)
	}
}

// A group has no single speaker, so there is no line to open on. Seeding one
// would put words in a character's mouth that no one chose.
func TestCreateConversationDoesNotSeedGroups(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-c", "Should not appear here.")

	conv := &domain.Conversation{ID: newID(), UserID: u, Title: "Room",
		Kind: domain.ConversationGroup, CharacterIDs: []string{"char-c"}}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if got := greetingOf(t, s, conv.ID); len(got) != 0 {
		t.Fatalf("a group should not be seeded, got %v", got)
	}
}

// A card with no greeting is not an error. The reader writing first is a
// legitimate way to start, and refusing to create the chat over it would be worse
// than an empty one.
func TestCreateConversationToleratesACardWithNoGreeting(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-d", "")

	conv := &domain.Conversation{ID: newID(), UserID: u, CharacterID: strPtr("char-d"), Title: "D"}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatalf("a card with no greeting should still create a chat: %v", err)
	}
	if got := greetingOf(t, s, conv.ID); len(got) != 0 {
		t.Fatalf("expected nothing seeded, got %v", got)
	}
}

// Alternate greetings exist so a fresh start can differ from the last one, so a
// reset must not always land on first_mes.
func TestSoftResetUsesAnAlternateAndNeverDoublesTheGreeting(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-e", "Default opener.", "Second opener.", "Third opener.")
	src := seedDirectChat(t, s, u, "char-e")
	addTurn(t, s, src, domain.RoleUser, "one")

	child, err := s.SoftReset(ctx, u, src)
	if err != nil {
		t.Fatal(err)
	}

	got := greetingOf(t, s, child.ID)
	// Exactly one: CreateConversation seeds it now, so a second call here would
	// greet the reader twice.
	if len(got) != 1 {
		t.Fatalf("reset should seed exactly one greeting, got %v", got)
	}
	if got[0] != "Second opener." && got[0] != "Third opener." {
		t.Fatalf("reset should use an alternate opener, got %q", got[0])
	}

	// The source is untouched, and the child is a distinct transcript.
	if n := countMessages(t, s, src); n != 1 {
		t.Fatalf("source should still hold one message, got %d", n)
	}
}

// Card prose is stored whole. Clipping it at import time lost the author's words
// permanently -- a scene that stopped mid-sentence with nothing to indicate it
// had -- so the length ceiling that used to live here is gone by design, and the
// per-turn budget lives in the prompt builder instead.
func TestLongGreetingIsStoredWhole(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	long := strings.Repeat("the long winter ", 4000)
	// The store trims surrounding whitespace, so the trailing space of the
	// repeated unit is not part of what should come back.
	want := strings.TrimSpace(long)
	char, err := s.ImportRemoteCard(ctx, u, RemoteCard{Name: "Winter", FirstMes: long})
	if err != nil {
		t.Fatalf("ImportRemoteCard: %v", err)
	}

	if char.FirstMes != want {
		t.Fatalf("a greeting of %d characters was stored as %d",
			len([]rune(want)), len([]rune(char.FirstMes)))
	}
	// No truncation marker either: nothing was cut, so nothing should claim
	// something was.
	if strings.HasSuffix(char.FirstMes, "…") {
		t.Fatal("an untruncated greeting should not carry an ellipsis")
	}

	// And it must survive as the opening scene, at full length.
	convs, err := s.Conversations(ctx, u, 10)
	if err != nil || len(convs) != 1 {
		t.Fatalf("expected one chat, got %d (%v)", len(convs), err)
	}
	got := greetingOf(t, s, convs[0].ID)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("the seeded scene should be the whole greeting, got %d characters", len(got[0]))
	}
}

// The runaway guard still applies: an unbounded upstream document must not be
// stored without bound.
func TestRunawayGuardStillBoundsTheGreeting(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	absurd := strings.Repeat("x", maxCardProseRunes+5000)
	char, err := s.ImportRemoteCard(ctx, u, RemoteCard{Name: "Absurd", FirstMes: absurd})
	if err != nil {
		t.Fatalf("ImportRemoteCard: %v", err)
	}
	if len([]rune(char.FirstMes)) > maxCardProseRunes {
		t.Fatalf("runaway guard did not apply: stored %d runes", len([]rune(char.FirstMes)))
	}
}

func strPtr(s string) *string { return &s }
