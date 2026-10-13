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

// SetSuspendedIP records the peer IP hash a suspension banned, so a
// later grant can unban exactly what the suspend banned. Empty clears.
func (s *Store) SetSuspendedIP(ctx context.Context, userID, ipHash string) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET suspended_ip_hash = $2 WHERE id = $1`, userID, ipHash); err != nil {
		return fmt.Errorf("set suspended ip: %w", err)
	}
	return nil
}

// SuspendedIP reads the recorded suspend-time IP hash ("" when none).
func (s *Store) SuspendedIP(ctx context.Context, userID string) (string, error) {
	var h string
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(suspended_ip_hash, '') FROM users WHERE id = $1`, userID).Scan(&h)
	if err != nil {
		return "", fmt.Errorf("suspended ip: %w", err)
	}
	return h, nil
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
	return s.RecordAppealWithRef(ctx, userID, nil, nil)
}

// RecordAppealWithRef files an appeal tied to the wave/case that caused
// it, so a grant knows what to undo. Wave and case ids are optional: the
// legacy immediate lane has neither.
func (s *Store) RecordAppealWithRef(ctx context.Context, userID string, waveID, caseID *string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM account_appeals WHERE user_id = $1 AND status = 'open'
		 ORDER BY created_at DESC LIMIT 1`, userID).Scan(&id)
	if err == nil {
		return id, nil
	}
	err = s.pool.QueryRow(ctx,
		`INSERT INTO account_appeals (user_id, wave_id, case_id) VALUES ($1,$2,$3) RETURNING id::text`,
		userID, waveID, caseID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("record appeal: %w", err)
	}
	return id, nil
}

// Appeal is one row of the appeal queue.
type Appeal struct {
	ID           string
	UserID       string
	Status       string
	ReviewedBy   *string
	ReviewReason string
	WaveID       *string
	CaseID       *string
	CreatedAt    string
	ReviewedAt   *string
}

// scanAppeal reads one appeal row in Appeal field order.
func scanAppeal(id, userID, status string, reviewedBy *string, reviewReason string,
	waveID, caseID *string, created, reviewed *string) Appeal {
	return Appeal{
		ID: id, UserID: userID, Status: status, ReviewedBy: reviewedBy,
		ReviewReason: reviewReason, WaveID: waveID, CaseID: caseID,
		CreatedAt: derefStr(created), ReviewedAt: reviewed,
	}
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// AppealByID loads one appeal by id.
func (s *Store) AppealByID(ctx context.Context, appealID string) (*Appeal, error) {
	var a Appeal
	var reviewedBy *string
	var created, reviewed *string
	err := s.pool.QueryRow(ctx, `
SELECT id::text, user_id::text, status, reviewed_by::text, review_reason,
       wave_id::text, case_id::text,
       created_at::text, reviewed_at::text
  FROM account_appeals WHERE id = $1`, appealID).Scan(
		&a.ID, &a.UserID, &a.Status, &reviewedBy, &a.ReviewReason,
		&a.WaveID, &a.CaseID, &created, &reviewed)
	if err != nil {
		return nil, fmt.Errorf("appeal by id: %w", err)
	}
	out := scanAppeal(a.ID, a.UserID, a.Status, reviewedBy, a.ReviewReason, a.WaveID, a.CaseID, created, reviewed)
	return &out, nil
}

// AppealsForUser lists an account's own appeals, newest first. The owner
// sees receipts and outcomes; reviewer identity stays server-side.
func (s *Store) AppealsForUser(ctx context.Context, userID string, limit int) ([]Appeal, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
SELECT id::text, user_id::text, status, reviewed_by::text, review_reason,
       wave_id::text, case_id::text,
       created_at::text, reviewed_at::text
  FROM account_appeals WHERE user_id = $1
 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("appeals for user: %w", err)
	}
	defer rows.Close()
	var out []Appeal
	for rows.Next() {
		var id, uid, status, reviewReason string
		var reviewedBy *string
		var waveID, caseID *string
		var created, reviewed *string
		if err := rows.Scan(&id, &uid, &status, &reviewedBy, &reviewReason,
			&waveID, &caseID, &created, &reviewed); err != nil {
			return nil, fmt.Errorf("appeal scan: %w", err)
		}
		out = append(out, scanAppeal(id, uid, status, reviewedBy, reviewReason, waveID, caseID, created, reviewed))
	}
	return out, rows.Err()
}

// UpdateAppealStatus moves an appeal to its terminal state exactly once,
// recording who decided and why. An open appeal moves to granted or
// denied; anything else is a no-op miss, so two reviewers cannot
// overwrite each other's verdicts.
func (s *Store) UpdateAppealStatus(ctx context.Context, appealID, status, reviewerID, reason string) error {
	if status != "granted" && status != "denied" {
		return fmt.Errorf("appeal status must be granted or denied")
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE account_appeals
   SET status = $2, reviewed_by = $3, review_reason = $4, reviewed_at = now()
 WHERE id = $1 AND status = 'open'`, appealID, status, reviewerID, reason)
	if err != nil {
		return fmt.Errorf("update appeal: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// StrikeRef is one strike row for review snapshots.
type StrikeRef struct {
	Reason    string
	CreatedAt string
}

// StrikesForUser lists an account's strike reasons, oldest first.
func (s *Store) StrikesForUser(ctx context.Context, userID string) ([]StrikeRef, error) {
	rows, err := s.pool.Query(ctx, `
SELECT reason, created_at::text FROM account_strikes
 WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, fmt.Errorf("strikes for user: %w", err)
	}
	defer rows.Close()
	var out []StrikeRef
	for rows.Next() {
		var r StrikeRef
		if err := rows.Scan(&r.Reason, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("strike scan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
