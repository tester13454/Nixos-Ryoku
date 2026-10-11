package pooling

import (
	"context"
	"log/slog"
	"time"
)

// ObservationSource is the narrow surface the job needs from the store.
// Defined here (rather than importing store) so the dependency stays
// one-way: store imports pooling for the Pool type, never the reverse.
type ObservationSource interface {
	PoolObservations(ctx context.Context, since time.Time, secret []byte) ([]Observation, error)
	UpsertBehaviorPool(ctx context.Context, p Pool) error
}

// Interval is how often the job recomputes pools. Pools are weekly
// windows, but running daily is deliberate: upserts are idempotent
// (deterministic pools per window), so a crash or restart mid-week
// converges instead of losing six days of updates.
const Interval = 24 * time.Hour

// Lookback feeds one full week of observations into every run regardless
// of the calendar, so a pool is complete even when the week rolled over
// between runs.
const Lookback = 7 * 24 * time.Hour

// Run drives the weekly pooling loop until ctx is cancelled. It runs once
// immediately (startup recomputation, idempotent) and then on Interval.
// Every failure is logged and swallowed: pooling is analytics, and an
// analytics job must never take the service down.
func Run(ctx context.Context, src ObservationSource, secret []byte, log *slog.Logger) {
	run := func() {
		since := time.Now().UTC().Add(-Lookback)
		obs, err := src.PoolObservations(ctx, since, secret)
		if err != nil {
			log.Warn("pooling: observation query failed", "error", err)
			return
		}
		pools := BuildPools(obs, time.Now())
		written := 0
		for _, p := range pools {
			if !ValidClusterKey(p.ClusterKey) {
				// Defensive: a cluster key that is not a keyed hash of
				// coarse traits must never reach the pool table.
				log.Warn("pooling: invalid cluster key rejected", "cluster_key", p.ClusterKey)
				continue
			}
			if err := src.UpsertBehaviorPool(ctx, p); err != nil {
				log.Warn("pooling: upsert failed", "cluster_key", p.ClusterKey, "error", err)
				continue
			}
			written++
		}
		// Clusters below MinK are dropped inside BuildPools; obs[0].ClusterKey
		// derivation failures surface as invalid keys above.
		log.Info("pooling: window processed",
			"observations", len(obs), "pools_written", written,
			"clusters_below_threshold", len(obs)-sumK(pools))
	}

	run()
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}

func sumK(pools []Pool) int {
	n := 0
	for _, p := range pools {
		n += p.K
	}
	return n
}
