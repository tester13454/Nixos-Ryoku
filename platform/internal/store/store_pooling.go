package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mst/charplatform/internal/pooling"
)

// PoolObservations builds one de-identified observation per active user
// over the window. The rows carry ONLY coarse features: device class
// bucketed from attestation hardware concurrency, the geo tier, and
// weekly activity sums. No identifier, email, IP-derived value, or
// account id is included — the returned data is exactly what pooling may
// aggregate, and nothing the pool could later be traced through.
func (s *Store) PoolObservations(ctx context.Context, since time.Time, secret []byte) ([]pooling.Observation, error) {
	rows, err := s.pool.Query(ctx, `
SELECT u.geo_tier,
       COALESCE(a.hw_concurrency, 0),
       COALESCE(SUM(du.turns_used), 0),
       (SELECT COUNT(*) FROM ad_rewards r
         WHERE r.user_id = u.id AND r.created_at >= $1),
       COUNT(du.day),
       COALESCE(lv.claims, 0),
       COALESCE(lv.completed, 0),
       COALESCE(lv.fast_landings, 0),
       COALESCE(t.burns, 0)
FROM users u
LEFT JOIN daily_usage du ON du.user_id = u.id AND du.day >= $1
LEFT JOIN LATERAL (
    SELECT l.hw_concurrency FROM onboarding_attestation_logs l
    WHERE l.user_id = u.id ORDER BY l.created_at DESC LIMIT 1
) a ON true
LEFT JOIN LATERAL (
    SELECT COUNT(*) AS claims,
           COUNT(*) FILTER (WHERE completed_at IS NOT NULL) AS completed,
           COUNT(*) FILTER (WHERE lv_landed_at IS NOT NULL
             AND lv_landed_at - created_at < interval '15 seconds') AS fast_landings
    FROM linkvertise_sessions s WHERE s.user_id = u.id AND s.created_at >= $1
) lv ON true
LEFT JOIN LATERAL (
    SELECT COUNT(*) FILTER (WHERE outcome = 'burned') AS burns
    FROM user_claim_telemetry t WHERE t.user_id = u.id AND t.created_at >= $1
) t ON true
WHERE u.created_at <= now()
GROUP BY u.id, u.geo_tier, a.hw_concurrency, lv.claims, lv.completed, lv.fast_landings, t.burns`, since)
	if err != nil {
		return nil, fmt.Errorf("pool observations: %w", err)
	}
	defer rows.Close()

	var obs []pooling.Observation
	for rows.Next() {
		var geoTier string
		var hwConcurrency, turns, rewards, activeDays int
		var lvClaims, lvCompleted, fastLandings, burns int
		if err := rows.Scan(&geoTier, &hwConcurrency, &turns, &rewards, &activeDays,
			&lvClaims, &lvCompleted, &fastLandings, &burns); err != nil {
			return nil, fmt.Errorf("pool observations scan: %w", err)
		}
		deviceClass := deviceClass(hwConcurrency)
		obs = append(obs, pooling.Observation{
			// ClusterKey is a keyed hash of coarse traits only; the secret
			// prevents regenerating the vocabulary offline.
			ClusterKey: pooling.DeriveClusterKey(string(secret), deviceClass, "any", geoTier),
			Bucket:     fmt.Sprintf("%s_GEO%s", deviceClass, geoTier),
			Metrics: map[string]float64{
				"active_days":        float64(activeDays),
				"turns":              float64(turns),
				"reward_completions": float64(rewards),
				// Claim-flow aggregates: cluster-level farm fingerprints.
				// Sums like every other metric, so fuzzing, K-anonymity
				// and idempotent merges apply unchanged.
				"claim_sessions":  float64(lvClaims),
				"claim_completed": float64(lvCompleted),
				"fast_landings":   float64(fastLandings),
				"claim_burns":     float64(burns),
			},
		})
	}
	return obs, rows.Err()
}

// deviceClass buckets hardware concurrency into coarse classes. Zero
// concurrency (no attestation on record) reads as UNKNOWN.
func deviceClass(hwConcurrency int) string {
	switch {
	case hwConcurrency <= 0:
		return "UNKNOWN"
	case hwConcurrency <= 4:
		return "LOW"
	case hwConcurrency <= 8:
		return "MID"
	default:
		return "HIGH"
	}
}

// UpsertBehaviorPool merges one weekly pool into behavior_pools. Merges are
// additive on metrics and take the max of k/ghosts, so a re-run of the job
// for an already-written window converges instead of double-counting: the
// pools are deterministic per (cluster, window), so a re-run produces the
// same numbers and the upsert is idempotent.
func (s *Store) UpsertBehaviorPool(ctx context.Context, p pooling.Pool) error {
	metrics, err := json.Marshal(p.Metrics)
	if err != nil {
		return err
	}
	window, err := time.Parse("2006-01-02", p.Window)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO behavior_pools (cluster_key, bucket, window_start, k, ghosts, metrics)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (cluster_key, window_start) DO UPDATE SET
    bucket   = EXCLUDED.bucket,
    k        = GREATEST(behavior_pools.k, EXCLUDED.k),
    ghosts   = GREATEST(behavior_pools.ghosts, EXCLUDED.ghosts),
    metrics  = EXCLUDED.metrics,
    updated_at = now()`,
		p.ClusterKey, p.Bucket, window, p.K, p.Ghosts, metrics)
	return err
}

// BehaviorPoolsSince returns pools from the given window onward. Read side
// only; there is intentionally no query that could join pools to accounts,
// because no such key exists.
func (s *Store) BehaviorPoolsSince(ctx context.Context, since time.Time) ([]pooling.Pool, error) {
	rows, err := s.pool.Query(ctx, `
SELECT cluster_key, bucket, window_start, k, ghosts, metrics
FROM behavior_pools WHERE window_start >= $1 ORDER BY window_start, cluster_key`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var pools []pooling.Pool
	for rows.Next() {
		var p pooling.Pool
		var window time.Time
		var metricsRaw []byte
		if err := rows.Scan(&p.ClusterKey, &p.Bucket, &window, &p.K, &p.Ghosts, &metricsRaw); err != nil {
			return nil, err
		}
		p.Window = window.Format("2006-01-02")
		if err := json.Unmarshal(metricsRaw, &p.Metrics); err != nil {
			return nil, err
		}
		pools = append(pools, p)
	}
	return pools, rows.Err()
}
