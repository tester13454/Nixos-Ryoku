package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Premium entitlements: owned/monthly feature access bought with
// coins. The purchase route debits via the guarded adjust path and
// writes the entitlement in the same transaction, so a purchase can
// never half-land.

// Entitlement is one owned feature row.
type Entitlement struct {
	Feature   string     `json:"feature"`
	GrantedAt time.Time  `json:"granted_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Meta      string     `json:"meta"`
}

// HasEntitlement reports whether the account owns the feature and, if
// it is a monthly one, whether it is still live.
func (s *Store) HasEntitlement(ctx context.Context, userID, feature string) (bool, error) {
	var expires *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT expires_at FROM user_entitlements WHERE user_id = $1 AND feature = $2`,
		userID, feature).Scan(&expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("has entitlement: %w", err)
	}
	return expires == nil || expires.After(time.Now()), nil
}

// ListEntitlements returns every entitlement row for the account.
func (s *Store) ListEntitlements(ctx context.Context, userID string) ([]Entitlement, error) {
	rows, err := s.pool.Query(ctx, `
SELECT feature, granted_at, expires_at, meta::text
  FROM user_entitlements WHERE user_id = $1 ORDER BY granted_at`, userID)
	if err != nil {
		return nil, fmt.Errorf("list entitlements: %w", err)
	}
	defer rows.Close()
	out := []Entitlement{}
	for rows.Next() {
		var e Entitlement
		var meta []byte
		var exp *time.Time
		if err := rows.Scan(&e.Feature, &e.GrantedAt, &exp, &meta); err != nil {
			return nil, fmt.Errorf("entitlement scan: %w", err)
		}
		e.ExpiresAt = exp
		e.Meta = string(meta)
		out = append(out, e)
	}
	return out, rows.Err()
}

// PurchaseEntitlement debits price coins and grants the feature
// atomically: the coin debit and the entitlement upsert commit or
// roll back together. Monthly features (ttl > 0) extend from the
// later of now / current expiry, like BYOK.
func (s *Store) PurchaseEntitlement(ctx context.Context, userID, feature string, price int, ttl time.Duration, meta string) (*Entitlement, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("premium tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var balance int64
	if err := tx.QueryRow(ctx,
		`SELECT coins FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&balance); err != nil {
		return nil, fmt.Errorf("premium lock: %w", err)
	}
	if balance < int64(price) {
		return nil, ErrInsufficientCoins
	}
	var newBalance int64
	if err := tx.QueryRow(ctx,
		`UPDATE users SET coins = coins - $2 WHERE id = $1 RETURNING coins`,
		userID, price).Scan(&newBalance); err != nil {
		return nil, fmt.Errorf("premium debit: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier)
		 SELECT $1, $2, $3, $4, 'subscription', geo_tier FROM users WHERE id = $1`,
		userID, -int64(price), newBalance, "premium: "+feature); err != nil {
		return nil, fmt.Errorf("premium ledger: %w", err)
	}

	var granted time.Time
	var expires *time.Time
	if ttl > 0 {
		if err := tx.QueryRow(ctx, `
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
			return nil, fmt.Errorf("premium upsert (monthly): %w", err)
		}
	} else {
		if err := tx.QueryRow(ctx, `
INSERT INTO user_entitlements (user_id, feature, granted_at, meta)
VALUES ($1, $2, now(), $3::jsonb)
ON CONFLICT (user_id, feature) DO UPDATE SET meta = $3::jsonb, granted_at = now()
RETURNING granted_at, NULL::timestamptz`,
			userID, feature, meta).Scan(&granted, &expires); err != nil {
			return nil, fmt.Errorf("premium upsert (owned): %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("premium commit: %w", err)
	}
	return &Entitlement{Feature: feature, GrantedAt: granted, ExpiresAt: expires, Meta: meta}, nil
}

// SetStylePack activates a steering pack. Empty = house default.
// Ownership is the CALLER's check (API layer reads entitlements);
// the store only validates shape and persists.
func (s *Store) SetStylePack(ctx context.Context, userID, packID string) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET style_pack = $2 WHERE id = $1`, userID, packID); err != nil {
		return fmt.Errorf("set style pack: %w", err)
	}
	return nil
}

// StylePack reads the account's active pack id ("" = house default).
func (s *Store) StylePack(ctx context.Context, userID string) (string, error) {
	var v string
	err := s.pool.QueryRow(ctx,
		`SELECT style_pack FROM users WHERE id = $1`, userID).Scan(&v)
	if err != nil {
		return "", fmt.Errorf("read style pack: %w", err)
	}
	return v, nil
}

// BuyPriorityTurns adds metered fast-lane turns (one-time purchase).
func (s *Store) BuyPriorityTurns(ctx context.Context, userID string, turns, price int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("priority tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var balance int64
	if err := tx.QueryRow(ctx,
		`SELECT coins FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&balance); err != nil {
		return fmt.Errorf("priority lock: %w", err)
	}
	if balance < int64(price) {
		return ErrInsufficientCoins
	}
	var nb int64
	if err := tx.QueryRow(ctx,
		`UPDATE users SET coins = coins - $2 WHERE id = $1 RETURNING coins`,
		userID, price).Scan(&nb); err != nil {
		return fmt.Errorf("priority debit: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier)
		 SELECT $1, $2, $3, $4, 'subscription', geo_tier FROM users WHERE id = $1`,
		userID, -int64(price), nb, "premium: priority turns x10"); err != nil {
		return fmt.Errorf("priority ledger: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO priority_turns (user_id, turns, updated_at)
VALUES ($1, $2, now())
ON CONFLICT (user_id) DO UPDATE SET turns = priority_turns.turns + $2, updated_at = now()`,
		userID, turns); err != nil {
		return fmt.Errorf("priority turns: %w", err)
	}
	return tx.Commit(ctx)
}

// ConsumePriorityTurn burns one metered turn. False when none left.
func (s *Store) ConsumePriorityTurn(ctx context.Context, userID string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE priority_turns SET turns = turns - 1, updated_at = now()
		  WHERE user_id = $1 AND turns > 0`, userID)
	if err != nil {
		return false, fmt.Errorf("consume priority turn: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// PriorityTurns reports the metered balance.
func (s *Store) PriorityTurns(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(turns, 0) FROM priority_turns WHERE user_id = $1`, userID).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("priority turns: %w", err)
	}
	return n, nil
}

// BoostCharacter sets a Discover featured-placement window on an
// owned character (renewing extends from the later of now / expiry).
func (s *Store) BoostCharacter(ctx context.Context, userID, characterID string, days int) (*time.Time, error) {
	var until time.Time
	err := s.pool.QueryRow(ctx, `
INSERT INTO character_boosts (character_id, until_ts)
SELECT c.id, GREATEST(cb.last, now()) + make_interval(days => $3)
  FROM characters c
  LEFT JOIN (SELECT character_id, MAX(until_ts) AS last FROM character_boosts GROUP BY character_id) cb
    ON cb.character_id = c.id
 WHERE c.id = $2 AND c.user_id = $1
ON CONFLICT (character_id) DO UPDATE SET
    until_ts = GREATEST((SELECT last FROM (SELECT MAX(until_ts) AS last FROM character_boosts WHERE character_id = $2) x), now())
      + make_interval(days => $3)
RETURNING until_ts`, userID, characterID, days).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("boost character: %w", err)
	}
	return &until, nil
}

// AddGroupCapacity grants +2 group members (stackable, hard cap +6).
func (s *Store) AddGroupCapacity(ctx context.Context, userID string, add, capBonus int) (int, error) {
	var bonus int
	err := s.pool.QueryRow(ctx, `
UPDATE users SET group_capacity_bonus = LEAST(group_capacity_bonus + $2, $3)
 WHERE id = $1
RETURNING group_capacity_bonus`, userID, add, capBonus).Scan(&bonus)
	if err != nil {
		return 0, fmt.Errorf("group capacity: %w", err)
	}
	return bonus, nil
}

// GroupCapacity reads the account's bonus member count.
func (s *Store) GroupCapacity(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT group_capacity_bonus FROM users WHERE id = $1`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("group capacity read: %w", err)
	}
	return n, nil
}

// MemoryCardCap returns the account's L1 card-length cap in runes:
// 400 free, 800 with the memory-intelligence pack. Fail-open to the
// free cap (a store error must not lengthen a limit).
func (s *Store) MemoryCardCap(ctx context.Context, userID string) int {
	owned, err := s.HasEntitlement(ctx, userID, "memory_intelligence")
	if err != nil || !owned {
		return 400
	}
	return 800
}

// MemoryPriority reports whether the account's memory extraction
// should jump the worker queue (memory-intelligence pack).
func (s *Store) MemoryPriority(ctx context.Context, userID string) bool {
	owned, err := s.HasEntitlement(ctx, userID, "memory_intelligence")
	return err == nil && owned
}
