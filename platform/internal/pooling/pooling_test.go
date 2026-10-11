package pooling

import (
	"testing"
	"time"
)

func TestBuildPoolsThreshold(t *testing.T) {
	mk := func(n int) []Observation {
		obs := make([]Observation, n)
		for i := range obs {
			obs[i] = Observation{
				ClusterKey: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Bucket:     "MOBILE_EU",
				Metrics:    map[string]float64{"sessions": 1},
			}
		}
		return obs
	}
	if got := BuildPools(mk(MinK-1), time.Now()); len(got) != 0 {
		t.Fatalf("cluster below MinK emitted %d pools, want 0", len(got))
	}
	pools := BuildPools(mk(MinK), time.Now())
	if len(pools) != 1 {
		t.Fatalf("got %d pools, want 1", len(pools))
	}
	p := pools[0]
	if p.K < MinK {
		t.Fatalf("pool K=%d below MinK", p.K)
	}
	if p.Ghosts < 3 || p.Ghosts > 8 {
		t.Fatalf("ghost count %d out of range", p.Ghosts)
	}
	// Ghosts must inflate the aggregate: with every real observation
	// contributing sessions=1 and ghosts fuzzing around the mean, the sum
	// should exceed the raw K sum (up to an unlucky all-down fuzz; the
	// deterministic fuzz is checked exactly below instead).
}

func TestPoolDeterminism(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	obs := make([]Observation, 25)
	for i := range obs {
		obs[i] = Observation{
			ClusterKey: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Bucket:     "DESKTOP_NA",
			Metrics:    map[string]float64{"reward_completions": float64(i % 3)},
		}
	}
	a := BuildPools(obs, now)
	b := BuildPools(obs, now.Add(48*time.Hour)) // same week
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("expected 1 pool each, got %d and %d", len(a), len(b))
	}
	if a[0].Window != b[0].Window || a[0].K != b[0].K || a[0].Ghosts != b[0].Ghosts {
		t.Fatalf("pools diverged across runs in the same week")
	}
	for m := range a[0].Metrics {
		if a[0].Metrics[m] != b[0].Metrics[m] {
			t.Fatalf("metric %s diverged: %v vs %v", m, a[0].Metrics[m], b[0].Metrics[m])
		}
	}
}

func TestGhostsNeverExceedRealMass(t *testing.T) {
	// Ghost mass per metric must stay below the real contribution mass so
	// aggregates remain dominated by real data.
	now := time.Now()
	obs := make([]Observation, 50)
	for i := range obs {
		obs[i] = Observation{
			ClusterKey: DeriveClusterKey("testsecret", "desktop", "windows", "na"),
			Bucket:     "DESKTOP_NA",
			Metrics:    map[string]float64{"sessions": 10},
		}
	}
	pools := BuildPools(obs, now)
	if len(pools) != 1 {
		t.Fatalf("got %d pools", len(pools))
	}
	p := pools[0]
	realMass := 10 * 50.0
	if p.Metrics["sessions"] > realMass*1.3 {
		t.Fatalf("ghost inflation too high: %v vs real mass %v", p.Metrics["sessions"], realMass)
	}
	if p.Metrics["sessions"] < realMass {
		t.Fatalf("pool below real mass: %v", p.Metrics["sessions"])
	}
}

func TestValidClusterKey(t *testing.T) {
	key := DeriveClusterKey("s", "mobile", "android", "eu")
	if !ValidClusterKey(key) {
		t.Fatalf("derived key %q not valid", key)
	}
	if ValidClusterKey("user-1234-account-id") {
		t.Fatal("account-id-shaped key accepted")
	}
	if ValidClusterKey(key + "x") {
		t.Fatal("wrong length accepted")
	}
}
