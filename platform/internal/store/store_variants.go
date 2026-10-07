package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/mst/charplatform/internal/domain"
)

// Alternate AI responses for a turn. A re-roll must not overwrite the reply it
// replaces -- chat assistants keep every take and let the reader step between
// them -- so the transcript shows exactly one row per turn and the other takes
// sit beside it with `superseded_at` set. See migration 0012 for why nothing is
// deleted.

// MessageVariantState is every take of one turn, oldest first.
type MessageVariantState struct {
	Group string
	// IDs are the takes' message IDs in the order they were produced.
	IDs []string
	// Active is the take currently shown in the transcript. Empty when the
	// group has no visible take, which happens if every take was deleted.
	Active string
}

// Index is the position of take within IDs, or -1 when it is not a take.
func (v MessageVariantState) Index(id string) int {
	for i, candidate := range v.IDs {
		if candidate == id {
			return i
		}
	}
	return -1
}

// MessageVariant returns the variant group of a message and which of its takes
// is visible. A message that was never re-rolled has no group and reports
// itself as the active take.
func (s *Store) MessageVariant(ctx context.Context, userID, conversationID, messageID string) (MessageVariantState, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return MessageVariantState{}, err
	}
	// The nullable group is read as-is rather than coalesced to the message's own
	// id: a group's name is often the id of its first take, so "group == my id"
	// cannot be used to mean "I have no group".
	var active string
	var group *string
	err := s.pool.QueryRow(ctx,
		`SELECT m.variant_group,
		        coalesce((SELECT v.id::text FROM messages v
		                    WHERE v.variant_group = m.variant_group
		                      AND v.deleted_at IS NULL AND v.superseded_at IS NULL
		                    ORDER BY v.created_at DESC, v.id DESC LIMIT 1), '')
		   FROM messages m
		  WHERE m.id = $1 AND m.conversation_id = $2 AND m.deleted_at IS NULL`,
		messageID, conversationID).Scan(&group, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessageVariantState{}, ErrNotFound
	}
	if err != nil {
		return MessageVariantState{}, fmt.Errorf("message variant: %w", err)
	}
	ids, err := s.variantTakes(ctx, conversationID, group, messageID)
	if err != nil {
		return MessageVariantState{}, err
	}
	// An ungrouped message is its own only take, and is named after itself so
	// callers always have something to group it under.
	name := messageID
	if group != nil {
		name = *group
	}
	return MessageVariantState{Group: name, IDs: ids, Active: active}, nil
}

// variantTakes lists a group's takes oldest first. A message with no group is
// its own only take.
func (s *Store) variantTakes(ctx context.Context, conversationID string, group *string, selfID string) ([]string, error) {
	if group == nil {
		return []string{selfID}, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text FROM messages
		  WHERE conversation_id = $1 AND variant_group = $2 AND deleted_at IS NULL
		  ORDER BY created_at ASC, id ASC`,
		conversationID, *group)
	if err != nil {
		return nil, fmt.Errorf("variant takes: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("variant takes: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ConversationVariants returns the take state of every variant group in a
// conversation, keyed by group. One query serves a whole transcript page so
// listing messages stays a fixed number of round trips.
func (s *Store) ConversationVariants(ctx context.Context, conversationID string) (map[string]MessageVariantState, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, variant_group, superseded_at IS NULL
		   FROM messages
		  WHERE conversation_id = $1 AND variant_group IS NOT NULL AND deleted_at IS NULL
		  ORDER BY created_at ASC, id ASC`,
		conversationID)
	if err != nil {
		return nil, fmt.Errorf("conversation variants: %w", err)
	}
	defer rows.Close()
	out := map[string]MessageVariantState{}
	for rows.Next() {
		var id string
		var group string
		var active bool
		if err := rows.Scan(&id, &group, &active); err != nil {
			return nil, fmt.Errorf("conversation variants: %w", err)
		}
		state := out[group]
		state.Group = group
		state.IDs = append(state.IDs, id)
		if active {
			state.Active = id
		}
		out[group] = state
	}
	return out, rows.Err()
}

// SetMessageVariantGroup ties a newly generated take to its turn's group so
// every take of that turn is reachable together.
func (s *Store) SetMessageVariantGroup(ctx context.Context, userID, conversationID, messageID, group string) error {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE messages SET variant_group = $3, superseded_at = NULL
		  WHERE id = $1 AND conversation_id = $2 AND deleted_at IS NULL`,
		messageID, conversationID, group)
	if err != nil {
		return fmt.Errorf("set variant group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ActivateMessageVariant makes one take the visible reply of its turn and
// supersedes the others, in a single transaction so a reader can never observe a
// turn with no visible take. It returns the takes that were hidden.
//
// An empty keepID supersedes the whole group, which is how a re-roll retires the
// take it is replacing before the replacement exists.
func (s *Store) ActivateMessageVariant(ctx context.Context, userID, conversationID, group, keepID string) ([]string, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("activate variant: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	superseded := []string{}
	rows, err := tx.Query(ctx,
		`UPDATE messages SET superseded_at = now()
		  WHERE conversation_id = $1 AND variant_group = $2 AND deleted_at IS NULL
		    AND superseded_at IS NULL
		    AND ($3 = '' OR id::text <> $3)
		  RETURNING id::text`,
		conversationID, group, keepID)
	if err != nil {
		return nil, fmt.Errorf("activate variant: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("activate variant: %w", err)
		}
		superseded = append(superseded, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("activate variant: %w", err)
	}
	if keepID != "" {
		tag, err := tx.Exec(ctx,
			`UPDATE messages SET superseded_at = NULL
			  WHERE id = $1 AND conversation_id = $2 AND variant_group = $3
			    AND deleted_at IS NULL`,
			keepID, conversationID, group)
		if err != nil {
			return nil, fmt.Errorf("activate variant: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil, ErrNotFound
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("activate variant: %w", err)
	}
	return superseded, nil
}

// LastAssistantMessage returns the newest visible character reply in a
// conversation, or nil when the transcript has none. Re-rolling is only offered
// on this message: rewriting an older turn in place would silently orphan every
// exchange after it.
func (s *Store) LastAssistantMessage(ctx context.Context, userID, conversationID string) (*domain.Message, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	var m domain.Message
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, conversation_id::text, character_id, role, content, variant_group
		   FROM messages
		  WHERE conversation_id = $1 AND role = 'assistant'
		    AND deleted_at IS NULL AND superseded_at IS NULL
		  ORDER BY created_at DESC, id DESC LIMIT 1`,
		conversationID).Scan(&m.ID, &m.ConversationID, &m.CharacterID, &m.Role, &m.Content, &m.VariantGroup)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("last assistant message: %w", err)
	}
	return &m, nil
}
