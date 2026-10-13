package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Profiling engine persistence: the Laya shadow log, longitudinal
// account profiles, and cached pairwise author-similarity scores.
// Migration 0036.

// RecordShadow appends one heuristic-vs-Laya comparison row. Called by
// the memory worker only; Laya never influences slot assignment.
func (s *Store) RecordShadow(ctx context.Context, predicate, heuristicSlot, layaSlot string, confidence float64, agree bool) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO relation_shadow (predicate, heuristic_slot, laya_slot, laya_confidence, agree)
		 VALUES ($1,$2,$3,$4,$5)`,
		predicate, heuristicSlot, layaSlot, confidence, agree)
	if err != nil {
		return fmt.Errorf("record shadow: %w", err)
	}
	return nil
}

// ShadowStats returns agreement counts since the cutoff, overall and per
// heuristic slot, for the Laya promotion eval.
func (s *Store) ShadowStats(ctx context.Context, since time.Time) (total, agree int, perSlot map[string][2]int, err error) {
	perSlot = map[string][2]int{}
	rows, err := s.pool.Query(ctx,
		`SELECT heuristic_slot, agree, COUNT(*) FROM relation_shadow
		  WHERE observed_at >= $1 GROUP BY heuristic_slot, agree`,
		since)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("shadow stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var slot string
		var ag bool
		var n int
		if err := rows.Scan(&slot, &ag, &n); err != nil {
			return 0, 0, nil, fmt.Errorf("shadow stats scan: %w", err)
		}
		total += n
		if ag {
			agree += n
		}
		v := perSlot[slot]
		v[0] += n
		if ag {
			v[1] += n
		}
		perSlot[slot] = v
	}
	return total, agree, perSlot, rows.Err()
}

// GetProfile returns an account's feature map, or an empty map when the
// account has no profile row yet.
func (s *Store) GetProfile(ctx context.Context, userID string) (map[string]any, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT features::text FROM account_profiles WHERE user_id = $1`, userID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get profile: %w", err)
	}
	out := map[string]any{}
	if len(raw) > 0 {
		if uerr := json.Unmarshal(raw, &out); uerr != nil {
			return map[string]any{}, nil
		}
	}
	return out, nil
}

// SetProfile upserts an account's feature map.
func (s *Store) SetProfile(ctx context.Context, userID string, features map[string]any) error {
	raw, err := json.Marshal(features)
	if err != nil {
		return fmt.Errorf("set profile: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO account_profiles (user_id, features, updated_at)
		 VALUES ($1, $2::jsonb, now())
		 ON CONFLICT (user_id) DO UPDATE SET features = $2::jsonb, updated_at = now()`,
		userID, string(raw))
	if err != nil {
		return fmt.Errorf("set profile: %w", err)
	}
	return nil
}

// AuthorScore returns a cached pairwise score and its age. ok is false
// when no row exists.
func (s *Store) AuthorScore(ctx context.Context, a, b string) (score float64, computedAt time.Time, ok bool, err error) {
	x, y := a, b
	if y < x {
		x, y = y, x
	}
	err = s.pool.QueryRow(ctx,
		`SELECT score, computed_at FROM author_similarity WHERE a = $1 AND b = $2`,
		x, y).Scan(&score, &computedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, time.Time{}, false, nil
	}
	if err != nil {
		return 0, time.Time{}, false, fmt.Errorf("author score: %w", err)
	}
	return score, computedAt, true, nil
}

// SetAuthorScore upserts a pairwise score with canonical pair order.
func (s *Store) SetAuthorScore(ctx context.Context, a, b string, score float64) error {
	x, y := a, b
	if y < x {
		x, y = y, x
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO author_similarity (a, b, score, computed_at)
		 VALUES ($1, $2, $3, now())
		 ON CONFLICT (a, b) DO UPDATE SET score = $3, computed_at = now()`,
		x, y, score)
	if err != nil {
		return fmt.Errorf("set author score: %w", err)
	}
	return nil
}

// UserChatSample returns up to limit recent user-role message bodies for
// an account (player text only -- character prose is never profiled).
// Bodies are capped at 500 chars each: heads need style, not content.
func (s *Store) UserChatSample(ctx context.Context, userID string, since time.Time, limit int) ([]UserChatRow, error) {
	rows, err := s.pool.Query(ctx, `
SELECT LEFT(m.content, 500), m.created_at
  FROM messages m JOIN conversations c ON c.id = m.conversation_id
 WHERE c.user_id = $1 AND m.role = 'user' AND m.created_at >= $2
 ORDER BY m.created_at DESC LIMIT $3`, userID, since, limit)
	if err != nil {
		return nil, fmt.Errorf("chat sample: %w", err)
	}
	defer rows.Close()
	var out []UserChatRow
	for rows.Next() {
		var r UserChatRow
		if err := rows.Scan(&r.Body, &r.At); err != nil {
			return nil, fmt.Errorf("chat sample scan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UserChatRow is one sampled player message.
type UserChatRow struct {
	Body string
	At   time.Time
}

// ChatUsersSince lists distinct accounts with user-role messages since
// the cutoff, oldest-activity-first, capped. Bounds one profiler pass.
func (s *Store) ChatUsersSince(ctx context.Context, since time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT c.user_id::text FROM messages m
  JOIN conversations c ON c.id = m.conversation_id
 WHERE m.role = 'user' AND m.created_at >= $1
 GROUP BY c.user_id ORDER BY MAX(m.created_at) LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("chat users: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("chat users scan: %w", err)
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// SetEarningBlocked flips coin earning without touching the attestation
// risk score. Used for reversible restrictions (age-review holds):
// suspension keeps using SetAttestation, which re-scores.
func (s *Store) SetEarningBlocked(ctx context.Context, userID string, blocked bool) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET coin_earning_blocked = $2 WHERE id = $1`,
		userID, blocked)
	if err != nil {
		return fmt.Errorf("set earning blocked: %w", err)
	}
	return nil
}

// SetAgeHold places or clears the escalated underage hold. Placing a
// hold also freezes earning (same bit the earn paths check); clearing
// restores the pre-hold earning state via unblockEarning param.
func (s *Store) SetAgeHold(ctx context.Context, userID string, hold bool) error {
	if hold {
		_, err := s.pool.Exec(ctx,
			`UPDATE users SET age_hold = TRUE, age_hold_since = now(),
			 coin_earning_blocked = TRUE WHERE id = $1`, userID)
		if err != nil {
			return fmt.Errorf("set age hold: %w", err)
		}
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET age_hold = FALSE, age_hold_since = NULL,
		 coin_earning_blocked = (risk_score >= 60) WHERE id = $1`, userID)
	if err != nil {
		return fmt.Errorf("clear age hold: %w", err)
	}
	return nil
}

// WatchlistAdd puts an account on the heavy monitor's roster (idempotent).
func (s *Store) WatchlistAdd(ctx context.Context, userID, reason string, level int) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO age_watchlist (user_id, reason, level)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (user_id) DO UPDATE SET reason = $2, level = $3`,
		userID, reason, level)
	if err != nil {
		return fmt.Errorf("watchlist add: %w", err)
	}
	return nil
}

// WatchlistRemove takes an account off the roster (release or ban).
func (s *Store) WatchlistRemove(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM age_watchlist WHERE user_id = $1`, userID)
	if err != nil {
		return fmt.Errorf("watchlist remove: %w", err)
	}
	return nil
}

// WatchlistEntry is one roster row.
type WatchlistEntry struct {
	UserID string
	Reason string
	Level  int
	Since  time.Time
}

// Watchlist lists the roster, oldest first, capped.
func (s *Store) Watchlist(ctx context.Context, limit int) ([]WatchlistEntry, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT user_id::text, reason, level, since FROM age_watchlist
		  ORDER BY since LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("watchlist: %w", err)
	}
	defer rows.Close()
	var out []WatchlistEntry
	for rows.Next() {
		var e WatchlistEntry
		if err := rows.Scan(&e.UserID, &e.Reason, &e.Level, &e.Since); err != nil {
			return nil, fmt.Errorf("watchlist scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AgeHoldOverdue lists held accounts whose hold predates the cutoff and
// which are not suspended (the auto-ban clock's input).
func (s *Store) AgeHoldOverdue(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text FROM users
		  WHERE age_hold AND NOT suspended AND age_hold_since < $1`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("age hold overdue: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("age hold overdue scan: %w", err)
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// ShadowVerdict is one log-only age classification row.
type ShadowVerdict struct {
	UserID   string
	Verdict  string
	PSpeaker float64
	PAge     float64
	PAdult   float64
	Reasons  []string
	Model    string
	Rung0    int
}

// RecordShadowVerdict appends one shadow row. The profiler is the only
// caller and holds no emitter handle: nothing can read these rows back
// into the enforcement pipeline. Idempotent per account per day.
func (s *Store) RecordShadowVerdict(ctx context.Context, v ShadowVerdict) error {
	reasons, err := json.Marshal(v.Reasons)
	if err != nil {
		reasons = []byte("[]")
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO age_shadow_verdicts
  (user_id, verdict, p_speaker_role, p_states_own_age, p_adult_evidence,
   reasons, model, rung0_score, classified_at, classified_day)
VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8, now(), now()::date)
ON CONFLICT (user_id, classified_day) DO NOTHING`,
		v.UserID, v.Verdict, v.PSpeaker, v.PAge, v.PAdult,
		string(reasons), v.Model, v.Rung0)
	if err != nil {
		return fmt.Errorf("record shadow verdict: %w", err)
	}
	return nil
}

// ShadowVerdictStats summarizes the shadow log since the cutoff.
func (s *Store) ShadowVerdictStats(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `
SELECT verdict, COUNT(*) FROM age_shadow_verdicts
 WHERE classified_at >= $1 GROUP BY verdict`, since)
	if err != nil {
		return nil, fmt.Errorf("shadow verdict stats: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var v string
		var n int
		if err := rows.Scan(&v, &n); err != nil {
			return nil, fmt.Errorf("shadow verdict stats scan: %w", err)
		}
		out[v] = n
	}
	return out, rows.Err()
}

// IsTestAccount reports the operator-only immunity tag. The tag is
// set only by direct SQL UPDATE (no API route writes it) and is never
// serialized to clients.
func (s *Store) IsTestAccount(ctx context.Context, userID string) (bool, error) {
	var v bool
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(is_test, false) FROM users WHERE id = $1`, userID).Scan(&v)
	if err != nil {
		return false, fmt.Errorf("is test account: %w", err)
	}
	return v, nil
}
