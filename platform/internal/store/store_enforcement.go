package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mst/charplatform/internal/flags"
)

// --- Layer 1: flags -------------------------------------------------------

// RecordFlag appends one observation. Append-only: flags are never
// updated or deleted, only aged out by the retention sweep (180d).
func (s *Store) RecordFlag(ctx context.Context, f flags.Flag) error {
	ev, err := json.Marshal(f.Evidence)
	if err != nil {
		return fmt.Errorf("flag evidence: %w", err)
	}
	observed := f.ObservedAt
	if observed.IsZero() {
		observed = time.Now().UTC()
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO abuse_flags (user_id, family, kind, weight, evidence, observed_at)
VALUES ($1, $2, $3, $4, $5, $6)`,
		f.UserID, f.Family, f.Kind, f.Weight, ev, observed)
	if err != nil {
		return fmt.Errorf("record flag: %w", err)
	}
	return nil
}

// FlagsForUser lists an account's flags in the window.
func (s *Store) FlagsForUser(ctx context.Context, userID string, since time.Time) ([]flags.Flag, error) {
	rows, err := s.pool.Query(ctx, `
SELECT family, kind, weight, evidence, observed_at
FROM abuse_flags WHERE user_id = $1 AND observed_at >= $2
ORDER BY observed_at`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("flags for user: %w", err)
	}
	defer rows.Close()

	var out []flags.Flag
	for rows.Next() {
		var f flags.Flag
		var ev []byte
		if err := rows.Scan(&f.Family, &f.Kind, &f.Weight, &ev, &f.ObservedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(ev, &f.Evidence); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FlagsSince lists every flag in the window (scoring job input).
func (s *Store) FlagsSince(ctx context.Context, since time.Time) ([]flags.Flag, error) {
	rows, err := s.pool.Query(ctx, `
SELECT user_id, family, kind, weight, evidence, observed_at
FROM abuse_flags WHERE observed_at >= $1
ORDER BY observed_at`, since)
	if err != nil {
		return nil, fmt.Errorf("flags since: %w", err)
	}
	defer rows.Close()

	var out []flags.Flag
	for rows.Next() {
		var f flags.Flag
		var ev []byte
		if err := rows.Scan(&f.UserID, &f.Family, &f.Kind, &f.Weight, &ev, &f.ObservedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(ev, &f.Evidence); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FlagFamiliesForUser returns the distinct families that flagged an
// account in the window.
func (s *Store) FlagFamiliesForUser(ctx context.Context, userID string, since time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT family FROM abuse_flags
WHERE user_id = $1 AND observed_at >= $2`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("flag families: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var fam string
		if err := rows.Scan(&fam); err != nil {
			return nil, err
		}
		out = append(out, fam)
	}
	return out, rows.Err()
}

// --- Layer 2: cases -------------------------------------------------------

// OpenCase creates a gathering case for an account.
func (s *Store) OpenCase(ctx context.Context, userID string, score int, families []string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
INSERT INTO enforcement_cases (score_peak) VALUES ($1) RETURNING id`,
		score).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("open case: %w", err)
	}
	if err := s.AddCaseMember(ctx, id, userID, score, families); err != nil {
		return "", err
	}
	return id, nil
}

// AddCaseMember joins an account to a case. Idempotent: a member seen
// again does not duplicate or regress their recorded score.
func (s *Store) AddCaseMember(ctx context.Context, caseID, userID string, score int, families []string) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO enforcement_case_members (case_id, user_id, score_at_join, families)
VALUES ($1, $2, $3, $4)
ON CONFLICT (case_id, user_id) DO UPDATE SET
    score_at_join = GREATEST(enforcement_case_members.score_at_join, EXCLUDED.score_at_join)`,
		caseID, userID, score, families)
	if err != nil {
		return fmt.Errorf("add case member: %w", err)
	}
	return nil
}

// CaseMembers lists the roster.
func (s *Store) CaseMembers(ctx context.Context, caseID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT user_id FROM enforcement_case_members WHERE case_id = $1`, caseID)
	if err != nil {
		return nil, fmt.Errorf("case members: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SuspendedAccounts reports which of the given accounts are currently
// suspended. The wave executor skips them: re-banning an already-dead
// account is harmless but duplicates review snapshots and buries the
// reviewer queue in re-receipts of the same ban.
func (s *Store) SuspendedAccounts(ctx context.Context, userIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text FROM users WHERE id = ANY($1::uuid[]) AND suspended`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("suspended accounts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("suspended account scan: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// BumpSpared records one more consecutive spare for a roster member and
// returns the new streak. Spare counts live on the membership row as a
// per-case audit trail. NOTE: because CompleteWave closes processed
// cases, this counter resets every wave and must NOT drive the
// persistent-linkage escalation (see BumpSparedStreak); it exists so
// the receipt shows what happened inside one case's life.
func (s *Store) BumpSpared(ctx context.Context, caseID, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
UPDATE enforcement_case_members
   SET spared_count = spared_count + 1
 WHERE case_id = $1 AND user_id = $2
 RETURNING spared_count`, caseID, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("bump spared: %w", err)
	}
	return n, nil
}

// UpdateCaseStatus moves a case along its lifecycle.
func (s *Store) UpdateCaseStatus(ctx context.Context, caseID, status string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE enforcement_cases SET status = $2 WHERE id = $1`, caseID, status)
	if err != nil {
		return fmt.Errorf("case status: %w", err)
	}
	return nil
}

// OpenCases returns gathering cases not yet attached to a wave.
func (s *Store) OpenCases(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id FROM enforcement_cases WHERE status = 'gathering' ORDER BY opened_at`)
	if err != nil {
		return nil, fmt.Errorf("open cases: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// --- Layer 3: waves -------------------------------------------------------

// OpenWave creates the single open wave window. One at a time: the
// INSERT is skipped when a wave is already open.
func (s *Store) OpenWave(ctx context.Context, firesAt time.Time) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
INSERT INTO enforcement_waves (fires_at)
SELECT $1 WHERE NOT EXISTS (SELECT 1 FROM enforcement_waves WHERE status = 'open')
RETURNING id`, firesAt).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("open wave: %w", err)
	}
	return id, nil
}

// OpenWaveID returns the currently open wave, if any.
func (s *Store) OpenWaveID(ctx context.Context) (string, bool, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id FROM enforcement_waves WHERE status = 'open' ORDER BY opened_at DESC LIMIT 1`).Scan(&id)
	if err != nil {
		return "", false, nil // no open wave is a normal state
	}
	return id, true, nil
}

// AttachCaseToWave marks a case as scheduled under the wave.
func (s *Store) AttachCaseToWave(ctx context.Context, caseID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE enforcement_cases SET status = 'scheduled' WHERE id = $1`, caseID)
	if err != nil {
		return fmt.Errorf("attach case: %w", err)
	}
	return nil
}

// DueWave returns the wave to execute and its scheduled cases, if one is due.
func (s *Store) DueWave(ctx context.Context, now time.Time) (string, []string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
SELECT id FROM enforcement_waves
WHERE status = 'open' AND fires_at <= $1
ORDER BY fires_at LIMIT 1`, now).Scan(&id)
	if err != nil {
		return "", nil, nil // not due yet is normal
	}
	rows, err := s.pool.Query(ctx, `
SELECT id FROM enforcement_cases WHERE status = 'scheduled'`)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var cases []string
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return "", nil, err
		}
		cases = append(cases, cid)
	}
	return id, cases, rows.Err()
}

// CompleteWave closes the wave and records how many accounts it took.
// Only fully-processed cases close: when the MaxPerRun cap leaves a
// tail unvisited, those cases stay scheduled and ride the next due
// wave instead of being silently dropped as executed-but-unbanned.
func (s *Store) CompleteWave(ctx context.Context, waveID string, banned int, processed []string) error {
	_, err := s.pool.Exec(ctx, `
UPDATE enforcement_waves SET status = 'executed', executed_at = now(), banned_count = $2
WHERE id = $1`, waveID, banned)
	if err != nil {
		return fmt.Errorf("complete wave: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
UPDATE enforcement_cases SET status = 'executed', closed_at = now()
 WHERE id = ANY($1) AND status = 'scheduled'`, processed)
	return err
}

// LogEnforcement appends the Art. 22 receipt row.
func (s *Store) LogEnforcement(ctx context.Context, waveID, userID *string, action string, reasons map[string]any) error {
	ev, err := json.Marshal(reasons)
	if err != nil {
		ev = []byte("{}")
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO enforcement_log (wave_id, user_id, action, reasons)
VALUES ($1, $2, $3, $4)`, waveID, userID, action, ev)
	if err != nil {
		return fmt.Errorf("enforcement log: %w", err)
	}
	return nil
}

// BumpSparedStreak records one more spare for an account ACROSS waves
// and returns the new streak. Unlike BumpSpared (per case-member row,
// reset when CompleteWave closes the case), this is the counter the
// persistent-linkage escalation reads: repeat spares with still-active
// linkage must accumulate even as cases open and close around them.
func (s *Store) BumpSparedStreak(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
INSERT INTO spared_streaks (user_id, streak, updated_at)
VALUES ($1, 1, now())
ON CONFLICT (user_id) DO UPDATE
   SET streak = spared_streaks.streak + 1, updated_at = now()
RETURNING streak`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("bump spared streak: %w", err)
	}
	return n, nil
}

// ResetSparedStreak clears an account's spare streak (on suspension the
// account leaves the pool of the merely-linked; a future return starts
// over rather than inheriting a stale streak).
func (s *Store) ResetSparedStreak(ctx context.Context, userID string) error {
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM spared_streaks WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("reset spared streak: %w", err)
	}
	return nil
}
