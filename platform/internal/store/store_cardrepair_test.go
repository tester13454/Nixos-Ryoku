package store

import (
	"context"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// Card prose is stored whole now, so the repair tool's job is to recover the rows
// the old clip damaged. These pin how it decides what is damaged, because the
// whole safety argument rests on that: it must find exactly the broken rows and
// never touch a healthy one.

// clippedGreeting is what the old clip produced: the first 4000 runes of a longer
// scene, with no marker that anything was lost.
func clippedGreeting(over int) string {
	return strings.Repeat("a", oldCeilingForTest) + strings.Repeat("b", over)
}

const oldCeilingForTest = 4000

// The ceiling is an exact fingerprint, not a threshold: a card that merely has a
// long description was never clipped, and rewriting it would be a downgrade.
func TestTruncatedCardCandidatesFindsOnlyCeilingLengthDamage(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	// Healthy: genuinely long, but not sitting at the ceiling.
	seedCard(t, s, u, "healthy", "")
	seedCard(t, s, u, "clipped", strings.Repeat("c", oldCeilingForTest))
	if _, err := s.pool.Exec(ctx,
		`UPDATE characters SET description = $1 WHERE id = 'healthy'`,
		strings.Repeat("h", oldCeilingForTest+500)); err != nil {
		t.Fatal(err)
	}

	got, err := s.TruncatedCardCandidates(ctx, oldCeilingForTest)
	if err != nil {
		t.Fatalf("TruncatedCardCandidates: %v", err)
	}
	if len(got) != 1 || got[0].ID != "clipped" {
		names := make([]string, 0, len(got))
		for _, c := range got {
			names = append(names, c.ID)
		}
		t.Fatalf("candidates = %v, want only the clipped card", names)
	}
}

// A conversation holding a clipped scene is damage even after the card itself has
// been repaired, which is exactly the state a re-run of the tool finds.
func TestTruncatedCardCandidatesFindsClippedChatsAfterTheCardIsFixed(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	full := clippedGreeting(200)
	// The card is already repaired; the seeded message still holds the cut version.
	seedCard(t, s, u, "char-x", full)
	conv := seedDirectChat(t, s, u, "char-x")
	addTurn(t, s, conv, domain.RoleAssistant, full[:oldCeilingForTest])

	got, err := s.TruncatedCardCandidates(ctx, oldCeilingForTest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "char-x" {
		t.Fatalf("a chat holding a clipped scene should be found, got %d candidates", len(got))
	}
}

func TestRepairSeededGreetingsRewritesOnlyTheCutScene(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	full := clippedGreeting(200)
	seedCard(t, s, u, "char-y", full)
	cut := full[:oldCeilingForTest]

	// One chat still holding the cut scene, one already complete, one the reader
	// has actually replied into.
	clipped := seedDirectChat(t, s, u, "char-y")
	addTurn(t, s, clipped, domain.RoleAssistant, cut)

	complete := seedDirectChat(t, s, u, "char-y")
	addTurn(t, s, complete, domain.RoleAssistant, full)

	spoken := seedDirectChat(t, s, u, "char-y")
	addTurn(t, s, spoken, domain.RoleAssistant, cut)
	addTurn(t, s, spoken, domain.RoleUser, "hello")

	n, err := s.RepairSeededGreetings(ctx, "char-y", full, oldCeilingForTest)
	if err != nil {
		t.Fatalf("RepairSeededGreetings: %v", err)
	}
	if n != 1 {
		t.Fatalf("repaired %d scenes, want 1", n)
	}

	var got string
	if err := s.pool.QueryRow(ctx,
		`SELECT content FROM messages WHERE conversation_id = $1`, clipped).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != full {
		t.Fatalf("the clipped scene was not restored: %d characters", len([]rune(got)))
	}

	// A conversation someone has spoken into is never rewritten, even though its
	// opening matches the cut text exactly.
	var spokenScene string
	if err := s.pool.QueryRow(ctx,
		`SELECT content FROM messages
		  WHERE conversation_id = $1 AND role = 'assistant'`, spoken).Scan(&spokenScene); err != nil {
		t.Fatal(err)
	}
	if spokenScene != cut {
		t.Fatal("a conversation with history must not be rewritten")
	}
}

// A greeting that was never clipped has no prefix to match, so the repair is a
// no-op rather than a rewrite of a healthy scene.
func TestRepairSeededGreetingsIgnoresShortGreetings(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	short := "The lamp still turns."
	seedCard(t, s, u, "char-z", short)
	conv := seedDirectChat(t, s, u, "char-z")
	addTurn(t, s, conv, domain.RoleAssistant, short)

	n, err := s.RepairSeededGreetings(ctx, "char-z", short, oldCeilingForTest)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a short greeting should repair nothing, repaired %d", n)
	}
}

// The refresh only ever lengthens: a shorter upstream copy means the source
// changed or answered partially, and overwriting a good row would lose work there
// is no way to recover.
func TestApplyCardTextRefreshNeverShortens(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	// Both fields start long, so "shorter" is a genuine downgrade rather than a
	// fill-in of an empty column.
	seedCard(t, s, u, "char-keep", strings.Repeat("z", 5000))
	if _, err := s.pool.Exec(context.Background(),
		`UPDATE characters SET description = $1 WHERE id = 'char-keep'`,
		strings.Repeat("d", 5000)); err != nil {
		t.Fatal(err)
	}

	before, err := s.CharacterForUser(ctx, u, "char-keep")
	if err != nil {
		t.Fatal(err)
	}

	// Upstream answers with something much shorter, as a partial response would.
	if err := s.ApplyCardTextRefresh(ctx, "char-keep", RemoteCard{
		Name:        "x",
		FirstMes:    "tiny",
		Description: "tiny",
	}); err != nil {
		t.Fatal(err)
	}

	after, err := s.CharacterForUser(ctx, u, "char-keep")
	if err != nil {
		t.Fatal(err)
	}
	if after.FirstMes != before.FirstMes || after.Description != before.Description {
		t.Fatalf("a shorter upstream copy overwrote stored text: first_mes %d -> %d, description %d -> %d",
			len([]rune(before.FirstMes)), len([]rune(after.FirstMes)),
			len([]rune(before.Description)), len([]rune(after.Description)))
	}

	// And a longer one does land.
	longer := strings.Repeat("q", 9000)
	if err := s.ApplyCardTextRefresh(ctx, "char-keep", RemoteCard{
		Name: "x", FirstMes: longer,
	}); err != nil {
		t.Fatal(err)
	}
	final, err := s.CharacterForUser(ctx, u, "char-keep")
	if err != nil {
		t.Fatal(err)
	}
	if final.FirstMes != longer {
		t.Fatalf("a longer upstream copy did not land: %d characters", len([]rune(final.FirstMes)))
	}
}
