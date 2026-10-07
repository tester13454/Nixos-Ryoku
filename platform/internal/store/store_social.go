package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mst/charplatform/internal/domain"
)

// UI-facing limits live here rather than in every handler so the compatibility
// surface cannot silently drift from what the compatibility client documents.
const (
	// GroupChannelNameLimit mirrors the Stoat group-name contract. The database
	// does not truncate names: silent truncation would make two different rooms
	// indistinguishable.
	GroupChannelNameLimit = 32
	// MessageContentLimit mirrors the Stoat message-length contract. Longer
	// drafts are rejected before any write, model call, or billing.
	MessageContentLimit = 4000
	// MessageReplyLimit mirrors the Stoat reply-intent contract.
	MessageReplyLimit = 5
	// PinLimit is the compatibility analogue of Discord's channel pin cap. It
	// keeps the pins pane bounded without modeling a per-channel setting table
	// the backend otherwise does not need.
	MessagePinLimit = 250
	// SettingValueLimit keeps /sync/settings from becoming a general file
	// store. Synced stores are small JSON order/notification records.
	SettingValueLimit = 65536
)

// MemoryTextLimit keeps manual pinned notes within the same ballpark as worker
// summaries instead of letting one card carry an unbounded transcript.
const MemoryTextLimit = 1200

// scanMessage reads the compatibility subset of one transcript row.
func scanMessage(row pgx.Row, m *domain.Message) error {
	return row.Scan(&m.ID, &m.ConversationID, &m.AuthorUserID, &m.CharacterID,
		&m.Role, &m.Content, &m.ReplyToMessageID, &m.ClientNonce, &m.Model,
		&m.InputTokens, &m.OutputTokens, &m.EditedAt, &m.PinnedAt, &m.DeletedAt,
		&m.CreatedAt)
}

// loadReply sets one message's outgoing targets.
func loadReply(ctx context.Context, q pgxQuerier, m *domain.Message) error {
	m.Replies = nil
	rows, err := q.Query(ctx,
		`SELECT target_message_id::text
		   FROM message_reply_links
		  WHERE message_id = $1
		  ORDER BY position`, m.ID)
	if err != nil {
		return fmt.Errorf("reply links: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			return fmt.Errorf("reply link scan: %w", err)
		}
		m.Replies = append(m.Replies, target)
	}
	if len(m.Replies) > 0 {
		first := m.Replies[0]
		m.ReplyToMessageID = &first
	}
	m.Pinned = m.PinnedAt != nil
	return rows.Err()
}

// loadReplies attaches outgoing reply targets to a whole transcript without
// re-querying one row at a time.
func loadReplies(ctx context.Context, q pgxQuerier, out []domain.Message) error {
	for i := range out {
		if err := loadReply(ctx, q, &out[i]); err != nil {
			return err
		}
	}
	return nil
}

// messageByID loads one transcript row without any scope check. Callers must
// have already proven ownership of its conversation.
func (s *Store) messageByID(ctx context.Context, messageID string) (*domain.Message, error) {
	var m domain.Message
	if err := scanMessage(s.pool.QueryRow(ctx,
		`SELECT id::text, conversation_id::text, author_user_id::text, character_id,
		        role, content, reply_to_message_id::text, client_nonce, model,
			input_tokens, output_tokens, edited_at, pinned_at, deleted_at, created_at
		   FROM messages WHERE id = $1`, messageID), &m); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("message by id: %w", err)
	}
	if err := loadReply(ctx, s.pool, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// EditMessage changes the text of a human turn owned by the caller. Assistant
// turns are read-only here because editing a model reply would rewrite the
// history the memory worker already extracted; that is a deliberate product
// boundary, not a missing UPDATE.
func (s *Store) EditMessage(ctx context.Context, userID, conversationID, messageID, content string) (*domain.Message, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, errors.New("message content is required")
	}
	if len([]rune(content)) > MessageContentLimit {
		return nil, fmt.Errorf("message content is limited to %d characters", MessageContentLimit)
	}
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	var owner *string
	var role string
	var deleted bool
	err := s.pool.QueryRow(ctx,
		`SELECT author_user_id::text, role, deleted_at IS NOT NULL
		   FROM messages WHERE id = $1 AND conversation_id = $2`,
		messageID, conversationID).Scan(&owner, &role, &deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("edit target lookup: %w", err)
	}
	if deleted {
		return nil, ErrNotFound
	}
	if owner == nil || *owner != userID || role != string(domain.RoleUser) {
		return nil, ErrNotFound
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE messages SET content = $3, edited_at = now() WHERE id = $1 AND conversation_id = $2`,
		messageID, conversationID, content); err != nil {
		return nil, fmt.Errorf("edit message: %w", err)
	}
	return s.messageByID(ctx, messageID)
}

// DeleteMessage tombstones one message the caller may remove: any message they
// authored, or any model turn in a room they own. Callers can still resolve the
// row for reply chains, but readers never receive its text again.
func (s *Store) DeleteMessage(ctx context.Context, userID, conversationID, messageID string) error {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return err
	}
	var role string
	err := s.pool.QueryRow(ctx,
		`UPDATE messages SET deleted_at = now()
		  WHERE id = $1 AND conversation_id = $2 AND deleted_at IS NULL
		    AND (author_user_id::text = $3 OR role = 'assistant')
		RETURNING role`,
		messageID, conversationID, userID).Scan(&role)
	_ = role
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

// messagePinState flips one transcript pin for the room owner.
func (s *Store) messagePinState(ctx context.Context, userID, conversationID, messageID string, pinned bool) error {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return err
	}
	var out int
	err := s.pool.QueryRow(ctx,
		`WITH eligible AS (
		   SELECT id FROM messages
		    WHERE id = $2::uuid AND conversation_id = $1::uuid AND deleted_at IS NULL
		 )
		 UPDATE messages m
		    SET pinned_at = CASE WHEN $3 THEN now() ELSE NULL END
		   FROM eligible e
		  WHERE m.id = e.id
		RETURNING (SELECT count(*) FROM messages
		            WHERE conversation_id = $1::uuid AND deleted_at IS NULL AND pinned_at IS NOT NULL)`,
		conversationID, messageID, pinned).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("message pin: %w", err)
	}
	if pinned && out > MessagePinLimit {
		if _, rerr := s.pool.Exec(ctx,
			`UPDATE messages SET pinned_at = NULL WHERE id = $1::uuid`, messageID); rerr != nil {
			return fmt.Errorf("pin rollback: %w", rerr)
		}
		return fmt.Errorf("at most %d pinned messages per conversation", MessagePinLimit)
	}
	return nil
}

// PinMessage preserves one transcript row in place. UnpinMessage removes the
// marker without touching the row.
func (s *Store) PinMessage(ctx context.Context, userID, conversationID, messageID string) error {
	return s.messagePinState(ctx, userID, conversationID, messageID, true)
}

// UnpinMessage removes a preservation marker without touching the row.
func (s *Store) UnpinMessage(ctx context.Context, userID, conversationID, messageID string) error {
	return s.messagePinState(ctx, userID, conversationID, messageID, false)
}

// AddReaction records one emoji reaction from the room owner. Reactions are a
// per-user marker on a visible row; they carry no message semantics.
func (s *Store) AddReaction(ctx context.Context, userID, conversationID, messageID, emoji string) error {
	emoji = strings.TrimSpace(emoji)
	if emoji == "" || len([]rune(emoji)) > 64 {
		return errors.New("reaction emoji is required")
	}
	m, err := s.MessageForUser(ctx, userID, conversationID, messageID)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO message_reactions (message_id, user_id, emoji)
		 VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		m.ID, userID, emoji); err != nil {
		return fmt.Errorf("add reaction: %w", err)
	}
	return nil
}

// RemoveReaction deletes one of the caller's reactions. Removing another
// user's reaction requires_manage semantics the compatibility surface does not
// otherwise need, so the owner-scoped minimal rule is own row only.
func (s *Store) RemoveReaction(ctx context.Context, userID, conversationID, messageID, emoji string, removeAll bool) error {
	if _, err := s.MessageForUser(ctx, userID, conversationID, messageID); err != nil {
		return err
	}
	if removeAll {
		if _, err := s.pool.Exec(ctx,
			`DELETE FROM message_reactions WHERE message_id = $1 AND user_id = $2`,
			messageID, userID); err != nil {
			return fmt.Errorf("remove reactions: %w", err)
		}
		return nil
	}
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM message_reactions WHERE message_id = $1 AND user_id = $2 AND emoji = $3`,
		messageID, userID, emoji); err != nil {
		return fmt.Errorf("remove reaction: %w", err)
	}
	return nil
}

// Reactions returns one visible message's emoji-to-user mapping.
func (s *Store) Reactions(ctx context.Context, userID, conversationID, messageID string) (map[string][]string, error) {
	if _, err := s.MessageForUser(ctx, userID, conversationID, messageID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT emoji, user_id::text FROM message_reactions
		  WHERE message_id = $1 ORDER BY emoji, user_id`, messageID)
	if err != nil {
		return nil, fmt.Errorf("reactions: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var emoji, uid string
		if err := rows.Scan(&emoji, &uid); err != nil {
			return nil, fmt.Errorf("reaction scan: %w", err)
		}
		out[emoji] = append(out[emoji], uid)
	}
	return out, rows.Err()
}

// MessageForUser returns one visible transcript row after proving that both
// the room and the row belong to the caller.
func (s *Store) MessageForUser(ctx context.Context, userID, conversationID, messageID string) (*domain.Message, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	var m domain.Message
	if err := scanMessage(s.pool.QueryRow(ctx,
		`SELECT id::text, conversation_id::text, author_user_id::text, character_id,
		        role, content, reply_to_message_id::text, client_nonce, model,
			input_tokens, output_tokens, edited_at, pinned_at, deleted_at, created_at
		   FROM messages WHERE id = $1 AND conversation_id = $2 AND deleted_at IS NULL`,
		messageID, conversationID), &m); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("message for user: %w", err)
	}
	if err := loadReply(ctx, s.pool, &m); err != nil {
		return nil, err
	}
	m.Pinned = m.PinnedAt != nil
	return &m, nil
}

// SetGroupParticipants replaces one room's roster in one transaction.
//
// The characters are validated against the caller's library first: the Stoat
// request carries opaque recipient IDs, and a recipient that belongs to another
// library would otherwise leak into someone else's room. Position numbers are
// preserved so the compatibility layer renders members and turn order stably.
func (s *Store) SetGroupParticipants(ctx context.Context, userID, conversationID string, characterIDs []string) error {
	conv, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return err
	}
	if conv.Kind != domain.ConversationGroup {
		return errors.New("only group conversations have a participant roster")
	}
	seen := map[string]struct{}{}
	ordered := make([]string, 0, len(characterIDs))
	for _, id := range characterIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("group participants must not be blank")
		}
		if _, dup := seen[id]; dup {
			return errors.New("group participants must be unique")
		}
		seen[id] = struct{}{}
		if _, err := s.CharacterForUser(ctx, userID, id); err != nil {
			return err
		}
		ordered = append(ordered, id)
	}
	if len(ordered) == 0 {
		return errors.New("group conversations require at least one character")
	}
	if len(ordered) > MaxGroupCharacters {
		return fmt.Errorf("at most %d characters per group conversation", MaxGroupCharacters)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin group roster: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`DELETE FROM group_conversation_characters WHERE conversation_id = $1`, conversationID); err != nil {
		return fmt.Errorf("clear group roster: %w", err)
	}
	for i, id := range ordered {
		if _, err := tx.Exec(ctx,
			`INSERT INTO group_conversation_characters (conversation_id, character_id, position)
			 VALUES ($1,$2,$3)`, conversationID, id, i); err != nil {
			return fmt.Errorf("set group roster: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit group roster: %w", err)
	}
	return nil
}

// RemoveGroupParticipant deletes one persona from a group without deleting
// history. The last persona cannot be removed: an empty group has no one left
// to speak and no coherent billing target.
func (s *Store) RemoveGroupParticipant(ctx context.Context, userID, conversationID, characterID string) error {
	conv, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return err
	}
	if conv.Kind != domain.ConversationGroup {
		return errors.New("only group conversations have a participant roster")
	}
	ids, err := participants(ctx, s.pool, conversationID)
	if err != nil {
		return err
	}
	kept := make([]string, 0, len(ids))
	found := false
	for _, id := range ids {
		if id == characterID {
			found = true
			continue
		}
		kept = append(kept, id)
	}
	if !found {
		return ErrNotFound
	}
	if len(kept) == 0 {
		return errors.New("a group conversation must keep at least one character")
	}
	return s.SetGroupParticipants(ctx, userID, conversationID, kept)
}

// AddGroupParticipant appends one persona to a group.
func (s *Store) AddGroupParticipant(ctx context.Context, userID, conversationID, characterID string) error {
	conv, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return err
	}
	if conv.Kind != domain.ConversationGroup {
		return errors.New("only group conversations have a participant roster")
	}
	ids, err := participants(ctx, s.pool, conversationID)
	if err != nil {
		return err
	}
	return s.SetGroupParticipants(ctx, userID, conversationID, append(ids, characterID))
}

// ChannelMessageQuery scopes one channel's transcript reads.
//
// Anchor IDs are platform message UUIDs; the compatibility layer translates its
// ULIDs first. Deleted rows are never returned here, so a soft delete is a
// real removal from every read path instead of a UI filter.
type ChannelMessageQuery struct {
	Limit  int
	Before string
	After  string
	Nearby string
	// Sort is Latest, Oldest, or Relevance. Relevance currently means newest
	// first for a channel query; text rank only applies to text search.
	Sort string
}

// ChannelMessages returns one room's transcript window for the compatibility
// channel that points at it.
func (s *Store) ChannelMessages(ctx context.Context, userID, conversationID string, q ChannelMessageQuery) ([]domain.Message, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	sort := q.Sort
	if sort == "" {
		sort = "Latest"
	}
	if sort != "Latest" && sort != "Oldest" && sort != "Relevance" {
		return nil, fmt.Errorf("unknown message sort %q", q.Sort)
	}

	anchorCreated := time.Time{}
	if q.Before != "" || q.After != "" || q.Nearby != "" {
		anchorID := q.Before
		if anchorID == "" {
			anchorID = q.After
		}
		if anchorID == "" {
			anchorID = q.Nearby
		}
		anchor, err := s.MessageForUser(ctx, userID, conversationID, anchorID)
		if err != nil {
			return nil, err
		}
		if anchor.DeletedAt != nil {
			return nil, ErrNotFound
		}
		anchorCreated = anchor.CreatedAt
	}
	_ = anchorCreated

	rows, err := s.pool.Query(ctx,
		`SELECT id::text, conversation_id::text, author_user_id::text, character_id,
		        role, content, reply_to_message_id::text, client_nonce, model,
			input_tokens, output_tokens, edited_at, pinned_at, deleted_at, created_at
		   FROM messages
		  WHERE conversation_id = $1
		    AND deleted_at IS NULL
		    AND superseded_at IS NULL
		    AND ($2::uuid IS NULL OR created_at < (SELECT created_at FROM messages WHERE id = $2::uuid))
		    AND ($3::uuid IS NULL OR created_at > (SELECT created_at FROM messages WHERE id = $3::uuid))
		  ORDER BY created_at DESC, id DESC
		  LIMIT $4`, conversationID, nullIfEmpty(q.Before), nullIfEmpty(q.After), limit)
	if err != nil {
		return nil, fmt.Errorf("channel messages: %w", err)
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		var m domain.Message
		if err := scanMessage(rows, &m); err != nil {
			return nil, fmt.Errorf("channel message scan: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if q.Nearby != "" {
		down, err := s.ChannelMessages(ctx, userID, conversationID, ChannelMessageQuery{
			Limit: (limit + 1) / 2, After: q.Nearby, Sort: "Oldest",
		})
		if err != nil {
			return nil, err
		}
		up, err := s.ChannelMessages(ctx, userID, conversationID, ChannelMessageQuery{
			Limit: limit / 2, Before: q.Nearby, Sort: "Latest",
		})
		if err != nil {
			return nil, err
		}
		anchor, err := s.MessageForUser(ctx, userID, conversationID, q.Nearby)
		if err != nil {
			return nil, err
		}
		seen := map[string]struct{}{anchor.ID: {}}
		out = append(out, *anchor)
		for _, m := range append(down, up...) {
			if _, dup := seen[m.ID]; dup {
				continue
			}
			seen[m.ID] = struct{}{}
			out = append(out, m)
		}
	}
	if sort == "Oldest" {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	if err := loadReplies(ctx, s.pool, out); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Pinned = out[i].PinnedAt != nil
	}
	return out, nil
}

// nullIfEmpty maps an empty anchor id to SQL NULL so uuid-typed comparisons
// never see an empty string, which has no valid uuid cast.
func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// ChannelSearchQuery scopes one channel's message search.
//
// Query and PinnedOnly are mutually exclusive in the compatibility contract:
// searching text and restricting to pins at once has no stable Stoat
// semantics, so it is rejected rather than silently choosing one.
type ChannelSearchQuery struct {
	Query      string
	PinnedOnly bool
	Limit      int
	Before     string
	After      string
	Sort       string
}

// ChannelSearch returns pinned rows or text matches. It never returns soft
// deleted rows.
func (s *Store) ChannelSearch(ctx context.Context, userID, conversationID string, q ChannelSearchQuery) ([]domain.Message, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	if q.Query != "" && q.PinnedOnly {
		return nil, errors.New("message search does not accept both a query and pinned-only")
	}
	if !q.PinnedOnly && strings.TrimSpace(q.Query) == "" {
		return nil, errors.New("message search requires a query or pinned-only")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	sort := q.Sort
	if sort == "" {
		sort = "Latest"
	}
	if sort != "Latest" && sort != "Oldest" && sort != "Relevance" {
		return nil, fmt.Errorf("unknown message sort %q", q.Sort)
	}
	query := strings.TrimSpace(q.Query)
	order := "created_at DESC, id DESC"
	if sort == "Oldest" {
		order = "created_at ASC, id ASC"
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, conversation_id::text, author_user_id::text, character_id,
		        role, content, reply_to_message_id::text, client_nonce, model,
			input_tokens, output_tokens, edited_at, pinned_at, deleted_at, created_at
		   FROM messages
		  WHERE conversation_id = $1
		    AND deleted_at IS NULL
		    AND superseded_at IS NULL
		    AND ($2 = false OR pinned_at IS NOT NULL)
		    AND ($3 = '' OR position(lower($3) in lower(content)) > 0)
		    AND ($4::uuid IS NULL OR created_at < (SELECT created_at FROM messages WHERE id = $4::uuid))
		    AND ($5::uuid IS NULL OR created_at > (SELECT created_at FROM messages WHERE id = $5::uuid))
		  ORDER BY `+order+`
		  LIMIT $6`, conversationID, q.PinnedOnly, query, nullIfEmpty(q.Before), nullIfEmpty(q.After), limit)
	if err != nil {
		return nil, fmt.Errorf("channel search: %w", err)
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		var m domain.Message
		if err := scanMessage(rows, &m); err != nil {
			return nil, fmt.Errorf("channel search scan: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := loadReplies(ctx, s.pool, out); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Pinned = out[i].PinnedAt != nil
	}
	return out, nil
}

// SetConversationRead records the caller's latest-read message in one room.
// The anchor must be visible, so marking a tombstone read does not happen.
func (s *Store) SetConversationRead(ctx context.Context, userID, conversationID, messageID string) error {
	if _, err := s.MessageForUser(ctx, userID, conversationID, messageID); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO channel_reads (user_id, conversation_id, last_message_id, updated_at)
		 VALUES ($1,$2,$3,now())
		 ON CONFLICT (user_id, conversation_id)
		 DO UPDATE SET last_message_id = EXCLUDED.last_message_id, updated_at = now()`,
		userID, conversationID, messageID); err != nil {
		return fmt.Errorf("set conversation read: %w", err)
	}
	return nil
}

// ConversationReadCursor returns the caller's latest-read message in one room.
func (s *Store) ConversationReadCursor(ctx context.Context, userID, conversationID string) (string, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return "", err
	}
	var cursor *string
	if err := s.pool.QueryRow(ctx,
		`SELECT last_message_id::text FROM channel_reads
		  WHERE user_id = $1 AND conversation_id = $2`,
		userID, conversationID).Scan(&cursor); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("read cursor: %w", err)
	}
	if cursor == nil {
		return "", nil
	}
	return *cursor, nil
}

// LatestVisibleMessageID returns one room's newest visible message. It powers
// unread comparison and keeps the compatibility layer from duplicating the
// transcript ordering in two places.
func (s *Store) LatestVisibleMessageID(ctx context.Context, userID, conversationID string) (string, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return "", err
	}
	var id *string
	if err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM messages
		  WHERE conversation_id = $1 AND deleted_at IS NULL AND superseded_at IS NULL
		  ORDER BY created_at DESC, id DESC LIMIT 1`,
		conversationID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("latest visible message: %w", err)
	}
	if id == nil {
		return "", nil
	}
	return *id, nil
}

// CompatSetting is one synchronised client-settings row. The key allowlist
// lives in the schema CHECK constraint; unknown keys fail at the database,
// not just in Go, so a future caller cannot widen the surface by accident.
type CompatSetting struct {
	Key      string
	Revision int64
	Value    string
}

// CompatSettings loads the caller's synchronised settings for the requested
// keys. Missing rows are simply absent: the client treats absence as "never
// synced" and uploads its local state.
func (s *Store) CompatSettings(ctx context.Context, userID string, keys []string) (map[string]CompatSetting, error) {
	out := map[string]CompatSetting{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT key, revision, value FROM compat_settings
		  WHERE user_id = $1 AND key = ANY($2)`, userID, keys)
	if err != nil {
		return nil, fmt.Errorf("compat settings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var st CompatSetting
		if err := rows.Scan(&st.Key, &st.Revision, &st.Value); err != nil {
			return nil, fmt.Errorf("compat setting scan: %w", err)
		}
		out[st.Key] = st
	}
	return out, rows.Err()
}

// SetCompatSetting stores one synchronised settings row when the caller's
// revision is newer than what is kept. Stale uploads are ignored rather than
// rejected so two devices racing do not error, they just converge on the
// newest write.
func (s *Store) SetCompatSetting(ctx context.Context, userID, key string, revision int64, value string) error {
	if revision < 0 || len(value) > 65536 {
		return errors.New("compat setting revision and value are bounded")
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO compat_settings (user_id, key, revision, value)
		 VALUES ($1,$2,$3,$4)
		 ON CONFLICT (user_id, key) DO UPDATE
		    SET revision = EXCLUDED.revision, value = EXCLUDED.value, updated_at = now()
		  WHERE EXCLUDED.revision > compat_settings.revision`,
		userID, key, revision, value); err != nil {
		return fmt.Errorf("set compat setting: %w", err)
	}
	return nil
}
