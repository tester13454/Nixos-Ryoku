package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/pooling"
)

// seedPoolUser inserts a user plus the coarse signals the observation
// query reads: a geo tier, an attestation hardware concurrency, weekly
// daily_usage rows, and reward completions. Returns the user id.
func seedPoolUser(t *testing.T, s *Store, geoTier string, hw int, days int, rewards int) string {
	t.Helper()
	uid := seedUser(t, s)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET geo_tier = $1 WHERE id = $2`, geoTier, uid); err != nil {
		t.Fatalf("set geo tier: %v", err)
	}
	if hw > 0 {
		if _, err := s.pool.Exec(ctx, `
INSERT INTO onboarding_attestation_logs (user_id, ip_hash, cpu_time_ms, hw_concurrency, risk_score)
VALUES ($1, 'iphash', 10, $2, 0)`, uid, hw); err != nil {
			t.Fatalf("seed attestation: %v", err)
		}
	}
	for d := 0; d < days; d++ {
		if _, err := s.pool.Exec(ctx, `
INSERT INTO daily_usage (user_id, day, turns_used) VALUES ($1, $2, 3)
ON CONFLICT (user_id, day) DO NOTHING`,
			uid, time.Now().UTC().AddDate(0, 0, -d).Format("2006-01-02")); err != nil {
			t.Fatalf("seed usage: %v", err)
		}
	}
	for r := 0; r < rewards; r++ {
		if _, err := s.pool.Exec(ctx, `
INSERT INTO ad_rewards (token, user_id, coins) VALUES ($1, $2, 5)`,
			fmt.Sprintf("tok_%s_%d", uid[:8], r), uid); err != nil {
			t.Fatalf("seed reward: %v", err)
		}
	}
	return uid
}

func TestPoolFlowEndToEnd(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	secret := []byte("test-pool-secret")

	// Two clusters that each clear the threshold, one that does not.
	for i := 0; i < 12; i++ {
		seedPoolUser(t, s, "A", 8, 2, 1)
	}
	for i := 0; i < 10; i++ {
		seedPoolUser(t, s, "B", 2, 1, 0)
	}
	seedPoolUser(t, s, "C", 16, 1, 0) // lone user: cluster below MinK

	obs, err := s.PoolObservations(ctx, time.Now().UTC().AddDate(0, 0, -7), secret)
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	// The store DB is shared across tests, so assert on our buckets only,
	// never on the global observation count.
	countBucket := func(prefix string) int {
		n := 0
		for _, o := range obs {
			if len(o.Bucket) >= len(prefix) && o.Bucket[:len(prefix)] == prefix {
				n++
			}
		}
		return n
	}
	if got := countBucket("MID_GEOA"); got != 12 {
		t.Fatalf("MID_GEOA observations = %d, want 12", got)
	}
	if got := countBucket("LOW_GEOB"); got != 10 {
		t.Fatalf("LOW_GEOB observations = %d, want 10", got)
	}
	if got := countBucket("HIGH_GEOC"); got != 1 {
		t.Fatalf("HIGH_GEOC observations = %d, want 1", got)
	}

	pools := pooling.BuildPools(obs, time.Now())
	ours := map[string]bool{}
	for _, p := range pools {
		switch p.Bucket {
		case "MID_GEOA", "LOW_GEOB", "HIGH_GEOC":
			ours[p.Bucket] = true
		}
	}
	// MID_GEOA (12) and LOW_GEOB (10) must pool; HIGH_GEOC (1) must not.
	if !ours["MID_GEOA"] || !ours["LOW_GEOB"] {
		t.Fatalf("expected pools for MID_GEOA and LOW_GEOB, got %v", ours)
	}
	if ours["HIGH_GEOC"] {
		t.Fatal("HIGH_GEOC has 1 contributor but formed a pool")
	}
	pools = filterBuckets(pools, []string{"MID_GEOA", "LOW_GEOB"})
	for _, p := range pools {
		if !pooling.ValidClusterKey(p.ClusterKey) {
			t.Fatalf("invalid cluster key %q", p.ClusterKey)
		}
		if p.K < pooling.MinK {
			t.Fatalf("pool below threshold: K=%d", p.K)
		}
		if err := s.UpsertBehaviorPool(ctx, p); err != nil {
			t.Fatalf("upsert: %v", err)
		}
	}

	// Idempotent: re-running the same window must not double-count.
	obs2, _ := s.PoolObservations(ctx, time.Now().UTC().AddDate(0, 0, -7), secret)
	for _, p := range pooling.BuildPools(obs2, time.Now()) {
		if err := s.UpsertBehaviorPool(ctx, p); err != nil {
			t.Fatalf("upsert rerun: %v", err)
		}
	}

	pools2, err := s.BehaviorPoolsSince(ctx, time.Now().UTC().AddDate(0, 0, -30))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	pools2 = filterBuckets(pools2, []string{"MID_GEOA", "LOW_GEOB"})
	if len(pools2) != 2 {
		t.Fatalf("got %d stored pools, want 2", len(pools2))
	}
	for _, p := range pools2 {
		if p.Metrics["reward_completions"] == 0 && p.Bucket != "LOW_GEOB" {
			t.Fatalf("pool %s lost its metrics", p.Bucket)
		}
		// The invariant that matters most: the stored row cannot point at
		// anyone. There is no column for it, but assert the metric sums
		// still include ghost mass, proving noise is in the aggregate.
		if p.Ghosts < 3 {
			t.Fatalf("pool %s has too few ghosts: %d", p.Bucket, p.Ghosts)
		}
	}
}

// filterBuckets keeps only pools whose bucket is in the wanted list; the
// shared test DB means unrelated tests can form their own legitimate pools.
func filterBuckets(pools []pooling.Pool, want []string) []pooling.Pool {
	keep := map[string]bool{}
	for _, w := range want {
		keep[w] = true
	}
	out := pools[:0]
	for _, p := range pools {
		if keep[p.Bucket] {
			out = append(out, p)
		}
	}
	return out
}
