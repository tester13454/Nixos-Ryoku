package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// A conversation must not be creatable against another account's character.
//
// This was a live cross-tenant read: naming someone else's character UUID in a
// create request seeded the new conversation from that card's `first_mes` and
// `alternate_greetings`, which came back in the response. One UUID at a time, but
// deterministic and repeatable, and those UUIDs turn up in exports, logs and any
// client that ever held one.
//
// The greeting is asserted *absent*, not just that the create failed: a create
// that succeeds and quietly opens empty is still the leak.
func TestConversationRefusesAnotherAccountsCharacter(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	victim := seedUser(t, s)
	attacker := seedUser(t, s)

	charID := newID()
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO characters (id, name, user_id, first_mes, alternate_greetings)
		 VALUES ($1,'Victim',$2,'GREETING-SECRET-AAA111','{ALT-LEAK-ONE-XYZ}')`,
		charID, victim); err != nil {
		t.Fatal(err)
	}

	// Attacker tries to open a chat on the victim's card.
	conv := &domain.Conversation{ID: newUUID(), UserID: attacker, Title: "sneaky", CharacterID: &charID}
	err := s.CreateConversation(ctx, conv)
	if !errors.Is(err, ErrCharacterNotUsable) {
		t.Fatalf("create against a foreign character: err = %v, want ErrCharacterNotUsable", err)
	}

	// Nothing may exist, and above all no message carrying the greeting.
	// A read failure is itself the correct outcome -- there is nothing to read.
	msgs, err := s.ChannelMessages(ctx, attacker, conv.ID, ChannelMessageQuery{Limit: 50, Sort: "Oldest"})
	if err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatalf("read back: %v", err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, "GREETING-SECRET") || strings.Contains(m.Content, "ALT-LEAK") {
			t.Fatalf("the victim's greeting leaked into the attacker's chat: %q", m.Content)
		}
	}
	if len(msgs) != 0 {
		t.Fatalf("the conversation holds %d messages; expected none", len(msgs))
	}
}

// The group path takes a list and must refuse a single foreign member, not just
// a fully foreign list.
func TestGroupConversationRefusesOneForeignCharacter(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	victim := seedUser(t, s)
	attacker := seedUser(t, s)

	mine := newID()
	seedCharacter(t, s, mine)
	theirs := newID()
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO characters (id, name, user_id, first_mes) VALUES ($1,'Theirs',$2,'SECRET-GREETING-777')`,
		theirs, victim); err != nil {
		t.Fatal(err)
	}

	conv := &domain.Conversation{
		ID: newUUID(), UserID: attacker, Title: "group",
		Kind: domain.ConversationGroup, CharacterIDs: []string{mine, theirs},
	}
	if err := s.CreateConversation(ctx, conv); !errors.Is(err, ErrCharacterNotUsable) {
		t.Fatalf("group with one foreign member: err = %v, want ErrCharacterNotUsable", err)
	}
}

// A card with no owning account is the shared catalogue and must stay chat-able.
// Tightening ownership without noticing this would make every seeded character
// unusable.
func TestConversationAllowsOwnAndUnownedCharacters(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	unowned := newID()
	seedCharacter(t, s, unowned)

	own := newID()
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO characters (id, name, user_id, first_mes) VALUES ($1,'Mine',$2,'hello there')`,
		own, u); err != nil {
		t.Fatal(err)
	}

	for label, id := range map[string]string{"unowned": unowned, "own": own} {
		t.Run(label, func(t *testing.T) {
			conv := &domain.Conversation{
				ID: newUUID(), UserID: u, Title: label, CharacterID: &id,
			}
			if err := s.CreateConversation(ctx, conv); err != nil {
				t.Fatalf("%s character: %v", label, err)
			}
		})
	}

	// And the greeting still seeds for the reader's own card, so the ownership
	// check did not quietly disable the opening scene.
	msgs, err := s.ChannelMessages(ctx, u, mustConversationID(t, s, u, own), ChannelMessageQuery{Limit: 10, Sort: "Oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 || !strings.Contains(msgs[0].Content, "hello there") {
		t.Fatalf("the opening scene did not seed: %+v", msgs)
	}
}

func mustConversationID(t *testing.T, s *Store, userID, characterID string) string {
	t.Helper()
	var id string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT id::text FROM conversations WHERE user_id = $1 AND character_id = $2 LIMIT 1`,
		userID, characterID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
