package store

// DB-backed tests for the memory-card ledger.
//
// The slot invariant (memory_cards_slot_active) is the thing that stops the
// store from serving two contradictory "current" facts, and it is enforced by
// a partial unique index whose scope was easy to get subtly wrong. The Python
// worker shares that index but exercises it through a different writer, so
// these tests exist to pin the Go writer's behaviour specifically.
//
// They need a reachable Postgres and skip cleanly without one, so a laptop
// without the stack still runs `go test ./...`.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

const scratchDB = "platform_store_test"

func adminDSN(db string) string {
	return "postgres:///" + db + "?host=/run/postgresql&user=postgres"
}

func appDSN(db string) string {
	return "postgres:///" + db + "?host=/run/postgresql&user=platform"
}

// newID mirrors api.newID: canonical hyphenated lowercase UUIDv4, so the
// in-memory value matches what `::text` returns from a UUID column.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

// TestMain mirrors production boot ordering: a superuser installs pgvector
// (it is not a trusted extension), then the application role migrates. Doing it
// in the other order would fail with insufficient privilege and would not test
// the real privilege split.
func TestMain(m *testing.M) {
	ctx := context.Background()

	// Step 1: from the default database, (re)create the scratch database.
	ctl, err := Open(ctx, adminDSN("postgres"))
	if err != nil {
		// No Postgres reachable; each test skips itself.
		os.Exit(m.Run())
	}
	ctl.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+scratchDB)
	if _, err := ctl.pool.Exec(ctx, "CREATE DATABASE "+scratchDB+" OWNER platform"); err != nil {
		ctl.Close()
		os.Exit(m.Run())
	}
	ctl.Close()

	// Step 2: in the scratch database, install the extension as superuser.
	admin, err := Open(ctx, adminDSN(scratchDB))
	if err != nil {
		os.Exit(m.Run())
	}
	if _, err := admin.pool.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector"); err != nil {
		admin.Close()
		os.Exit(m.Run())
	}
	admin.Close()

	code := m.Run()

	if cleanup, err := Open(ctx, adminDSN("postgres")); err == nil {
		cleanup.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+scratchDB)
		cleanup.Close()
	}
	os.Exit(code)
}

// testStore returns a migrated store, or skips.
func testStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, appDSN(scratchDB))
	if err != nil {
		t.Skipf("no test database: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		s.Close()
		t.Skipf("migrations unavailable (pgvector missing?): %v", err)
	}
	t.Cleanup(s.Close)
	truncate(t, s)
	return s
}

func truncate(t *testing.T, s *Store) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(),
		`TRUNCATE memory_embeddings, memory_cards, memory_state, messages,
		          group_conversation_characters,
		          message_reply_links, message_reactions, channel_reads,
		          compat_settings, compat_ids, conversations, characters,
		          ad_impressions, checkpoint_attempts,
		          ad_checkpoints, daily_earn_caps, daily_streaks, daily_usage,
		          ad_rewards, coin_ledger, sessions,
		          engagement_events, affinity_scores, recommendation_state
		 RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
}

func seedUser(t *testing.T, s *Store) string {
	t.Helper()
	id := newID()
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO users (id,email,display_name,password_hash) VALUES ($1,$2,'t','x')`,
		id, id+"@t.test")
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return id
}

func triple(userID, subject, predicate, object, slot string) *domain.MemoryCard {
	return &domain.MemoryCard{
		ID: newID(), UserID: userID, Layer: "L3", Kind: "triple",
		Subject: subject, Predicate: predicate, Object: object,
		Content: subject + " " + predicate + " " + object,
		SlotKey: slot, ObjectKey: object, IsActive: true, Confidence: 0.55,
	}
}

func activeTriples(t *testing.T, s *Store, userID string) []domain.MemoryCard {
	t.Helper()
	cards, err := s.MemoryCards(context.Background(), userID, nil, 100)
	if err != nil {
		t.Fatalf("MemoryCards: %v", err)
	}
	return cards
}

// A triple with no slot is silently excluded from the unique index, so it must
// be rejected rather than quietly written.
func TestUpsertRejectsTriplesWithoutSlot(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)

	c := triple(u, "alex", "lives in", "lisbon", "")
	if _, err := s.UpsertMemoryCard(context.Background(), c); !errors.Is(err, ErrMissingSlotKey) {
		t.Fatalf("want ErrMissingSlotKey, got %v", err)
	}
}

func TestUpsertInsertsIntoAnEmptySlot(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)

	out, err := s.UpsertMemoryCard(context.Background(), triple(u, "alex", "lives in", "lisbon", "alex|location"))
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if !out.Inserted || out.Retired || out.Duplicate {
		t.Fatalf("unexpected outcome %+v", out)
	}
	if n := len(activeTriples(t, s, u)); n != 1 {
		t.Fatalf("want 1 active card, got %d", n)
	}
}

// Re-stating a held value is not new information and must not grow the ledger.
// ObjectKey arrives pre-normalised (relations.py owns normalisation), so both
// writes carry the same key despite differing surface forms.
func TestUpsertRestatementIsNotANewRow(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	first := triple(u, "alex", "lives in", "lisbon", "alex|location")
	if _, err := s.UpsertMemoryCard(ctx, first); err != nil {
		t.Fatal(err)
	}
	again := triple(u, "alex", "lives in", "Lisbon", "alex|location")
	again.ObjectKey = "lisbon"
	out, err := s.UpsertMemoryCard(ctx, again)
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if !out.Duplicate || out.Inserted || out.Retired {
		t.Fatalf("want duplicate no-op, got %+v", out)
	}
	if n := len(activeTriples(t, s, u)); n != 1 {
		t.Fatalf("restatement created %d active cards, want 1", n)
	}
}

// The motivating case: different predicate, same slot, different value.
func TestUpsertContradictionRetiresThePriorValue(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	first := triple(u, "alex", "lives in", "lisbon", "alex|location")
	if _, err := s.UpsertMemoryCard(ctx, first); err != nil {
		t.Fatal(err)
	}
	out, err := s.UpsertMemoryCard(ctx, triple(u, "alex", "moved to", "berlin", "alex|location"))
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if !out.Retired || out.SupersededID == nil {
		t.Fatalf("want retirement of %s, got %+v", first.ID, out)
	}
	if *out.SupersededID != first.ID {
		t.Fatalf("superseded the wrong row: got %s want %s", *out.SupersededID, first.ID)
	}

	cards := activeTriples(t, s, u)
	if len(cards) != 1 || cards[0].Object != "berlin" {
		t.Fatalf("want only berlin active, got %+v", cards)
	}

	// The retired row must remain, fully auditable.
	var active bool
	var hasValidTo, hasSupersededBy bool
	err = s.pool.QueryRow(ctx,
		`SELECT is_active, valid_to IS NOT NULL, superseded_by IS NOT NULL
		   FROM memory_cards WHERE id = $1`, first.ID).
		Scan(&active, &hasValidTo, &hasSupersededBy)
	if err != nil {
		t.Fatalf("read retired row: %v", err)
	}
	if active || !hasValidTo || !hasSupersededBy {
		t.Fatalf("retired row lost history: active=%v valid_to=%v superseded_by=%v",
			active, hasValidTo, hasSupersededBy)
	}
}

// Several values can be true at once, so nothing may be retired.
func TestUpsertMultiValuedNeverRetires(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	d := triple(u, "alex", "studies", "dolphins", "alex|multi:studies")
	d.MultiValued = true
	if _, err := s.UpsertMemoryCard(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := triple(u, "alex", "studies whales", "whales", "alex|multi:studies")
	w.MultiValued = true
	out, err := s.UpsertMemoryCard(ctx, w)
	if err != nil {
		t.Fatalf("multi-valued upsert: %v", err)
	}
	if out.Retired {
		t.Fatalf("multi-valued facts must not retire each other: %+v", out)
	}
	if n := len(activeTriples(t, s, u)); n != 2 {
		t.Fatalf("want 2 active multi-valued cards, got %d", n)
	}
}

// A past-tense mention is true but is not the current state, so it must not
// displace the present-tense value.
func TestUpsertHistoricalDoesNotDisplacePresentTense(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	if _, err := s.UpsertMemoryCard(ctx, triple(u, "alex", "lives in", "berlin", "alex|location")); err != nil {
		t.Fatal(err)
	}
	old := triple(u, "alex", "lived in", "boston", "alex|location")
	old.IsActive = false
	out, err := s.UpsertMemoryCard(ctx, old)
	if err != nil {
		t.Fatalf("historical upsert: %v", err)
	}
	if out.Retired {
		t.Fatal("historical fact retired the present tense")
	}
	cards := activeTriples(t, s, u)
	if len(cards) != 1 || cards[0].Object != "berlin" {
		t.Fatalf("want berlin still current, got %+v", cards)
	}
	// Still on file for as-of queries.
	var kept int
	s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE object='boston'`).Scan(&kept)
	if kept != 1 {
		t.Fatalf("historical row not retained, count=%d", kept)
	}
}

func seedCharacter(t *testing.T, s *Store, id string) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO characters (id, name) VALUES ($1,$2) ON CONFLICT DO NOTHING`, id, id)
	if err != nil {
		t.Fatalf("seed character: %v", err)
	}
}

// Two characters may each hold their own value without contradicting.
func TestUpsertScopesSlotsPerCharacter(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	a, b := "char-a", "char-b"
	seedCharacter(t, s, a)
	seedCharacter(t, s, b)

	c1 := triple(u, "alex", "lives in", "lisbon", "alex|location")
	c1.CharacterID = &a
	if _, err := s.UpsertMemoryCard(ctx, c1); err != nil {
		t.Fatal(err)
	}
	c2 := triple(u, "alex", "moved to", "berlin", "alex|location")
	c2.CharacterID = &b
	out, err := s.UpsertMemoryCard(ctx, c2)
	if err != nil {
		t.Fatalf("second character upsert: %v", err)
	}
	if out.Retired {
		t.Fatal("a different character must not be treated as a contradiction")
	}
	if n := len(activeTriples(t, s, u)); n != 2 {
		t.Fatalf("want 2 active cards, got %d", n)
	}
}

// Concurrent writers racing the same slot must not both survive: either the
// index rejects one or the row lock serialises them.
func TestUpsertConcurrentWritersLeaveOneActiveValue(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	const writers = 6
	values := []string{"lisbon", "berlin", "oslo", "dublin", "madrid", "vienna"}

	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.UpsertMemoryCard(ctx,
				triple(u, "alex", "lives in", values[i], "alex|location"))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent upsert failed: %v", err)
		}
	}

	cards := activeTriples(t, s, u)
	if len(cards) != 1 {
		var got []string
		for _, c := range cards {
			got = append(got, c.Object)
		}
		t.Fatalf("want exactly 1 active value in the slot, got %d: %v", len(cards), got)
	}
}
