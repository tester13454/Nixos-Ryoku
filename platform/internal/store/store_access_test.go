package store

// DB-backed tests for the Phase 1 access-control and economy fixes, and the
// Phase 5 checkpoint invariants.
//
// Each of these corresponds to a defect that was live in the service:
//   * conversations were readable by any authenticated user who knew a UUID
//   * `source: streak` minted unlimited coins
//   * concurrent turns could each consume a session-budget unit
//   * a checkpoint could be completed more than once

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/domain"
)

func newConversation(t *testing.T, s *Store, userID string) *domain.Conversation {
	t.Helper()
	c := &domain.Conversation{ID: newUUID(), UserID: userID, Title: "t"}
	if err := s.CreateConversation(context.Background(), c); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return c
}

func TestConversationForUserRejectsStrangers(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	owner := seedUser(t, s)
	stranger := seedUser(t, s)
	conv := newConversation(t, s, owner)

	if _, err := s.ConversationForUser(ctx, owner, conv.ID); err != nil {
		t.Fatalf("owner should read their own conversation: %v", err)
	}
	// The IDOR: an authenticated user who learns a UUID must not read it.
	if _, err := s.ConversationForUser(ctx, stranger, conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger should get ErrNotFound, got %v", err)
	}
}

func TestMessagesForUserRejectsStrangers(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	owner := seedUser(t, s)
	stranger := seedUser(t, s)
	conv := newConversation(t, s, owner)
	if err := s.AddMessage(ctx, owner, &domain.Message{ID: newUUID(), ConversationID: conv.ID,
		Role: domain.RoleUser, Content: "private"}); err != nil {
		t.Fatal(err)
	}

	if msgs, err := s.MessagesForUser(ctx, owner, conv.ID, 10); err != nil || len(msgs) != 1 {
		t.Fatalf("owner should see 1 message, got %d (%v)", len(msgs), err)
	}
	if msgs, err := s.MessagesForUser(ctx, stranger, conv.ID, 10); err == nil || len(msgs) != 0 {
		t.Fatalf("stranger must not read the transcript, got %d messages (%v)", len(msgs), err)
	}
}

func TestMarkStreakClaimedIsOncePerDay(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	first, err := s.MarkStreakClaimed(ctx, u, day)
	if err != nil || !first {
		t.Fatalf("first claim should win, got %v (%v)", first, err)
	}
	second, err := s.MarkStreakClaimed(ctx, u, day)
	if err != nil {
		t.Fatal(err)
	}
	if second {
		t.Fatal("a second streak claim on the same day must lose")
	}
}

// Regression: daily_streaks shipped with `day DATE PRIMARY KEY`, a key on the
// day alone. That allows one streak row per day for the whole installation, so
// the second user to claim collided on it and every later claim returned 500.
func TestStreakClaimIsPerUserNotGlobal(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	day := Today()

	first, err := s.MarkStreakClaimed(ctx, seedUser(t, s), day)
	if err != nil {
		t.Fatalf("first user: %v", err)
	}
	if !first {
		t.Fatal("the first user should win their claim")
	}
	second, err := s.MarkStreakClaimed(ctx, seedUser(t, s), day)
	if err != nil {
		t.Fatalf("a second user must not collide on the day key: %v", err)
	}
	if !second {
		t.Fatal("a different user should win their own claim")
	}
}

func TestMarkStreakClaimedConcurrentOnlyOneWins(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	var wins int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.MarkStreakClaimed(ctx, u, day)
			if err == nil && ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d callers believed they claimed the streak, want exactly 1", wins)
	}
}

func TestClaimEarnRespectsDailyCap(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	for i := 1; i <= 3; i++ {
		n, err := s.ClaimEarn(ctx, u, day, "share", 3)
		if err != nil {
			t.Fatalf("claim %d: %v", i, err)
		}
		if n != i {
			t.Fatalf("claim %d returned %d", i, n)
		}
	}
	if _, err := s.ClaimEarn(ctx, u, day, "share", 3); !errors.Is(err, ErrEarnCapped) {
		t.Fatalf("4th claim should be capped, got %v", err)
	}
}

func TestClaimEarnConcurrentNeverExceedsCap(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	var wg sync.WaitGroup
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.ClaimEarn(ctx, u, day, "share", 3) // errors expected
		}()
	}
	wg.Wait()

	var claims int
	if err := s.pool.QueryRow(ctx,
		`SELECT claims FROM daily_earn_caps WHERE user_id=$1 AND day=$2 AND source='share'`,
		u, day).Scan(&claims); err != nil {
		t.Fatal(err)
	}
	if claims > 3 {
		t.Fatalf("cap breached under concurrency: %d claims", claims)
	}
}

func TestReleaseEarnClaimAllowsRetry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	if _, err := s.ClaimEarn(ctx, u, day, "share", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimEarn(ctx, u, day, "share", 1); !errors.Is(err, ErrEarnCapped) {
		t.Fatal("expected the cap to bite")
	}
	// A failed credit must not consume the user's claim.
	if err := s.ReleaseEarnClaim(ctx, u, day, "share"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimEarn(ctx, u, day, "share", 1); err != nil {
		t.Fatalf("claim should be available again after release: %v", err)
	}
}

func TestSpendSessionBudgetIsGuarded(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	if _, err := s.GrantSessionBudget(ctx, u, day, 1, false); err != nil {
		t.Fatal(err)
	}
	ok, err := s.SpendSessionBudget(ctx, u, day)
	if err != nil || !ok {
		t.Fatalf("the single unit should be spendable, got %v (%v)", ok, err)
	}
	ok, err = s.SpendSessionBudget(ctx, u, day)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("a second spend must report that nothing was consumed")
	}
}

// Concurrent turns all reading budget > 0 must not each take a free unit.
func TestSpendSessionBudgetConcurrentDoesNotOverdraw(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	day := Today()

	const granted = 3
	if _, err := s.GrantSessionBudget(ctx, u, day, granted, false); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	spent := 0
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := s.SpendSessionBudget(ctx, u, day); err == nil && ok {
				mu.Lock()
				spent++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if spent != granted {
		t.Fatalf("%d units consumed, but only %d were granted", spent, granted)
	}
	usage, err := s.UsageForDay(ctx, u, day)
	if err != nil {
		t.Fatal(err)
	}
	if usage.SessionBudget != 0 {
		t.Fatalf("budget should be exhausted, got %d", usage.SessionBudget)
	}
}

// --- characters ------------------------------------------------------------

func TestUpsertCharacterIsIdempotentByContentHash(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	c := &domain.Character{UserID: u, Name: "A", Description: "desc", ContentHash: "abc123"}
	first, err := s.UpsertCharacter(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	// Same card again, with an updated description.
	again := &domain.Character{UserID: u, Name: "A", Description: "revised", ContentHash: "abc123"}
	second, err := s.UpsertCharacter(ctx, again)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("re-import created a new row: %s then %s", first.ID, second.ID)
	}
	list, err := s.ListCharacters(ctx, u, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("want 1 character after re-import, got %d", len(list))
	}
}

func TestCharacterOwnershipIsScoped(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := seedUser(t, s)
	b := seedUser(t, s)

	c, err := s.UpsertCharacter(ctx, &domain.Character{UserID: a, Name: "A", ContentHash: "h1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CharacterForUser(ctx, a, c.ID); err != nil {
		t.Fatalf("owner should read it: %v", err)
	}
	if _, err := s.CharacterForUser(ctx, b, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user must not read it, got %v", err)
	}
	chars, err := s.ListCharacters(ctx, b, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(chars) != 0 {
		t.Fatalf("user b sees %d of user a's characters", len(chars))
	}
}

// --- ad checkpoints --------------------------------------------------------

func TestEnsureDueCheckpointIsIdempotent(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	first, _, err := s.EnsureDueCheckpoint(ctx, u, 10, 0)
	if err != nil || first == nil {
		t.Fatalf("first ensure: %v", err)
	}
	second, _, err := s.EnsureDueCheckpoint(ctx, u, 10, 0)
	if err != nil || second == nil {
		t.Fatalf("second ensure: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("a second live checkpoint was created: %s then %s", first.ID, second.ID)
	}
	var live int
	s.pool.QueryRow(ctx, `SELECT count(*) FROM ad_checkpoints
		WHERE user_id=$1 AND state='due'`, u).Scan(&live)
	if live != 1 {
		t.Fatalf("%d live checkpoints, want 1", live)
	}
}

func TestCompleteCheckpointCannotBeReplayed(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	cp, _, err := s.EnsureDueCheckpoint(ctx, u, 10, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCheckpoint(ctx, cp.ID, u, "mock"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCheckpoint(ctx, cp.ID, u, "mock"); !errors.Is(err, ErrCheckpointConsumed) {
		t.Fatalf("a replayed completion must not pay twice, got %v", err)
	}
}

func TestCompleteCheckpointRejectsStranger(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	owner := seedUser(t, s)
	stranger := seedUser(t, s)

	cp, _, err := s.EnsureDueCheckpoint(ctx, owner, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCheckpoint(ctx, cp.ID, stranger, "mock"); !errors.Is(err, ErrCheckpointConsumed) {
		t.Fatalf("another user must not complete it, got %v", err)
	}
}

// One impression per checkpoint. This is the invalid-traffic guard: a publisher
// reporting two views for one ad break is inflating its numbers.
func TestOneImpressionPerCheckpoint(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	cp, _, err := s.EnsureDueCheckpoint(ctx, u, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordImpression(ctx, cp.ID, u, "mock", "c1", 0.8, 3); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordImpression(ctx, cp.ID, u, "mock", "c1", 0.8, 3); !errors.Is(err, ErrCheckpointConsumed) {
		t.Fatalf("a second impression must be refused, got %v", err)
	}
	var n int
	s.pool.QueryRow(ctx, `SELECT count(*) FROM ad_impressions`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d impressions recorded for one checkpoint", n)
	}
}

func TestExpireOldCheckpoints(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	cp, _, err := s.EnsureDueCheckpoint(ctx, u, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Not yet old.
	if n, err := s.ExpireOldCheckpoints(ctx, u, time.Hour); err != nil || n != 0 {
		t.Fatalf("a fresh checkpoint must not expire: n=%d err=%v", n, err)
	}
	if n, err := s.ExpireOldCheckpoints(ctx, u, 0); err != nil || n != 1 {
		t.Fatalf("an old checkpoint should expire: n=%d err=%v", n, err)
	}
	if _, err := s.DueCheckpoint(ctx, u); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired checkpoint should no longer be due")
	}
	// And a new one can now be issued, so the user is not blocked forever.
	if _, _, err := s.EnsureDueCheckpoint(ctx, u, 10, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckpointForUser(ctx, u, cp.ID); err != nil {
		t.Fatal(err)
	}
}

// Regression: the LEFT JOIN leaves creative_id NULL for a completed checkpoint
// with no impression row, which is the normal case while no ad SDK is present
// (viewable_ratio is reported as 0, so no impression is recorded). Scanning
// that NULL into a plain string made /api/me/ad-rewards return 500.
func TestAdRewardHistoryToleratesMissingImpression(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	cp, _, err := s.EnsureDueCheckpoint(ctx, u, 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCheckpoint(ctx, cp.ID, u, "mock"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.AdRewardHistory(ctx, u, 10)
	if err != nil {
		t.Fatalf("history must tolerate a missing impression row: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 record, got %d", len(rows))
	}
	if rows[0].HasImpression {
		t.Fatal("no impression was recorded, so HasImpression should be false")
	}
	if rows[0].CreativeID != "" {
		t.Fatalf("creative id should be empty, got %q", rows[0].CreativeID)
	}
}

func TestAdRewardHistoryReportsImpressionEvidence(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)

	cp, _, err := s.EnsureDueCheckpoint(ctx, u, 12, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordImpression(ctx, cp.ID, u, "mock", "creative-7", 0.75, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCheckpoint(ctx, cp.ID, u, "mock"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.AdRewardHistory(ctx, u, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 record, got %d", len(rows))
	}
	r := rows[0]
	if !r.HasImpression || r.ViewableRatio != 0.75 || r.ViewableSeconds != 4 {
		t.Fatalf("impression evidence not surfaced: %+v", r)
	}
	if r.RewardCoins != 12 || r.RewardTurns != 3 {
		t.Fatalf("reward amounts wrong: %+v", r)
	}
}

// Import was authenticated but unthrottled, so one account could pull an
// unbounded number of cards: a cost, a way to fill the catalog with copies, and
// a way to hammer provider APIs hard enough to get the whole deployment blocked.
func TestClaimRateLimitCapsAndReleases(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	day := Today()

	for i := 1; i <= 3; i++ {
		if err := s.ClaimRateLimit(ctx, u, day, "import", 3); err != nil {
			t.Fatalf("claim %d: %v", i, err)
		}
	}
	if err := s.ClaimRateLimit(ctx, u, day, "import", 3); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("fourth claim should be capped, got %v", err)
	}

	// A failed import must not spend the allowance.
	s.ReleaseRateLimit(ctx, u, day, "import")
	if err := s.ClaimRateLimit(ctx, u, day, "import", 3); err != nil {
		t.Fatalf("a released claim should be reusable: %v", err)
	}

	// Buckets are independent: capping imports must not cap something else.
	if err := s.ClaimRateLimit(ctx, u, day, "public-fetch", 1); err != nil {
		t.Fatalf("a different bucket should be unaffected: %v", err)
	}
	if err := s.ClaimRateLimit(ctx, u, day, "public-fetch", 1); !errors.Is(err, ErrRateLimited) {
		t.Fatal("the second public-fetch should be capped")
	}

	// A zero limit disables the cap rather than blocking everything.
	if err := s.ClaimRateLimit(ctx, u, day, "unlimited", 0); err != nil {
		t.Fatalf("a zero limit should mean no cap: %v", err)
	}
}
