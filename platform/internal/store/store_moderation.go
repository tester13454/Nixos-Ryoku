package store

import (
	"context"
	"fmt"
)

// StrikesToSuspend is the corroborated-strike count that suspends an
// account. Corroborated means spread across separate signals or days —
// never three hits from one heuristic in one burst, which is how a
// single misfiring probe would auto-ban someone.
const StrikesToSuspend = 3

// RecordStrike appends one strike and returns the account's total.
func (s *Store) RecordStrike(ctx context.Context, userID, reason string) (int, error) {
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO account_strikes (user_id, reason) VALUES ($1,$2)`,
		userID, reason); err != nil {
		return 0, fmt.Errorf("record strike: %w", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM account_strikes WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count strikes: %w", err)
	}
	return n, nil
}

// StrikeCount reads an account's total without writing.
func (s *Store) StrikeCount(ctx context.Context, userID string) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM account_strikes WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count strikes: %w", err)
	}
	return n, nil
}

// SetSuspended flags or clears a suspension.
func (s *Store) SetSuspended(ctx context.Context, userID string, suspended bool) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET suspended = $2 WHERE id = $1`, userID, suspended); err != nil {
		return fmt.Errorf("set suspended: %w", err)
	}
	return nil
}

// DeleteSessionsForUser revokes every live token for an account.
func (s *Store) DeleteSessionsForUser(ctx context.Context, userID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM sessions WHERE user_id = $1`, userID)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// RecordAppeal files an appeal against a suspension. One open appeal at a
// time: re-filing while one is open is a no-op returning the existing id,
// so the queue cannot be flooded.
func (s *Store) RecordAppeal(ctx context.Context, userID string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM account_appeals WHERE user_id = $1 AND status = 'open'
		 ORDER BY created_at DESC LIMIT 1`, userID).Scan(&id)
	if err == nil {
		return id, nil
	}
	err = s.pool.QueryRow(ctx,
		`INSERT INTO account_appeals (user_id) VALUES ($1) RETURNING id::text`,
		userID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("record appeal: %w", err)
	}
	return id, nil
}
