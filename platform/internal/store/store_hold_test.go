package store

import (
	"context"
	"strings"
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

func TestIsTestAccountDefaultsFalse(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	v, err := s.IsTestAccount(ctx, u)
	if err != nil || v {
		t.Fatalf("fresh account must not be test: %v %v", v, err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE users SET is_test = TRUE WHERE id = $1`, u); err != nil {
		t.Fatal(err)
	}
	v, err = s.IsTestAccount(ctx, u)
	if err != nil || !v {
		t.Fatalf("tagged account must read true: %v %v", v, err)
	}
}

func TestMemoryOverageCharge(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	const quota, block int64 = 1000, 1000
	const price = 6

	// Within quota: always allowed, no debit.
	ok, err := s.MemoryOverageCharge(ctx, u, 900, quota, block, price)
	if err != nil || !ok {
		t.Fatalf("within quota must allow: %v %v", ok, err)
	}

	// Fund 6 coins, push 1 block over: debit exactly 6, ledger row.
	if _, err := s.CreditCoins(ctx, u, 6, "test fund", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund: %v", err)
	}
	ok, err = s.MemoryOverageCharge(ctx, u, 1500, quota, block, price)
	if err != nil || !ok {
		t.Fatalf("affordable overage must allow: %v %v", ok, err)
	}
	var coins int64
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 0 {
		t.Fatalf("must debit exactly one block (6): balance %d", coins)
	}
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM coin_ledger WHERE user_id=$1 AND source='memory_overage' AND delta=-6`,
		u).Scan(&n); err != nil || n != 1 {
		t.Fatalf("ledger must carry the overage row: %v %d", err, n)
	}

	// Second block over with empty balance: refused, no partial debit.
	ok, err = s.MemoryOverageCharge(ctx, u, 2500, quota, block, price)
	if err != nil || ok {
		t.Fatalf("unaffordable overage must refuse: %v %v", ok, err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 0 {
		t.Fatalf("refusal must not move coins: %d", coins)
	}

	// Already-paid blocks are not double-charged: fund again, same
	// total still allows (1 block owed, 1 paid).
	if _, err := s.CreditCoins(ctx, u, 100, "test fund2", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("refund: %v", err)
	}
	ok, err = s.MemoryOverageCharge(ctx, u, 1500, quota, block, price)
	if err != nil || !ok {
		t.Fatalf("paid block must not recharge: %v %v", ok, err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 100 {
		t.Fatalf("no double charge: balance %d", coins)
	}
}

func TestMemorySubLifecycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	// No row for free accounts.
	sub, err := s.MemorySub(ctx, u)
	if err != nil || sub.HasRow {
		t.Fatalf("free account must have no sub row: %+v %v", sub, err)
	}

	// Fund and force over quota via the charge gate: subscribes.
	if _, err := s.CreditCoins(ctx, u, 50, "test fund", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund: %v", err)
	}
	ok, err := s.MemoryOverageCharge(ctx, u, 1500, 1000, 1000, 6)
	if err != nil || !ok {
		t.Fatalf("charge must subscribe: %v %v", ok, err)
	}
	sub, err = s.MemorySub(ctx, u)
	if err != nil || !sub.HasRow || sub.GraceSince != nil {
		t.Fatalf("fresh sub must be live, no grace: %+v %v", sub, err)
	}

	// Sweep with an expired window and empty balance: grace starts.
	if _, err := s.pool.Exec(ctx,
		`UPDATE memory_overage_subs SET active_until = now() - interval '1 hour' WHERE user_id = $1`, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE users SET coins = 0 WHERE id = $1`, u); err != nil {
		t.Fatal(err)
	}
	// Meter must read TWO blocks over (one paid, one not) for the
	// sweep to grace: the window payment covers its own block only.
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO user_memory_bytes (user_id, bytes) VALUES ($1, 2500)
		 ON CONFLICT (user_id) DO UPDATE SET bytes = 2500`, u); err != nil {
		t.Fatal(err)
	}
	renewed, graced, trimmed, _, err := s.SweepMemorySubs(ctx, 1000, 1000, 6, 72*time.Hour)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if renewed != 0 || graced != 1 || trimmed != 0 {
		t.Fatalf("want grace, got r=%d g=%d t=%d", renewed, graced, trimmed)
	}
	sub, _ = s.MemorySub(ctx, u)
	if sub.GraceSince == nil || !sub.PromptEarn {
		t.Fatalf("grace must stamp + prompt: %+v", sub)
	}

	// Top up + sweep: renews, clears grace.
	if _, err := s.CreditCoins(ctx, u, 50, "test topup", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("topup: %v", err)
	}
	renewed, graced, trimmed, _, err = s.SweepMemorySubs(ctx, 1000, 1000, 6, 72*time.Hour)
	if err != nil {
		t.Fatalf("sweep2: %v", err)
	}
	if renewed != 1 || graced != 0 {
		t.Fatalf("want renew, got r=%d g=%d", renewed, graced)
	}
	sub, _ = s.MemorySub(ctx, u)
	if sub.GraceSince != nil || sub.PromptEarn {
		t.Fatalf("renew must clear grace: %+v", sub)
	}
}

func TestMemorySubRenewalChargesAgain(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	const quota, block int64 = 1000, 1000
	const price = 6

	// First window: fund + charge.
	if _, err := s.CreditCoins(ctx, u, 50, "t1", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund: %v", err)
	}
	if ok, err := s.MemoryOverageCharge(ctx, u, 1500, quota, block, price); err != nil || !ok {
		t.Fatalf("first charge: %v %v", ok, err)
	}
	// Grow to 2 blocks over with an empty balance: the first block is
	// paid for this window, the second is not — must refuse.
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO user_memory_bytes (user_id, bytes) VALUES ($1, 2500)
		 ON CONFLICT (user_id) DO UPDATE SET bytes = 2500`, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE users SET coins = 0 WHERE id = $1`, u); err != nil {
		t.Fatal(err)
	}
	ok, err := s.MemoryOverageCharge(ctx, u, 2500, quota, block, price)
	if err != nil || ok {
		t.Fatalf("unpaid growth must refuse: %v %v", ok, err)
	}
	// Fund the second block: allowed, balance back to the remainder.
	if _, err := s.CreditCoins(ctx, u, 6, "t2", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund2: %v", err)
	}
	ok, err = s.MemoryOverageCharge(ctx, u, 2500, quota, block, price)
	if err != nil || !ok {
		t.Fatalf("funded growth must allow: %v %v", ok, err)
	}
	var coins int64
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 0 {
		t.Fatalf("growth top-up must debit exactly 6: balance %d", coins)
	}
	// Expire the window entirely AND age the payments out of it:
	// backdate both the window and the ledger rows 90d, so the old
	// payments fall outside the new window start. Renewal then costs
	// again even though the lifetime total shows 12 paid.
	if _, err := s.pool.Exec(ctx,
		`UPDATE memory_overage_subs SET active_until = now() - interval '60 days' WHERE user_id = $1`, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE coin_ledger SET created_at = now() - interval '91 days'
		  WHERE user_id = $1 AND source = 'memory_overage'`, u); err != nil {
		t.Fatal(err)
	}
	ok, err = s.MemoryOverageCharge(ctx, u, 2500, quota, block, price)
	if err != nil || ok {
		t.Fatalf("new window must not honor old payments: %v %v", ok, err)
	}
}

func TestMemoryTrimOrder(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	mkcard := func(layer string, pinned bool, content string, age time.Duration) string {
		var id string
		err := s.pool.QueryRow(ctx, `
INSERT INTO memory_cards (id, user_id, layer, kind, subject, predicate, object, content,
                          confidence, is_active, pinned, slot_key, object_key, multi_valued,
                          valid_from, observed_at, created_at)
VALUES (gen_random_uuid(), $1, $2, 'triple', 'user', 'p', 'o', $3,
        0.9, true, $4, '', '', false, now(), now(), now() - $5::interval)
RETURNING id::text`, u, layer, content, pinned, age.String()).Scan(&id)
		if err != nil {
			t.Fatalf("seed card: %v", err)
		}
		if _, err := s.pool.Exec(ctx, `
INSERT INTO memory_embeddings (card_id, user_id, embedding, updated_at)
SELECT id, user_id, ('[' || array_to_string(array(SELECT 0.1 FROM generate_series(1,1024)), ',') || ']')::vector, now()
  FROM memory_cards WHERE id = $1`, id); err != nil {
			t.Fatalf("seed embedding: %v", err)
		}
		if _, err := s.pool.Exec(ctx,
			`SELECT bump_memory_bytes($1, memory_card_bytes(content, TRUE) FROM memory_cards WHERE id=$2)`,
			u, id); err != nil {
			// Measured via subselect form instead.
			if _, err2 := s.pool.Exec(ctx, `
SELECT bump_memory_bytes($1, mcb) FROM
  (SELECT memory_card_bytes(content, TRUE) AS mcb FROM memory_cards WHERE id = $2) x`, u, id); err2 != nil {
				t.Fatalf("meter: %v %v", err, err2)
			}
		}
		return id
	}

	l2 := mkcard("L2", false, "old summary content here padding xxxxxxxxxxxxxxxxx", 72*time.Hour)
	l1 := mkcard("L1", false, "hand fact content here padding xxxxxxxxxxxxxxxxxxx", 48*time.Hour)
	pinned := mkcard("L1", true, "pinned keepsake content padding xxxxxxxxxxxxxxxxx", 96*time.Hour)
	l3 := mkcard("L3", false, "triple fact content padding xxxxxxxxxxxxxxxxxxxxx", 24*time.Hour)

	var before int64
	if err := s.pool.QueryRow(ctx,
		`SELECT bytes FROM user_memory_bytes WHERE user_id=$1`, u).Scan(&before); err != nil {
		t.Fatal(err)
	}
	// Quota that keeps exactly the pinned card + one more: L2 (oldest
	// derived) must die first.
	var pinnedBytes, oneMore int64
	if err := s.pool.QueryRow(ctx,
		`SELECT memory_card_bytes(content, TRUE) FROM memory_cards WHERE id=$1`, pinned).Scan(&pinnedBytes); err != nil {
		t.Fatal(err)
	}
	quota := before - 5000 // forces multi-row trim
	var del, freed int64
	if err := s.pool.QueryRow(ctx,
		`SELECT deleted, freed FROM memory_trim_to_quota($1,$2)`, u, quota).Scan(&del, &freed); err != nil {
		t.Fatalf("trim: %v", err)
	}
	if del == 0 || freed == 0 {
		t.Fatal("trim must remove rows")
	}
	var aliveL2, aliveL1, alivePinned, aliveL3 int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE id=$1`, l2).Scan(&aliveL2)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE id=$1`, l1).Scan(&aliveL1)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE id=$1`, pinned).Scan(&alivePinned)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE id=$1`, l3).Scan(&aliveL3)
	if aliveL2 != 0 {
		t.Fatal("oldest derived (L2) must trim first")
	}
	if alivePinned != 1 {
		t.Fatal("pinned must survive until last")
	}
	_ = oneMore
	var after int64
	if err := s.pool.QueryRow(ctx,
		`SELECT bytes FROM user_memory_bytes WHERE user_id=$1`, u).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after > quota {
		t.Fatalf("meter must be back within quota: %d > %d", after, quota)
	}
}

func TestMemoryPartialRenewal(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	const quota, block int64 = 1000, 1000
	const price = 15

	// 3 blocks owed (1500 over a 1000 quota at 500-block test size is
	// awkward; use the real shape: owed=3 via 2500 bytes over 1000
	// quota with 500-byte blocks is contrived — instead simulate the
	// documented case: 150MB over 50MB = 3 blocks, price 15).
	bq, bb := int64(50*1024*1024), int64(50*1024*1024)
	// Shrink the numbers for a fast test while keeping the ratio:
	// quota 1000, block 500 => 3000 bytes = 4 blocks owed.
	_ = bq
	_ = bb

	// 3000 bytes over quota 1000 with block 1000 => 2 blocks owed.
	// (mirrors 150MB over 50MB with 50MB blocks = 2 blocks; the
	// 150MB/6-coin scenario: balance 6 < 2 blocks x 15 => partial.)
	_ = quota

	// Byte-proportional partial: 3000 owed extra at price 3/block
	// costs 9; balance 6 buys 6/3 = 2 x 1000 = 2000 covered bytes.
	// This is the user's 150MB/6-coin scenario scaled down.
	if _, err := s.CreditCoins(ctx, u, 6, "t", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund: %v", err)
	}
	ok, err := s.MemoryOverageCharge(ctx, u, 4000, 1000, 1000, 3)
	if err != nil {
		t.Fatalf("charge: %v", err)
	}
	if !ok {
		t.Fatal("partial payment must succeed (allow)")
	}
	sub, err := s.MemorySub(ctx, u)
	if err != nil || !sub.HasRow {
		t.Fatalf("sub row: %v %v", sub, err)
	}
	if sub.CoveredExtraBytes != 2000 {
		t.Fatalf("2000 bytes must be covered (6 coins / 3 x 1000), got %d", sub.CoveredExtraBytes)
	}
	if sub.GraceSince != nil {
		t.Fatalf("partial payment clears grace: %+v", sub)
	}
	var coins int64
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 0 {
		t.Fatalf("must debit all 6 coins: balance %d", coins)
	}

	// Covered ceiling: free quota + covered extra.
	ceil, err := s.MemoryCoveredQuota(ctx, u, 1000, 1000)
	if err != nil || ceil != 3000 {
		t.Fatalf("covered ceiling = 1000 + 2000 = 3000, got %v %v", ceil, err)
	}

	// Same total re-charged: owed 3000, covered 2000, gap 1000 =>
	// cost 3, balance 0 => defer (the covered ceiling protects 3000;
	// the uncovered 1000 waits for top-up).
	ok, err = s.MemoryOverageCharge(ctx, u, 4000, 1000, 1000, 3)
	if err != nil || ok {
		t.Fatalf("uncovered remainder must still defer when broke: %v %v", ok, err)
	}
	// Live window: growth deferral must NOT start grace (the covered
	// ceiling stands). Fund the remainder and recover.
	if _, err := s.CreditCoins(ctx, u, 3, "t2", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund remainder: %v", err)
	}
	ok, err = s.MemoryOverageCharge(ctx, u, 4000, 1000, 1000, 3)
	if err != nil || !ok {
		t.Fatalf("remainder affordable must allow: %v %v", ok, err)
	}
	sub, _ = s.MemorySub(ctx, u)
	if sub.CoveredExtraBytes != 3000 {
		t.Fatalf("covered must be 3000 after remainder: %d", sub.CoveredExtraBytes)
	}
	if sub.GraceSince != nil {
		t.Fatal("live window remainder must not start grace")
	}

	// Growth to 5000 owed extra: gap 2000, cost 6, balance 0 =>
	// live window defers silently, grace NOT started, covered stays.
	ok, err = s.MemoryOverageCharge(ctx, u, 6000, 1000, 1000, 3)
	if err != nil || ok {
		t.Fatalf("unaffordable growth must defer: %v %v", ok, err)
	}
	sub, _ = s.MemorySub(ctx, u)
	if sub.GraceSince != nil {
		t.Fatal("live window growth must not start grace")
	}
	if sub.CoveredExtraBytes != 3000 {
		t.Fatalf("covered must stay 3000: %d", sub.CoveredExtraBytes)
	}
}

func TestMemoryTrimToPaidCeiling(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	mk := func(layer string, pinned bool, content string) string {
		var id string
		if err := s.pool.QueryRow(ctx, `
INSERT INTO memory_cards (id, user_id, layer, kind, subject, predicate, object, content,
                          confidence, is_active, pinned, slot_key, object_key, multi_valued,
                          valid_from, observed_at, created_at)
VALUES (gen_random_uuid(), $1, $2, 'triple', 'user', 'p', 'o', $3,
        0.9, true, $4, '', '', false, now(), now(), now())
RETURNING id::text`, u, layer, content, pinned).Scan(&id); err != nil {
			t.Fatalf("card: %v", err)
		}
		return id
	}

	keep := mk("L3", false, strings.Repeat("k", 800)) // newest, within ceiling
	trimme := mk("L2", false, strings.Repeat("t", 800))

	// Meter both cards, per-row (matches how the trim computes cb).
	for _, cid := range []string{keep, trimme} {
		if _, err := s.pool.Exec(ctx, `
SELECT bump_memory_bytes($1, mcb) FROM
  (SELECT memory_card_bytes(content, e.card_id IS NOT NULL) AS mcb
     FROM memory_cards c LEFT JOIN memory_embeddings e ON e.card_id = c.id
    WHERE c.id = $2) x`,
			u, cid); err != nil {
			t.Fatalf("meter: %v", err)
		}
	}
	var cb int64
	if err := s.pool.QueryRow(ctx,
		`SELECT memory_card_bytes(content, e.card_id IS NOT NULL) FROM memory_cards c
         LEFT JOIN memory_embeddings e ON e.card_id = c.id WHERE c.id=$1`, trimme).Scan(&cb); err != nil {
		t.Fatal(err)
	}
	ceiling := cb
	var before int64
	if err := s.pool.QueryRow(ctx,
		`SELECT bytes FROM user_memory_bytes WHERE user_id=$1`, u).Scan(&before); err != nil {
		t.Fatal(err)
	}
	// Ceiling = L2 card's byte cost. Trim order is L2 before L3
	// (derived first): L2 dies, meter drops to L2's bytes which equals
	// the ceiling → stop before touching the L3 keep card. This pins
	// both the tier order and the stop condition.
	var del, freed int64
	if err := s.pool.QueryRow(ctx,
		`SELECT deleted, freed FROM memory_trim_to_paid($1,$2)`, u, ceiling).Scan(&del, &freed); err != nil {
		t.Fatalf("trim: %v", err)
	}
	var before2 int64
	_ = s.pool.QueryRow(ctx, `SELECT bytes FROM user_memory_bytes WHERE user_id=$1`, u).Scan(&before2)
	if del != 1 {
		t.Fatalf("trim must remove exactly the uncovered card: %d", del)
	}
	var alive int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE id=$1 AND is_active`, keep).Scan(&alive); err != nil || alive != 1 {
		t.Fatalf("covered card must survive: %v %d", err, alive)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM memory_cards WHERE id=$1 AND is_active`, trimme).Scan(&alive); err != nil || alive != 0 {
		t.Fatalf("uncovered card must be trimmed: %v %d", err, alive)
	}
	var after int64
	if err := s.pool.QueryRow(ctx,
		`SELECT bytes FROM user_memory_bytes WHERE user_id=$1`, u).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after > ceiling {
		t.Fatalf("meter must be within covered ceiling: %d > %d", after, ceiling)
	}
	_ = before
}

func TestMemoryZeroBalanceFallsToFree(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	// 3 owed, zero balance: refuse, grace starts, 0 covered.
	ok, err := s.MemoryOverageCharge(ctx, u, 4000, 1000, 1000, 3)
	if err != nil || ok {
		t.Fatalf("zero balance must refuse: %v %v", ok, err)
	}
	sub, _ := s.MemorySub(ctx, u)
	if sub.GraceSince == nil || sub.CoveredExtraBytes != 0 {
		t.Fatalf("zero balance must grace with 0 covered: %+v", sub)
	}
	ceil, err := s.MemoryCoveredQuota(ctx, u, 1000, 1000)
	if err != nil || ceil != 1000 {
		t.Fatalf("covered clamps to free quota: %v %v", ceil, err)
	}
}

func TestPremiumEntitlements(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	// Not owned initially.
	owned, err := s.HasEntitlement(ctx, u, "style_pack:spicy")
	if err != nil || owned {
		t.Fatalf("fresh account must not own: %v %v", owned, err)
	}

	// Purchase requires coins.
	if _, err := s.PurchaseEntitlement(ctx, u, "style_pack:spicy", 25, 0, "{}"); err != ErrInsufficientCoins {
		t.Fatalf("broke purchase must be refused: %v", err)
	}

	// Fund and purchase (owned forever, ttl=0).
	if _, err := s.CreditCoins(ctx, u, 25, "t", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund: %v", err)
	}
	ent, err := s.PurchaseEntitlement(ctx, u, "style_pack:spicy", 25, 0, "{}")
	if err != nil {
		t.Fatalf("purchase: %v", err)
	}
	if ent.ExpiresAt != nil {
		t.Fatal("owned entitlement must not expire")
	}
	var coins int64
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 0 {
		t.Fatalf("must debit exactly 25: %d", coins)
	}
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM coin_ledger WHERE user_id=$1 AND source='subscription' AND delta=-25`,
		u).Scan(&n); err != nil || n != 1 {
		t.Fatalf("ledger must carry the subscription row: %v %d", err, n)
	}

	// Owned now.
	owned, err = s.HasEntitlement(ctx, u, "style_pack:spicy")
	if err != nil || !owned {
		t.Fatalf("purchased must be owned: %v %v", owned, err)
	}

	// Monthly: first grant then extension from max(now, expiry).
	if _, err := s.CreditCoins(ctx, u, 50, "t2", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund2: %v", err)
	}
	m1, err := s.PurchaseEntitlement(ctx, u, "priority_queue", 15, 30*24*time.Hour, "{}")
	if err != nil {
		t.Fatalf("monthly purchase: %v", err)
	}
	if m1.ExpiresAt == nil {
		t.Fatal("monthly must carry expiry")
	}
	// Second purchase extends from the later of now/expiry.
	m2, err := s.PurchaseEntitlement(ctx, u, "priority_queue", 15, 30*24*time.Hour, "{}")
	if err != nil {
		t.Fatalf("monthly renewal: %v", err)
	}
	if !m2.ExpiresAt.After(m1.ExpiresAt.Add(29*24*time.Hour)) {
		t.Fatalf("renewal must extend ~30d from expiry: %v -> %v", m1.ExpiresAt, m2.ExpiresAt)
	}

	// List round-trips.
	list, err := s.ListEntitlements(ctx, u)
	if err != nil || len(list) < 2 {
		t.Fatalf("list: %v %d", err, len(list))
	}

	// Style pack selector round-trips.
	if err := s.SetStylePack(ctx, u, "spicy"); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := s.StylePack(ctx, u)
	if err != nil || got != "spicy" {
		t.Fatalf("style pack: %q %v", got, err)
	}
	if err := s.SetStylePack(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.StylePack(ctx, u); got != "" {
		t.Fatalf("clear: %q", got)
	}
}
