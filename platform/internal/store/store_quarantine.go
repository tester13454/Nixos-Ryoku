package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Quarantine statuses. Pending restricts the session; released and held
// are terminal verdicts. Rows are never deleted: the row is the audit
// trail of what was inspected and decided.
const (
	QuarantinePending  = "pending"
	QuarantineReleased = "released"
	QuarantineHeld     = "held"
)

// QuarantineRow is one inspected login.
type QuarantineRow struct {
	ID               int64
	UserID           string
	SessionTokenHash string
	DeviceHash       string
	SubnetHash       string
	IPHash           string
	UserAgent        string
	TLSJA3           string
	TLSJA4           string
	ASN              int64
	Org              string
	Country          string
	Lat              float64
	Lon              float64
	ASNDatacenter    bool
	ASNProxy         bool
	DeviceBuckets    map[string]string
	Status           string
	Inspector        map[string]any
	CreatedAt        time.Time
	InspectedAt      *time.Time
}

// CreateQuarantine records a pending inspection for a freshly minted
// session. The session itself is ordinary; this row is the restriction
// the auth middleware reads.
func (s *Store) CreateQuarantine(ctx context.Context, userID, sessionTokenHash, deviceHash, subnetHash, ipHash, userAgent, ja3, ja4 string, buckets map[string]string) error {
	raw, err := json.Marshal(buckets)
	if err != nil {
		return fmt.Errorf("quarantine buckets: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO device_quarantine
  (user_id, session_token_hash, device_hash, subnet_hash, ip_hash, user_agent, tls_ja3, tls_ja4, device_buckets)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)
ON CONFLICT (session_token_hash) DO NOTHING`,
		userID, sessionTokenHash, deviceHash, subnetHash, ipHash, userAgent, ja3, ja4, string(raw))
	if err != nil {
		return fmt.Errorf("create quarantine: %w", err)
	}
	return nil
}

// SessionQuarantined reports whether a session token hash carries a live
// pending inspection. This is the single read the auth middleware makes:
// present-and-pending restricts, anything else passes through.
func (s *Store) SessionQuarantined(ctx context.Context, sessionTokenHash string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
SELECT EXISTS(SELECT 1 FROM device_quarantine
 WHERE session_token_hash = $1 AND status = $2)`,
		sessionTokenHash, QuarantinePending).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("session quarantine lookup: %w", err)
	}
	return exists, nil
}

// SeenSubnet reports whether a subnet hash appears in the account's
// recent quarantine history. Released rows count: a device that passed
// inspection becomes known territory, which is the whole point of
// releasing instead of deleting.
func (s *Store) SeenSubnet(ctx context.Context, userID, subnetHash string, since time.Time) (bool, error) {
	if subnetHash == "" {
		return false, nil
	}
	var exists bool
	err := s.pool.QueryRow(ctx, `
SELECT EXISTS(SELECT 1 FROM device_quarantine
 WHERE user_id = $1 AND subnet_hash = $2 AND created_at >= $3)`,
		userID, subnetHash, since).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("seen subnet: %w", err)
	}
	return exists, nil
}

// SubnetAccountVelocity counts distinct accounts quarantined from one
// subnet hash in the window. A proxy-farming handoff funnel shows up
// here: many accounts, one egress.
func (s *Store) SubnetAccountVelocity(ctx context.Context, subnetHash string, since time.Time) (int, error) {
	if subnetHash == "" {
		return 0, nil
	}
	var n int
	err := s.pool.QueryRow(ctx, `
SELECT COUNT(DISTINCT user_id) FROM device_quarantine
 WHERE subnet_hash = $1 AND created_at >= $2`, subnetHash, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("subnet velocity: %w", err)
	}
	return n, nil
}

// DueQuarantines lists pending inspections oldest first, bounded for one
// worker pass. The status guard makes re-runs converge: a row leaves
// this listing the moment it is resolved.
func (s *Store) DueQuarantines(ctx context.Context, limit int) ([]QuarantineRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, user_id::text, session_token_hash, device_hash, subnet_hash,
       ip_hash, user_agent, tls_ja3, tls_ja4, asn, org, country, lat, lon,
       asn_datacenter, asn_proxy,
       device_buckets, status, inspector, created_at, inspected_at
  FROM device_quarantine WHERE status = $1
 ORDER BY created_at LIMIT $2`, QuarantinePending, limit)
	if err != nil {
		return nil, fmt.Errorf("due quarantines: %w", err)
	}
	defer rows.Close()
	var out []QuarantineRow
	for rows.Next() {
		var q QuarantineRow
		var bucketsRaw, inspectorRaw []byte
		if err := rows.Scan(&q.ID, &q.UserID, &q.SessionTokenHash, &q.DeviceHash,
			&q.SubnetHash, &q.IPHash, &q.UserAgent, &q.TLSJA3, &q.TLSJA4,
			&q.ASN, &q.Org, &q.Country, &q.Lat, &q.Lon,
			&q.ASNDatacenter, &q.ASNProxy,
			&bucketsRaw, &q.Status,
			&inspectorRaw, &q.CreatedAt, &q.InspectedAt); err != nil {
			return nil, fmt.Errorf("quarantine scan: %w", err)
		}
		q.DeviceBuckets = map[string]string{}
		if err := json.Unmarshal(bucketsRaw, &q.DeviceBuckets); err != nil {
			return nil, fmt.Errorf("quarantine buckets scan: %w", err)
		}
		q.Inspector = map[string]any{}
		if err := json.Unmarshal(inspectorRaw, &q.Inspector); err != nil {
			return nil, fmt.Errorf("quarantine inspector scan: %w", err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// ResolveQuarantine writes a terminal verdict exactly once, with the
// inspector's evidence attached. A resolved-then-retried row is a miss,
// so two workers cannot double-release or double-hold.
func (s *Store) ResolveQuarantine(ctx context.Context, id int64, status string, inspector map[string]any) error {
	if status != QuarantineReleased && status != QuarantineHeld {
		return fmt.Errorf("quarantine status must be released or held")
	}
	raw, err := json.Marshal(inspector)
	if err != nil {
		return fmt.Errorf("quarantine inspector: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE device_quarantine
   SET status = $2, inspector = $3, inspected_at = now()
 WHERE id = $1 AND status = $4`, id, status, string(raw), QuarantinePending)
	if err != nil {
		return fmt.Errorf("resolve quarantine: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SeenJA4 reports whether a JA4 fingerprint appears in the account's
// recent quarantine history, excluding the row under inspection (which
// trivially matches itself). Same-browser upgrades keep one JA4 for
// months; a novel JA4 alongside a device delta is handoff-shaped.
// Empty fingerprints never match: absent data abstains.
func (s *Store) SeenJA4(ctx context.Context, userID, ja4 string, excludeID int64, since time.Time) (bool, error) {
	if ja4 == "" {
		return false, nil
	}
	var exists bool
	err := s.pool.QueryRow(ctx, `
SELECT EXISTS(SELECT 1 FROM device_quarantine
 WHERE user_id = $1 AND tls_ja4 = $2 AND id <> $3 AND created_at >= $4)`,
		userID, ja4, excludeID, since).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("seen ja4: %w", err)
	}
	return exists, nil
}

// UpdateQuarantineGeo attaches resolved network identity to a pending
// row. Separate from creation so logins without a provider skip it with
// no branching at the insert: zeroes mean unknown downstream.
func (s *Store) UpdateQuarantineGeo(ctx context.Context, sessionTokenHash string, asn int64, org, country string, lat, lon float64, datacenter, proxy bool) error {
	_, err := s.pool.Exec(ctx, `
UPDATE device_quarantine
   SET asn = $2, org = $3, country = $4, lat = $5, lon = $6,
       asn_datacenter = $7, asn_proxy = $8
 WHERE session_token_hash = $1 AND status = $9`,
		sessionTokenHash, asn, org, country, lat, lon, datacenter, proxy, QuarantinePending)
	if err != nil {
		return fmt.Errorf("quarantine geo: %w", err)
	}
	return nil
}

// ReleasedGeo is one located, inspected-clean login.
type ReleasedGeo struct {
	Lat       float64
	Lon       float64
	CreatedAt time.Time
}

// LatestReleasedGeo returns the account's newest released coordinates:
// the "where was this account last, verified" anchor that incoming
// logins are measured against. Second return is false when no located
// release exists, and velocity math must abstain.
func (s *Store) LatestReleasedGeo(ctx context.Context, userID string) (ReleasedGeo, bool, error) {
	var g ReleasedGeo
	err := s.pool.QueryRow(ctx, `
SELECT lat, lon, created_at FROM device_quarantine
 WHERE user_id = $1 AND status = $2 AND NOT (lat = 0 AND lon = 0)
 ORDER BY created_at DESC LIMIT 1`, userID, QuarantineReleased).Scan(&g.Lat, &g.Lon, &g.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return ReleasedGeo{}, false, nil
		}
		return ReleasedGeo{}, false, fmt.Errorf("latest released geo: %w", err)
	}
	return g, true, nil
}

// LatestQuarantineStatus reports the account's newest inspection state
// for the status endpoint. No row (or a resolved one) reads clear.
func (s *Store) LatestQuarantineStatus(ctx context.Context, userID string) (string, error) {
	var status string
	err := s.pool.QueryRow(ctx, `
SELECT status FROM device_quarantine
 WHERE user_id = $1 ORDER BY created_at DESC LIMIT 1`, userID).Scan(&status)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", nil
		}
		return "", fmt.Errorf("latest quarantine: %w", err)
	}
	return status, nil
}

// FlaggedOrSuspendedCount counts accounts in a set that are already
// flagged in the window or currently suspended. The graph tier uses it
// to tell a shared campus hash (many clean accounts) from a farm
// (several already-bad accounts on one device).
func (s *Store) FlaggedOrSuspendedCount(ctx context.Context, userIDs []string, since time.Time) (int, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	var n int
	err := s.pool.QueryRow(ctx, `
SELECT COUNT(*) FROM (
  SELECT user_id FROM abuse_flags WHERE user_id = ANY($1::uuid[]) AND observed_at >= $2
  UNION
  SELECT id AS user_id FROM users WHERE id = ANY($1::uuid[]) AND suspended
) t`, userIDs, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("flagged or suspended count: %w", err)
	}
	return n, nil
}
