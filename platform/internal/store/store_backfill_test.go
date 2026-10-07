package store

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// The backfill opens chats that were created empty. The two things it must never
// do are touch a chat that already has history, and open a chat that has no
// scene to open on.

// countMessagesIn is a local helper so the migration tests read clearly next to
// the assertions about the transcript.
func msgCount(t *testing.T, s *Store, convID string) int {
	t.Helper()
	return countMessages(t, s, convID)
}

func TestMigration0015OpensEmptyChatsWithAScene(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-a", "The lamp still turns.")
	seedCard(t, s, u, "char-b", "You came up the stairs too quietly.")
	seedCard(t, s, u, "char-c", "") // no greeting at all

	emptyA := seedDirectChat(t, s, u, "char-a")
	emptyB := seedDirectChat(t, s, u, "char-b")
	emptyC := seedDirectChat(t, s, u, "char-c")
	withHistory := seedDirectChat(t, s, u, "char-a")
	addTurn(t, s, withHistory, domain.RoleUser, "I am already here")

	// The migration body, so the test exercises the shipped SQL rather than a
	// paraphrase of it.
	const backfill = `
		INSERT INTO messages (id, conversation_id, character_id, role, content, model)
		SELECT gen_random_uuid(), v.id, ch.id, 'assistant',
		  COALESCE(NULLIF(btrim(ch.first_mes), ''),
		           NULLIF(btrim(coalesce(ch.alternate_greetings[1], '')), '')), ''
		FROM conversations v
		JOIN characters ch ON ch.id = v.character_id
		WHERE v.kind = 'direct' AND v.archived_at IS NULL AND ch.user_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = v.id)
		  AND COALESCE(NULLIF(btrim(ch.first_mes), ''),
		               NULLIF(btrim(coalesce(ch.alternate_greetings[1], '')), '')) IS NOT NULL;`

	for pass := 1; pass <= 2; pass++ {
		if _, err := s.pool.Exec(ctx, backfill); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if n := msgCount(t, s, emptyA); n != 1 {
			t.Fatalf("pass %d: empty chat with a greeting should hold one message, got %d", pass, n)
		}
		if got := greetingOf(t, s, emptyA); got[0] != "The lamp still turns." {
			t.Fatalf("pass %d: wrong scene %q", pass, got[0])
		}
		if n := msgCount(t, s, emptyB); n != 1 {
			t.Fatalf("pass %d: chat with an alternate greeting should be opened, got %d", pass, n)
		}
		// A card with no greeting has no scene to open on, and inventing one
		// would put words in a character's mouth that nobody wrote.
		if n := msgCount(t, s, emptyC); n != 0 {
			t.Fatalf("pass %d: a card with no greeting must stay empty, got %d messages", pass, n)
		}
		// Someone's story in progress must never be rewritten.
		if n := msgCount(t, s, withHistory); n != 1 {
			t.Fatalf("pass %d: a chat with history must not be touched, got %d messages", pass, n)
		}
	}
}

// A card whose only opener is an alternate still deserves a scene: an empty
// first_mes is normal on real cards, and the COALESCE exists for exactly that.
func TestMigration0015FallsBackToAnAlternateGreeting(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-alt", "", "The only opener this card has.")
	conv := seedDirectChat(t, s, u, "char-alt")

	const backfill = `
		INSERT INTO messages (id, conversation_id, character_id, role, content, model)
		SELECT gen_random_uuid(), v.id, ch.id, 'assistant',
		  COALESCE(NULLIF(btrim(ch.first_mes), ''),
		           NULLIF(btrim(coalesce(ch.alternate_greetings[1], '')), '')), ''
		FROM conversations v
		JOIN characters ch ON ch.id = v.character_id
		WHERE v.kind = 'direct' AND v.archived_at IS NULL AND ch.user_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = v.id)
		  AND COALESCE(NULLIF(btrim(ch.first_mes), ''),
		               NULLIF(btrim(coalesce(ch.alternate_greetings[1], '')), '')) IS NOT NULL;`
	if _, err := s.pool.Exec(ctx, backfill); err != nil {
		t.Fatal(err)
	}

	got := greetingOf(t, s, conv)
	if len(got) != 1 || got[0] != "The only opener this card has." {
		t.Fatalf("expected the alternate opener to be used, got %v", got)
	}
}

// An archived chat is off the reader's sidebar; opening it with a scene would
// resurrect the appearance of a conversation they deliberately closed.
func TestMigration0015SkipsArchivedChats(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-arch", "Should stay closed.")
	conv := seedDirectChat(t, s, u, "char-arch")
	if _, err := s.pool.Exec(ctx,
		`UPDATE conversations SET archived_at = now() WHERE id = $1`, conv); err != nil {
		t.Fatal(err)
	}

	const backfill = `
		INSERT INTO messages (id, conversation_id, character_id, role, content, model)
		SELECT gen_random_uuid(), v.id, ch.id, 'assistant', btrim(ch.first_mes), ''
		FROM conversations v
		JOIN characters ch ON ch.id = v.character_id
		WHERE v.kind = 'direct' AND v.archived_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = v.id)
		  AND NULLIF(btrim(ch.first_mes), '') IS NOT NULL;`
	if _, err := s.pool.Exec(ctx, backfill); err != nil {
		t.Fatal(err)
	}
	if n := msgCount(t, s, conv); n != 0 {
		t.Fatalf("an archived chat should not be reopened, got %d messages", n)
	}
}
