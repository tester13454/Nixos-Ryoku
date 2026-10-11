package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SetAttestation records an attestation verdict on an account.
func (s *Store) SetAttestation(ctx context.Context, userID string, score int, blocked bool, flagsJSON string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET risk_score = $2, coin_earning_blocked = $3, attestation_flags = $4::jsonb
		  WHERE id = $1`,
		userID, score, blocked, attestationJSON(flagsJSON))
	if err != nil {
		return fmt.Errorf("set attestation: %w", err)
	}
	return nil
}

// SignupVelocity counts accounts sharing an IP hash in the trailing window.
// An empty hash is unattributable (offline tooling without a secret) and
// counts nothing, so unrelated accounts can never pool into a false block.
func (s *Store) SignupVelocity(ctx context.Context, ipHash string, window time.Duration) (int, error) {
	if ipHash == "" {
		return 0, nil
	}
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM users WHERE registration_ip_hash = $1 AND created_at > now() - $2::interval`,
		ipHash, window.String()).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("signup velocity: %w", err)
	}
	return n, nil
}

// CanvasAbuserMatches counts distinct registration IPs sharing a canvas hash
// with accounts that ended up blocked, in the trailing window. Tying the
// match to actual blocked accounts (rather than any repeat sighting) is
// what keeps Tor's uniform fingerprint from auto-flagging every Tor user.
func (s *Store) CanvasAbuserMatches(ctx context.Context, canvasHash string, window time.Duration) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(DISTINCT l.ip_hash) FROM onboarding_attestation_logs l
		   JOIN users u ON u.id = l.user_id
		 WHERE l.canvas_hash = $1 AND l.created_at > now() - $2::interval
		   AND u.coin_earning_blocked`,
		canvasHash, window.String()).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("canvas abuser match: %w", err)
	}
	return n, nil
}

// AttestationIPHashes lists the distinct salted IP hashes an account has
// attested from. Appeal grants unban each: a rotated salt otherwise leaves
// stale bans behind that no single-hash lookup can find.
func (s *Store) AttestationIPHashes(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ip_hash FROM onboarding_attestation_logs
		  WHERE user_id = $1 AND ip_hash <> ''`, userID)
	if err != nil {
		return nil, fmt.Errorf("attestation ip hashes: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("attestation ip hash scan: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// LogAttestation appends one audit row. failedChecks holds the fired probe
// names (e.g. ["ip_velocity","cpu_anomaly"]).
func (s *Store) LogAttestation(ctx context.Context, userID, ipHash string, cpuMs, cores int, canvasHash string, score int, failed []string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO onboarding_attestation_logs
		   (user_id, ip_hash, cpu_time_ms, hw_concurrency, canvas_hash, risk_score, failed_checks)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		userID, ipHash, cpuMs, cores, canvasHash, score, failed)
	if err != nil {
		return fmt.Errorf("log attestation: %w", err)
	}
	return nil
}
