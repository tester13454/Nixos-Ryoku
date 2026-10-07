package store

// Ad checkpoints (Phase 5).
//
// What this replaces: `needs_ad`, an advisory boolean on the completion
// response that no server decision ever read, plus `checkpoints_seen`, a
// counter written once and displayed but never consulted. There was no object
// representing a checkpoint as due, so nothing correlated an ad actually shown
// with the reward it granted, and a client could replay a reward indefinitely.
//
// The invariant that matters commercially: one impression per checkpoint,
// enforced by ad_impressions' primary key. A publisher that reports more
// impressions than ads actually served is committing invalid traffic.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mst/charplatform/internal/domain"
)

// ErrCheckpointConsumed is returned when a checkpoint has already been
// completed, expired, or superseded by a newer one.
var ErrCheckpointConsumed = errors.New("checkpoint already consumed")

// EnsureDueCheckpoint creates a due checkpoint if the user has none live.
//
// The partial unique index on (user_id) WHERE state='due' is the concurrency
// guard: a second concurrent insert conflicts rather than creating a second
// live checkpoint the user could bank and cash in later.
func (s *Store) EnsureDueCheckpoint(ctx context.Context, userID string,
	rewardCoins int64, rewardTurns int) (*domain.AdCheckpoint, bool, error) {

	_, err := s.pool.Exec(ctx,
		`INSERT INTO ad_checkpoints (id, user_id, reward_coins, reward_turns)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT DO NOTHING`,
		newUUID(), userID, rewardCoins, rewardTurns)
	if err != nil {
		return nil, false, fmt.Errorf("ensure checkpoint: %w", err)
	}
	// ON CONFLICT DO NOTHING reports 0 rows when a live one already exists,
	// which is the common case; either way we read back the authoritative row.
	cp, err := s.DueCheckpoint(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return cp, true, nil
}

// DueCheckpoint returns the user's live checkpoint, or ErrNotFound.
func (s *Store) DueCheckpoint(ctx context.Context, userID string) (*domain.AdCheckpoint, error) {
	var c domain.AdCheckpoint
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, due_at, state, reward_coins, reward_turns,
		        completed_at, created_at
		 FROM ad_checkpoints WHERE user_id = $1 AND state = 'due'
		 ORDER BY due_at DESC LIMIT 1`, userID,
	).Scan(&c.ID, &c.UserID, &c.DueAt, &c.State, &c.RewardCoins, &c.RewardTurns,
		&c.CompletedAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("due checkpoint: %w", err)
	}
	return &c, nil
}

// CheckpointForUser loads a specific checkpoint, refusing others'.
func (s *Store) CheckpointForUser(ctx context.Context, userID, checkpointID string) (*domain.AdCheckpoint, error) {
	var c domain.AdCheckpoint
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, due_at, state, reward_coins, reward_turns,
		        completed_at, created_at
		 FROM ad_checkpoints WHERE id = $1 AND user_id = $2`, checkpointID, userID,
	).Scan(&c.ID, &c.UserID, &c.DueAt, &c.State, &c.RewardCoins, &c.RewardTurns,
		&c.CompletedAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("checkpoint for user: %w", err)
	}
	return &c, nil
}

// RecordImpression stores the single viewable impression for a checkpoint.
//
// A duplicate is reported as an error rather than silently ignored, so a client
// that reports two impressions for one break is visible rather than absorbed.
func (s *Store) RecordImpression(ctx context.Context, checkpointID, userID, network, creativeID string,
	viewableRatio float64, viewableSeconds int) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO ad_impressions
		   (checkpoint_id, user_id, network, creative_id, viewable_ratio, viewable_seconds)
		 VALUES ($1,$2,$3,$4,$5,$6)`,
		checkpointID, userID, network, creativeID, viewableRatio, viewableSeconds)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrCheckpointConsumed
		}
		return fmt.Errorf("record impression: %w", err)
	}
	return nil
}

// RecordAttempt stores presence evidence for a completion attempt.
func (s *Store) RecordAttempt(ctx context.Context, checkpointID, userID string,
	watchMs int, focusRatio float64, tabVisible bool, graded bool, reason string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO checkpoint_attempts
		   (id, checkpoint_id, user_id, watch_ms, focus_ratio, tab_visible, graded, grade_reason)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		newUUID(), checkpointID, userID, watchMs, focusRatio, tabVisible, graded, reason)
	if err != nil {
		return fmt.Errorf("record attempt: %w", err)
	}
	return nil
}

// CompleteCheckpoint atomically transitions a due checkpoint to completed.
//
// The state guard lives in the WHERE clause, so a replayed completion affects
// zero rows and is reported as ErrCheckpointConsumed rather than paying twice.
func (s *Store) CompleteCheckpoint(ctx context.Context, checkpointID, userID string,
	network string) (*domain.AdCheckpoint, error) {
	var c domain.AdCheckpoint
	err := s.pool.QueryRow(ctx,
		`UPDATE ad_checkpoints
		    SET state = 'completed', completed_at = now(), network = $3
		  WHERE id = $1 AND user_id = $2 AND state = 'due'
		  RETURNING id::text, user_id::text, due_at, state, reward_coins, reward_turns,
		            completed_at, created_at`,
		checkpointID, userID, network,
	).Scan(&c.ID, &c.UserID, &c.DueAt, &c.State, &c.RewardCoins, &c.RewardTurns,
		&c.CompletedAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCheckpointConsumed
	}
	if err != nil {
		return nil, fmt.Errorf("complete checkpoint: %w", err)
	}
	return &c, nil
}

// ExpireOldCheckpoints clears checkpoints left unpaid past their window, so a
// user who ignores them is not permanently blocked by the one-live index.
func (s *Store) ExpireOldCheckpoints(ctx context.Context, userID string, olderThan time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE ad_checkpoints SET state = 'expired'
		 WHERE user_id = $1 AND state = 'due' AND due_at < now() - $2::interval`,
		userID, olderThan.String())
	if err != nil {
		return 0, fmt.Errorf("expire checkpoints: %w", err)
	}
	return tag.RowsAffected(), nil
}

// AdRewardHistory lists a user's completed checkpoints with their impression,
// for the transparency a publisher owes an ad network.
func (s *Store) AdRewardHistory(ctx context.Context, userID string, limit int) ([]domain.AdRewardRecord, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT c.id::text, c.due_at, c.completed_at, c.reward_coins, c.reward_turns,
		        c.network, i.viewable_ratio, i.viewable_seconds, i.creative_id
		 FROM ad_checkpoints c
		 LEFT JOIN ad_impressions i ON i.checkpoint_id = c.id
		 WHERE c.user_id = $1 AND c.state = 'completed'
		 ORDER BY c.completed_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("ad reward history: %w", err)
	}
	defer rows.Close()
	out := []domain.AdRewardRecord{}
	for rows.Next() {
		var r domain.AdRewardRecord
		// creative_id is nullable: the LEFT JOIN yields NULL for a completed
		// checkpoint that has no impression row, which is the normal case when
		// no ad SDK is present and viewable_ratio was reported as 0. Scanning
		// it into a plain string turned every such row into a 500.
		var ratio *float64
		var seconds *int
		var creativeID *string
		if err := rows.Scan(&r.CheckpointID, &r.DueAt, &r.CompletedAt, &r.RewardCoins,
			&r.RewardTurns, &r.Network, &ratio, &seconds, &creativeID); err != nil {
			return nil, fmt.Errorf("ad reward scan: %w", err)
		}
		if ratio != nil {
			r.ViewableRatio = *ratio
		}
		if seconds != nil {
			r.ViewableSeconds = *seconds
		}
		if creativeID != nil {
			r.CreativeID = *creativeID
		}
		r.HasImpression = ratio != nil
		out = append(out, r)
	}
	return out, rows.Err()
}
