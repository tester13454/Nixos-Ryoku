// Package review is the human-review copy store for automated bans.
//
// Separate pool against a separate database, same isolation rationale as
// the devices and training stores: review snapshots must not live
// alongside the accounts they describe, or any read of a snapshot row can
// reach the join that identifies it. The only cross-database relationship
// is deliberate and one-directional: the snapshot carries an opaque copy
// of the account's review-relevant detail (contact, tier, strikes, flag
// evidence hashes), labeled with its source, so a reviewer can decide
// without touching the live account database.
//
// Nothing here references an account id as a foreign key, and nothing
// here can suspend, unban, or move coins: this store is a read-mostly
// receipt drawer. Enforcement writes copies; reviewers read them and
// record verdicts; the verdicts are executed back in the account database
// through the appeal lifecycle, never from here.
package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Labels for snapshot provenance. Only the wave executor writes
// automatic_wave_ban; the legacy immediate lane writes immediate_ban so
// a reviewer can tell which pipeline acted.
const (
	LabelWaveBan      = "automatic_wave_ban"
	LabelImmediateBan = "immediate_ban"
	// LabelQuarantineHold marks review copies written for failed device
	// inspections that the operator escalated by hand. The wave path
	// keeps automatic_wave_ban: the label names the pipeline that acted.
	LabelQuarantineHold = "quarantine_hold"
	// LabelAgeHold marks review copies written when an escalated
	// underage hold is placed. The reviewer verdict (release or ban)
	// lands on these rows; the label names the hold, not a ban.
	LabelAgeHold = "age_hold"
)

// Statuses for a review copy's human verdict.
const (
	StatusOpen     = "open"
	StatusUpheld   = "upheld"
	StatusReversed = "reversed"
)

// ErrNotFound is returned when a lookup matches no row.
var ErrNotFound = errors.New("not found")

// Store is the review-copy store.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the review database and verifies reachability.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse review db url: %w", err)
	}
	cfg.MaxConnLifetime = 30 * 60 * 1e9
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect review db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping review db: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

// Schema is the review store's own DDL. No foreign keys here and none may
// be added: user_id is an opaque string, never a reference.
const Schema = `
CREATE TABLE IF NOT EXISTS review_bans (
    id            UUID PRIMARY KEY,
    user_id       TEXT NOT NULL,
    email         TEXT NOT NULL DEFAULT '',
    username      TEXT NOT NULL DEFAULT '',
    display_name  TEXT NOT NULL DEFAULT '',
    tier          TEXT NOT NULL DEFAULT '',
    region        TEXT NOT NULL DEFAULT '',
    coins         BIGINT NOT NULL DEFAULT 0,
    account_created TIMESTAMPTZ,
    risk_score    SMALLINT NOT NULL DEFAULT 0,
    strikes       JSONB NOT NULL DEFAULT '[]',
    flags         JSONB NOT NULL DEFAULT '[]',
    device_hashes TEXT[] NOT NULL DEFAULT '{}',
    wave_id       TEXT NOT NULL DEFAULT '',
    case_id       TEXT NOT NULL DEFAULT '',
    score         INT NOT NULL DEFAULT 0,
    families      TEXT[] NOT NULL DEFAULT '{}',
    label         TEXT NOT NULL DEFAULT 'automatic_wave_ban',
    reason        TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'open',
    reviewer      TEXT NOT NULL DEFAULT '',
    review_reason TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    reviewed_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_review_bans_status ON review_bans(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_review_bans_user ON review_bans(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_review_bans_wave ON review_bans(wave_id, status);
`

// Migrate applies the schema. Safe to call repeatedly.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("review migrate: %w", err)
	}
	return nil
}

// StrikeRef is one strike entry copied for review.
type StrikeRef struct {
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
}

// FlagRef is one flag entry copied for review. Evidence carries opaque
// hashes only, never raw identifiers -- same contract as abuse_flags.
type FlagRef struct {
	Family     string         `json:"family"`
	Kind       string         `json:"kind"`
	Weight     int            `json:"weight"`
	Evidence   map[string]any `json:"evidence"`
	ObservedAt string         `json:"observed_at"`
}

// Snapshot is one automatic ban, copied for human review.
type Snapshot struct {
	UserID         string      `json:"user_id"`
	Email          string      `json:"email"`
	Username       string      `json:"username"`
	DisplayName    string      `json:"display_name"`
	Tier           string      `json:"tier"`
	Region         string      `json:"region"`
	Coins          int64       `json:"coins"`
	AccountCreated *time.Time  `json:"account_created"`
	RiskScore      int         `json:"risk_score"`
	Strikes        []StrikeRef `json:"strikes"`
	Flags          []FlagRef   `json:"flags"`
	DeviceHashes   []string    `json:"device_hashes"`
	WaveID         string      `json:"wave_id"`
	CaseID         string      `json:"case_id"`
	Score          int         `json:"score"`
	Families       []string    `json:"families"`
	Label          string      `json:"label"`
	Reason         string      `json:"reason"`
}

// RecordWaveBan appends one snapshot. Append-only: a review copy is a
// receipt of what the automation saw, and later edits would rewrite the
// record the verdict was based on. Verdicts live in status columns.
func (s *Store) RecordWaveBan(ctx context.Context, id string, snap Snapshot) error {
	strikes, err := json.Marshal(snap.Strikes)
	if err != nil {
		return fmt.Errorf("review strikes: %w", err)
	}
	flagsRaw, err := json.Marshal(snap.Flags)
	if err != nil {
		return fmt.Errorf("review flags: %w", err)
	}
	label := snap.Label
	if label == "" {
		label = LabelWaveBan
	}
	hashes := snap.DeviceHashes
	if hashes == nil {
		hashes = []string{}
	}
	families := snap.Families
	if families == nil {
		families = []string{}
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO review_bans
  (id, user_id, email, username, display_name, tier, region, coins,
   account_created, risk_score, strikes, flags, device_hashes,
   wave_id, case_id, score, families, label, reason)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12::jsonb,$13,$14,$15,$16,$17,$18,$19)
ON CONFLICT (id) DO NOTHING`,
		id, snap.UserID, snap.Email, snap.Username, snap.DisplayName,
		snap.Tier, snap.Region, snap.Coins, snap.AccountCreated, snap.RiskScore,
		string(strikes), string(flagsRaw), hashes,
		snap.WaveID, snap.CaseID, snap.Score, families, label, snap.Reason)
	if err != nil {
		return fmt.Errorf("record review ban: %w", err)
	}
	return nil
}

// ReviewBan is one snapshot plus its human verdict.
type ReviewBan struct {
	ID string `json:"id"`
	Snapshot
	Status       string     `json:"status"`
	Reviewer     string     `json:"reviewer"`
	ReviewReason string     `json:"review_reason"`
	CreatedAt    time.Time  `json:"created_at"`
	ReviewedAt   *time.Time `json:"reviewed_at"`
}

// ListReviewBans returns snapshots by verdict status, newest first.
// Read side for the reviewer surface; there is intentionally no query
// here that can reach back into the account database.
func (s *Store) ListReviewBans(ctx context.Context, status string, limit int) ([]ReviewBan, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, user_id, email, username, display_name, tier, region, coins,
       account_created, risk_score, strikes, flags, device_hashes,
       wave_id, case_id, score, families, label, reason,
       status, reviewer, review_reason, created_at, reviewed_at
  FROM review_bans WHERE status = $1 ORDER BY created_at DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("list review bans: %w", err)
	}
	defer rows.Close()
	var out []ReviewBan
	for rows.Next() {
		var b ReviewBan
		var strikesRaw, flagsRaw []byte
		if err := rows.Scan(&b.ID, &b.UserID, &b.Email, &b.Username, &b.DisplayName,
			&b.Tier, &b.Region, &b.Coins, &b.AccountCreated, &b.RiskScore,
			&strikesRaw, &flagsRaw, &b.DeviceHashes,
			&b.WaveID, &b.CaseID, &b.Score, &b.Families, &b.Label, &b.Reason,
			&b.Status, &b.Reviewer, &b.ReviewReason, &b.CreatedAt, &b.ReviewedAt); err != nil {
			return nil, fmt.Errorf("review ban scan: %w", err)
		}
		if err := json.Unmarshal(strikesRaw, &b.Strikes); err != nil {
			return nil, fmt.Errorf("review strikes scan: %w", err)
		}
		if err := json.Unmarshal(flagsRaw, &b.Flags); err != nil {
			return nil, fmt.Errorf("review flags scan: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpdateReviewStatusByUser records a human verdict on every open copy
// for an account. Appeal grant/deny drives this: the reviewer decides
// the account, and every snapshot of it follows, so no open copy is left
// behind contradicting the verdict.
func (s *Store) UpdateReviewStatusByUser(ctx context.Context, userID, status, reviewer, reason string) error {
	if status != StatusUpheld && status != StatusReversed {
		return fmt.Errorf("review status must be upheld or reversed")
	}
	_, err := s.pool.Exec(ctx, `
UPDATE review_bans
   SET status = $2, reviewer = $3, review_reason = $4, reviewed_at = now()
 WHERE user_id = $1 AND status = $5`, userID, status, reviewer, reason, StatusOpen)
	if err != nil {
		return fmt.Errorf("update review status by user: %w", err)
	}
	return nil
}

// UpdateReviewStatus records a human verdict. One-way per status: an
// open copy moves to upheld or reversed exactly once, so two reviewers
// cannot overwrite each other's verdicts.
func (s *Store) UpdateReviewStatus(ctx context.Context, id, status, reviewer, reason string) error {
	if status != StatusUpheld && status != StatusReversed {
		return fmt.Errorf("review status must be upheld or reversed")
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE review_bans
   SET status = $2, reviewer = $3, review_reason = $4, reviewed_at = now()
 WHERE id = $1 AND status = $5`, id, status, reviewer, reason, StatusOpen)
	if err != nil {
		return fmt.Errorf("update review status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
