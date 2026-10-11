package store

import (
	"context"
	"testing"
	"time"
)

func TestAgeHoldLifecycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	// Place: hold bit + timestamp + earning frozen.
	if err := s.SetAgeHold(ctx, u, true); err != nil {
		t.Fatalf("set hold: %v", err)
	}
	got, err := s.UserByID(ctx, u)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !got.AgeHold || got.AgeHoldSince == nil || !got.CoinEarningBlocked {
		t.Fatalf("hold not reflected: %+v", got)
	}

	// Watchlist roster round-trips.
	if err := s.WatchlistAdd(ctx, u, "test", 1); err != nil {
		t.Fatalf("watchlist add: %v", err)
	}
	roster, err := s.Watchlist(ctx, 10)
	if err != nil || len(roster) != 1 || roster[0].UserID != u {
		t.Fatalf("roster = %+v, %v", roster, err)
	}

	// Not overdue yet.
	over, err := s.AgeHoldOverdue(ctx, time.Now().UTC().Add(-time.Hour))
	if err != nil || len(over) != 0 {
		t.Fatalf("fresh hold must not be overdue: %v %v", over, err)
	}
	// Overdue with an old cutoff.
	over, err = s.AgeHoldOverdue(ctx, time.Now().UTC().Add(time.Hour))
	if err != nil || len(over) != 1 {
		t.Fatalf("hold must be overdue: %v %v", over, err)
	}

	// Release: bits cleared, roster dropped.
	if err := s.WatchlistRemove(ctx, u); err != nil {
		t.Fatalf("watchlist remove: %v", err)
	}
	if err := s.SetAgeHold(ctx, u, false); err != nil {
		t.Fatalf("clear hold: %v", err)
	}
	got, err = s.UserByID(ctx, u)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got.AgeHold || got.AgeHoldSince != nil {
		t.Fatalf("hold not cleared: %+v", got)
	}
	roster, err = s.Watchlist(ctx, 10)
	if err != nil || len(roster) != 0 {
		t.Fatalf("roster must be empty: %+v %v", roster, err)
	}
}

func TestShadowAndAuthorRoundTrip(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	a := seedUser(t, s)
	b := seedUser(t, s)

	if err := s.RecordShadow(ctx, "lives in", "location", "location", 0.97, true); err != nil {
		t.Fatalf("record shadow: %v", err)
	}
	total, agree, perSlot, err := s.ShadowStats(ctx, time.Now().UTC().Add(-time.Hour))
	if err != nil || total != 1 || agree != 1 || perSlot["location"] != [2]int{1, 1} {
		t.Fatalf("shadow stats = %d/%d %v %v", total, agree, perSlot, err)
	}

	if err := s.SetAuthorScore(ctx, b, a, 0.88); err != nil { // reversed order on purpose
		t.Fatalf("set author score: %v", err)
	}
	score, _, ok, err := s.AuthorScore(ctx, a, b)
	if err != nil || !ok || score != 0.88 {
		t.Fatalf("author score = %v %v %v", score, ok, err)
	}
	if _, _, ok, _ := s.AuthorScore(ctx, a, seedUser(t, s)); ok {
		t.Fatal("missing pair must report ok=false")
	}

	prof, err := s.GetProfile(ctx, a)
	if err != nil || len(prof) != 0 {
		t.Fatalf("fresh profile must be empty: %v %v", prof, err)
	}
	if err := s.SetProfile(ctx, a, map[string]any{"messages": 12}); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	prof, err = s.GetProfile(ctx, a)
	if err != nil || prof["messages"] != float64(12) {
		t.Fatalf("profile round trip = %v %v", prof, err)
	}
}

func TestMemoryMetering(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	// Fresh account: zero bytes.
	b, err := s.MemoryUsage(ctx, u)
	if err != nil || b != 0 {
		t.Fatalf("fresh account must be 0: %d %v", b, err)
	}

	// A card with an embedding meters content + 4096.
	var cardID string
	if err := s.pool.QueryRow(ctx, `
INSERT INTO memory_cards (id, user_id, layer, kind, subject, predicate, object, content,
                          confidence, is_active, slot_key, object_key, multi_valued,
                          valid_from, observed_at)
VALUES (gen_random_uuid(), $1, 'L3', 'triple', 'user', 'lives in', 'berlin', '{"x":"some content"}'::jsonb,
        0.9, true, 'user|location', 'berlin', false, now(), now())
RETURNING id::text`, u).Scan(&cardID); err != nil {
		t.Fatalf("seed card: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `
INSERT INTO memory_embeddings (card_id, user_id, embedding, updated_at)
SELECT id, user_id, ('[' || array_to_string(array(SELECT 0.1 FROM generate_series(1,1024)), ',') || ']')::vector, now()
  FROM memory_cards WHERE id = $1`, cardID); err != nil {
		t.Fatalf("seed embedding: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `
SELECT bump_memory_bytes($1, mcb)
  FROM (SELECT memory_card_bytes(content, TRUE) AS mcb FROM memory_cards WHERE id = $2) x`,
		u, cardID); err != nil {
		t.Fatalf("bump up: %v", err)
	}
	b, err = s.MemoryUsage(ctx, u)
	if err != nil || b == 0 {
		t.Fatalf("metered bytes must be positive: %d %v", b, err)
	}

	// Delete releases the bytes.
	if err := s.DeleteMemoryCard(ctx, u, cardID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	b2, err := s.MemoryUsage(ctx, u)
	if err != nil {
		t.Fatalf("read after delete: %v", err)
	}
	if b2 >= b {
		t.Fatalf("delete must release bytes: before=%d after=%d", b, b2)
	}
}
