package store

import (
	"context"
	"fmt"
	"time"
)

// Claim telemetry outcomes. Every claim decision point writes one row so a
// rigid farming cadence -- including its failures -- is visible to SQL.
// Failures previously went to stdout alone, which made burn-heavy scripts
// indistinguishable from quiet accounts.
const (
	ClaimStarted    = "started"
	ClaimLanded     = "landed"
	ClaimChallenged = "challenged"
	ClaimCompleted  = "completed"
	ClaimRejected   = "rejected"
	ClaimBurned     = "burned"
	ClaimExpired    = "expired"
)

// ClaimFlows using the telemetry table.
const (
	ClaimFlowLinkvertise = "linkvertise"
	ClaimFlowCheckpoint  = "checkpoint"
	ClaimFlowAd          = "ad"
	ClaimFlowStreak      = "streak"
	ClaimFlowShare       = "share"
	ClaimFlowPurchase    = "purchase"
)

// ClaimTelemetryTTL is how long attempt rows are kept. The ledger keeps the
// 7-year financial ground truth; this table is the 90-day detection
// window, and the sweep below enforces that.
const ClaimTelemetryTTL = 90 * 24 * time.Hour

// RecordClaimEvent appends one claim-attempt row. Never fails a claim:
// telemetry must not take down earning, so callers log and continue.
func (s *Store) RecordClaimEvent(ctx context.Context, userID, flow, outcome, reason, ipHash, sessionRef string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO user_claim_telemetry (user_id, flow, outcome, reason, ip_hash, session_ref)
		 VALUES ($1,$2,$3,$4,$5,$6)`,
		userID, flow, outcome, reason, ipHash, sessionRef)
	if err != nil {
		return fmt.Errorf("record claim event: %w", err)
	}
	return nil
}

// ClaimTimes returns an account's successful-claim timestamps since the
// cutoff, oldest first, for cadence scoring. Telemetry completions carry
// the attempt history; the ledger backfills successes that predate
// telemetry or bypassed it, so a fresh table still scores long windows.
func (s *Store) ClaimTimes(ctx context.Context, userID string, since time.Time) ([]time.Time, error) {
	rows, err := s.pool.Query(ctx, `
SELECT created_at FROM user_claim_telemetry
 WHERE user_id = $1 AND outcome = $2 AND created_at >= $3
UNION ALL
SELECT created_at FROM coin_ledger
 WHERE user_id = $1 AND created_at >= $3
   AND reason IN ('ad_reward','streak_bonus','share_bonus')
ORDER BY 1`, userID, ClaimCompleted, since)
	if err != nil {
		return nil, fmt.Errorf("claim times: %w", err)
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, fmt.Errorf("claim time scan: %w", err)
		}
		out = append(out, t.UTC())
	}
	return out, rows.Err()
}

// ClaimUsersSince lists accounts with any telemetry event in the window.
// The macro scorer's candidate set: bounded by the index, never a full
// user-table scan.
func (s *Store) ClaimUsersSince(ctx context.Context, since time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT user_id::text FROM user_claim_telemetry
 WHERE created_at >= $1 LIMIT 5000`, since)
	if err != nil {
		return nil, fmt.Errorf("claim users: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("claim user scan: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ClaimOutcomeCounts reports completed vs burned vs rejected attempts per
// account in the window, for burn-rate and retry-abuse features.
func (s *Store) ClaimOutcomeCounts(ctx context.Context, userID string, since time.Time) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `
SELECT outcome, COUNT(*) FROM user_claim_telemetry
 WHERE user_id = $1 AND created_at >= $2
 GROUP BY outcome`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("claim outcome counts: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var outcome string
		var n int
		if err := rows.Scan(&outcome, &n); err != nil {
			return nil, fmt.Errorf("claim outcome scan: %w", err)
		}
		out[outcome] = n
	}
	return out, rows.Err()
}

// ClaimReasonCount counts telemetry rows whose reason starts with prefix,
// for server-computed abuse probes (e.g. "burn:", "reject:premature").
func (s *Store) ClaimReasonCount(ctx context.Context, userID string, since time.Time, prefix string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM user_claim_telemetry
		  WHERE user_id = $1 AND created_at >= $2 AND reason LIKE $3`,
		userID, since, prefix+"%").Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("claim reason count: %w", err)
	}
	return n, nil
}

// SweepClaimTelemetry deletes attempt rows older than the TTL. Called by
// the background jobs, never on the request path.
func (s *Store) SweepClaimTelemetry(ctx context.Context, ttl time.Duration) (int64, error) {
	if ttl <= 0 {
		ttl = ClaimTelemetryTTL
	}
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM user_claim_telemetry WHERE created_at < now() - $1::interval`,
		ttl.String())
	if err != nil {
		return 0, fmt.Errorf("sweep claim telemetry: %w", err)
	}
	return tag.RowsAffected(), nil
}
