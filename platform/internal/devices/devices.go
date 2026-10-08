// Package devices is the anti-abuse device store.
//
// Separate pool against a separate database, same reasoning as the training
// store: fingerprints must not live alongside the accounts they describe.
// The only cross-database relationship is deliberate and one-directional:
// the account side stores opaque hashes; this side maps hashes to ban
// state. Nothing here references an account id, email, or any join key.
package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a lookup matches no row.
var ErrNotFound = errors.New("not found")

// Store is the device-fingerprint store.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the devices database and verifies reachability.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse devices db url: %w", err)
	}
	cfg.MaxConnLifetime = 30 * 60 * 1e9
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect devices db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping devices db: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

// Schema is the devices store's own DDL. No foreign keys here and none may
// be added: user_id is an opaque string, never a reference.
const Schema = `
CREATE TABLE IF NOT EXISTS device_fingerprints (
    user_id     TEXT NOT NULL,
    stable_hash VARCHAR(64) NOT NULL,
    full_json   JSONB NOT NULL DEFAULT '{}',
    first_seen  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, stable_hash)
);
CREATE INDEX IF NOT EXISTS idx_device_fp_hash ON device_fingerprints(stable_hash);

CREATE TABLE IF NOT EXISTS banned_devices (
    device_hash VARCHAR(64) PRIMARY KEY,
    reason      TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS banned_ips (
    ip_hash VARCHAR(64) PRIMARY KEY,
    reason  TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
`

// Migrate applies the schema.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("devices migrate: %w", err)
	}
	return nil
}

// RecordFingerprint upserts one (user, device) observation.
func (s *Store) RecordFingerprint(ctx context.Context, userID, stableHash string, full map[string]any) error {
	raw, err := json.Marshal(full)
	if err != nil {
		return fmt.Errorf("fingerprint json: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO device_fingerprints (user_id, stable_hash, full_json)
		 VALUES ($1,$2,$3::jsonb)
		 ON CONFLICT (user_id, stable_hash) DO UPDATE
		   SET full_json = EXCLUDED.full_json, last_seen = now()`,
		userID, stableHash, string(raw))
	if err != nil {
		return fmt.Errorf("record fingerprint: %w", err)
	}
	return nil
}

// DeviceHashesForUser lists every device hash ever seen for an opaque id.
func (s *Store) DeviceHashesForUser(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT stable_hash FROM device_fingerprints WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("device hashes: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("device hash scan: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// IsBannedDevice reports whether a device hash is blacklisted.
func (s *Store) IsBannedDevice(ctx context.Context, deviceHash string) (bool, error) {
	if deviceHash == "" {
		return false, nil
	}
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM banned_devices WHERE device_hash = $1)`, deviceHash).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("banned device lookup: %w", err)
	}
	return exists, nil
}

// BanDevice blacklists a device hash. Idempotent.
func (s *Store) BanDevice(ctx context.Context, deviceHash, reason string) error {
	if deviceHash == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO banned_devices (device_hash, reason) VALUES ($1,$2)
		 ON CONFLICT (device_hash) DO NOTHING`, deviceHash, reason)
	if err != nil {
		return fmt.Errorf("ban device: %w", err)
	}
	return nil
}

// IsBannedIP reports whether an IP hash is blacklisted.
func (s *Store) IsBannedIP(ctx context.Context, ipHash string) (bool, error) {
	if ipHash == "" {
		return false, nil
	}
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM banned_ips WHERE ip_hash = $1)`, ipHash).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("banned ip lookup: %w", err)
	}
	return exists, nil
}

// BanIP blacklists an IP hash. Idempotent.
func (s *Store) BanIP(ctx context.Context, ipHash, reason string) error {
	if ipHash == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO banned_ips (ip_hash, reason) VALUES ($1,$2)
		 ON CONFLICT (ip_hash) DO NOTHING`, ipHash, reason)
	if err != nil {
		return fmt.Errorf("ban ip: %w", err)
	}
	return nil
}
