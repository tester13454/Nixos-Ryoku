package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mst/charplatform/internal/domain"
)

// Operator tooling: reviewer/admin support actions. Every mutating
// call here is invoked from a reason-required, throttled, reviewer-
// or admin-gated route that writes its own enforcement_log audit
// row — there is no silent operator path by construction.

// ValidRoles are the account operator tiers. 'user' is everyone;
// 'reviewer' decides appeals and holds; 'admin' additionally moves
// money, roles, and kill-switches.
func ValidRole(role string) bool {
	switch role {
	case "user", "reviewer", "admin":
		return true
	default:
		return false
	}
}

// SetRole changes an account's operator tier. Callers enforce the
// bootstrap rule (first admin) and the last-admin guard.
func (s *Store) SetRole(ctx context.Context, userID, role string) error {
	if !ValidRole(role) {
		return fmt.Errorf("unknown role %q", role)
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET role = $2 WHERE id = $1`, userID, role); err != nil {
		return fmt.Errorf("set role: %w", err)
	}
	return nil
}

// CountAdmins reports how many admins exist (last-admin guard).
func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count admins: %w", err)
	}
	return n, nil
}

// SetTestTag flips operator test immunity. Test accounts keep every
// visible ban label but refuse the irreversible act — the safe way
// to drill enforcement without touching real accounts.
func (s *Store) SetTestTag(ctx context.Context, userID string, isTest bool) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET is_test = $2 WHERE id = $1`, userID, isTest); err != nil {
		return fmt.Errorf("set test tag: %w", err)
	}
	return nil
}

// GrantEntitlement bestows a premium feature without a coin debit
// (support compensation, test grants). Same upsert shape as a
// purchase, minus the money movement; the audit row lives with the
// caller, not here.
func (s *Store) GrantEntitlement(ctx context.Context, userID, feature string, ttl time.Duration, meta string) (*Entitlement, error) {
	var granted time.Time
	var expires *time.Time
	if ttl > 0 {
		if err := s.pool.QueryRow(ctx, `
INSERT INTO user_entitlements (user_id, feature, granted_at, expires_at, meta)
VALUES ($1, $2, now(),
        GREATEST(coalesce((SELECT expires_at FROM user_entitlements
                            WHERE user_id = $1 AND feature = $2), now()), now())
          + make_interval(secs => $3),
        $4::jsonb)
ON CONFLICT (user_id, feature) DO UPDATE SET
    expires_at = GREATEST(coalesce(user_entitlements.expires_at, now()), now())
      + make_interval(secs => $3),
    meta = $4::jsonb, granted_at = now()
RETURNING granted_at, expires_at`,
			userID, feature, ttl.Seconds(), meta).Scan(&granted, &expires); err != nil {
			return nil, fmt.Errorf("grant entitlement: %w", err)
		}
	} else {
		if err := s.pool.QueryRow(ctx, `
INSERT INTO user_entitlements (user_id, feature, granted_at, meta)
VALUES ($1, $2, now(), $3::jsonb)
ON CONFLICT (user_id, feature) DO UPDATE SET meta = $3::jsonb, granted_at = now()
RETURNING granted_at, NULL::timestamptz`,
			userID, feature, meta).Scan(&granted, &expires); err != nil {
			return nil, fmt.Errorf("grant entitlement: %w", err)
		}
	}
	return &Entitlement{Feature: feature, GrantedAt: granted, ExpiresAt: expires, Meta: meta}, nil
}

// UserByName looks up an account by display name (portal search).
// Display names are not unique: the newest match wins, and the
// portal shows the email so the operator confirms identity.
func (s *Store) UserByName(ctx context.Context, name string) (*domain.User, error) {
	var u domain.User
	row := s.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM users WHERE display_name = $1
		  ORDER BY created_at DESC LIMIT 1`, name,
	)
	if err := scanUser(row, &u); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("user by name: %w", err)
	}
	return &u, nil
}

// EnforcementEntry is one audit row for the portal account view.
type EnforcementEntry struct {
	Action  string `json:"action"`
	Reasons string `json:"reasons"`
	Created string `json:"created"`
}

// RecentEnforcement lists an account's latest audit rows, newest first.
func (s *Store) RecentEnforcement(ctx context.Context, userID string, limit int) ([]EnforcementEntry, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
SELECT action, COALESCE(reasons::text,'{}'), created_at::text
  FROM enforcement_log WHERE user_id = $1
 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("recent enforcement: %w", err)
	}
	defer rows.Close()
	var out []EnforcementEntry
	for rows.Next() {
		var e EnforcementEntry
		if err := rows.Scan(&e.Action, &e.Reasons, &e.Created); err != nil {
			return nil, fmt.Errorf("enforcement scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PendingQuarantine is one device row awaiting a verdict.
type PendingQuarantine struct {
	ID         int64
	UserID     string
	Email      string
	DeviceHash string
	SubnetHash string
	Country    string
	UserAgent  string
	Created    string
}

// PendingQuarantines lists device rows still awaiting a verdict,
// newest first. The worker resolves these automatically; the portal
// override exists for stuck or disputed devices.
func (s *Store) PendingQuarantines(ctx context.Context, limit int) ([]PendingQuarantine, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
SELECT q.id, q.user_id::text, COALESCE(u.email,''), q.device_hash,
       q.subnet_hash, COALESCE(q.country,''), COALESCE(q.user_agent,''),
       q.created_at::text
  FROM device_quarantine q LEFT JOIN users u ON u.id = q.user_id
 WHERE q.status = 'pending'
 ORDER BY q.created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("pending quarantines: %w", err)
	}
	defer rows.Close()
	var out []PendingQuarantine
	for rows.Next() {
		var q PendingQuarantine
		if err := rows.Scan(&q.ID, &q.UserID, &q.Email, &q.DeviceHash,
			&q.SubnetHash, &q.Country, &q.UserAgent, &q.Created); err != nil {
			return nil, fmt.Errorf("quarantine scan: %w", err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// OpenWaveInfo is one unexecuted wave for the ops monitor.
type OpenWaveInfo struct {
	ID        string
	OpenedAt  string
	FiresAt   string
	CaseCount int
}

// OpenWaves lists unexecuted waves with scheduled-case counts.
func (s *Store) OpenWaves(ctx context.Context) ([]OpenWaveInfo, error) {
	rows, err := s.pool.Query(ctx, `
SELECT w.id::text, w.opened_at::text, w.fires_at::text,
       (SELECT COUNT(*) FROM enforcement_cases c WHERE c.status = 'scheduled')
  FROM enforcement_waves w WHERE w.status = 'open'
 ORDER BY w.fires_at`)
	if err != nil {
		return nil, fmt.Errorf("open waves: %w", err)
	}
	defer rows.Close()
	var out []OpenWaveInfo
	for rows.Next() {
		var w OpenWaveInfo
		if err := rows.Scan(&w.ID, &w.OpenedAt, &w.FiresAt, &w.CaseCount); err != nil {
			return nil, fmt.Errorf("wave scan: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// CancelWave stops an open wave before it executes. Executed waves
// are history and cannot be cancelled — reversals go per-account
// through appeals.
func (s *Store) CancelWave(ctx context.Context, waveID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE enforcement_waves SET status = 'cancelled'
		  WHERE id = $1 AND status = 'open'`, waveID)
	if err != nil {
		return fmt.Errorf("cancel wave: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeadLetter is one parked mail row for the ops monitor.
type DeadLetter struct {
	ID        string
	ToEmail   string
	Template  string
	Subject   string
	Attempts  int
	LastError string
	Created   string
}

// DeadLetters lists failed or long-queued mail, newest first.
func (s *Store) DeadLetters(ctx context.Context, limit int) ([]DeadLetter, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
SELECT id::text, to_email, template, subject, attempts, last_error, created_at::text
  FROM mail_outbox WHERE status IN ('failed','queued','retry')
 ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("dead letters: %w", err)
	}
	defer rows.Close()
	var out []DeadLetter
	for rows.Next() {
		var m DeadLetter
		if err := rows.Scan(&m.ID, &m.ToEmail, &m.Template, &m.Subject,
			&m.Attempts, &m.LastError, &m.Created); err != nil {
			return nil, fmt.Errorf("mail scan: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RequeueMail resets a parked row for redelivery.
func (s *Store) RequeueMail(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE mail_outbox SET status = 'queued', attempts = 0,
		 next_retry_at = now(), last_error = ''
		  WHERE id = $1 AND status IN ('failed','queued','retry')`, id)
	if err != nil {
		return fmt.Errorf("requeue mail: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
