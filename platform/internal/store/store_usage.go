package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mst/charplatform/internal/domain"
)

// Limits on a hand-written memory card.
//
// Deliberately tight. A card is a sentence the user chose to keep; anything
// approaching a paragraph is the transcript's job, and the L1 cap exists to
// bound how much of the window the working layer can take.
const maxUserMemoryRunes = 400

// Errors a client can be shown directly, distinguished from storage failures so
// the API answers 400 rather than 500 for a card that was merely too long.
var (
	ErrEmptyMemory   = errors.New("a memory cannot be empty")
	ErrMemoryTooLong = fmt.Errorf("a memory cannot be longer than %d characters", maxUserMemoryRunes)
	ErrBadMemoryKind = errors.New("kind must be fact, summary, trait or triple")
)

// Today returns the current UTC day key used for daily usage rows.
func Today() string { return time.Now().UTC().Format("2006-01-02") }

// UsageForDay loads (or lazily creates) today's usage row for a user.
func (s *Store) UsageForDay(ctx context.Context, userID string, day string) (*domain.DailyUsage, error) {
	var u domain.DailyUsage
	err := s.pool.QueryRow(ctx,
		`SELECT user_id::text, day::text, turns_used, heavy_turns_used, checkpoints_seen, session_budget
		 FROM daily_usage WHERE user_id = $1 AND day = $2`, userID, day,
	).Scan(&u.UserID, &u.Day, &u.TurnsUsed, &u.HeavyTurnsUsed, &u.CheckpointsSeen, &u.SessionBudget)
	if errors.Is(err, pgx.ErrNoRows) {
		_, err := s.pool.Exec(ctx,
			`INSERT INTO daily_usage (user_id, day) VALUES ($1,$2) ON CONFLICT DO NOTHING`, userID, day)
		if err != nil {
			return nil, fmt.Errorf("init usage: %w", err)
		}
		return &domain.DailyUsage{UserID: userID, Day: day}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("usage lookup: %w", err)
	}
	return &u, nil
}

// IncrementTurn atomically records a consumed turn and returns the new counts.
func (s *Store) IncrementTurn(ctx context.Context, userID, day string, heavy bool) (*domain.DailyUsage, error) {
	heavyInc := 0
	if heavy {
		heavyInc = 1
	}
	var u domain.DailyUsage
	err := s.pool.QueryRow(ctx,
		`INSERT INTO daily_usage (user_id, day, turns_used, heavy_turns_used)
		 VALUES ($1,$2,1,$3)
		 ON CONFLICT (user_id, day) DO UPDATE
		   SET turns_used = daily_usage.turns_used + 1,
		       heavy_turns_used = daily_usage.heavy_turns_used + $3
		 RETURNING user_id::text, day::text, turns_used, heavy_turns_used, checkpoints_seen, session_budget`,
		userID, day, heavyInc,
	).Scan(&u.UserID, &u.Day, &u.TurnsUsed, &u.HeavyTurnsUsed, &u.CheckpointsSeen, &u.SessionBudget)
	if err != nil {
		return nil, fmt.Errorf("increment turn: %w", err)
	}
	return &u, nil
}

// GrantSessionBudget tops up the in-session budget after an ad checkpoint.
func (s *Store) GrantSessionBudget(ctx context.Context, userID, day string, turns int, checkpoint bool) (*domain.DailyUsage, error) {
	cpInc := 0
	if checkpoint {
		cpInc = 1
	}
	var u domain.DailyUsage
	err := s.pool.QueryRow(ctx,
		`INSERT INTO daily_usage (user_id, day, session_budget, checkpoints_seen)
		 VALUES ($1,$2,$3,$4)
		 ON CONFLICT (user_id, day) DO UPDATE
		   SET session_budget = daily_usage.session_budget + $3,
		       checkpoints_seen = daily_usage.checkpoints_seen + $4
		 RETURNING user_id::text, day::text, turns_used, heavy_turns_used, checkpoints_seen, session_budget`,
		userID, day, turns, cpInc,
	).Scan(&u.UserID, &u.Day, &u.TurnsUsed, &u.HeavyTurnsUsed, &u.CheckpointsSeen, &u.SessionBudget)
	if err != nil {
		return nil, fmt.Errorf("grant budget: %w", err)
	}
	return &u, nil
}

// SpendSessionBudget consumes one unit of session budget, reporting whether it
// actually got one.
//
// The guard belongs in the WHERE clause, not just the SET: the gate reads the
// balance and then calls this in a separate statement, so concurrent turns can
// all observe budget > 0 and each take the free branch. RowsAffected is what
// tells the caller whether a unit was really consumed.
func (s *Store) SpendSessionBudget(ctx context.Context, userID, day string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE daily_usage SET session_budget = session_budget - 1
		 WHERE user_id = $1 AND day = $2 AND session_budget > 0`,
		userID, day)
	if err != nil {
		return false, fmt.Errorf("spend session budget: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ErrEarnCapped is returned when a bonus source has already been claimed the
// maximum number of times for the day.
var ErrEarnCapped = errors.New("earn source capped for today")

// ErrRateLimited is returned when a caller has used up a daily allowance for a
// rate-limited action, such as importing cards.
var ErrRateLimited = errors.New("daily limit reached")

// ClaimEarn atomically consumes one daily claim for a bonus source and returns
// the claim number including this one.
//
// The counter and the cap live in one statement so two concurrent requests
// cannot both observe claims < limit. Without this, `source: streak` was an
// unlimited mint button: no idempotency key, no cap, no rate limit.
func (s *Store) ClaimEarn(ctx context.Context, userID, day, source string, limit int) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`INSERT INTO daily_earn_caps (user_id, day, source, claims)
		 VALUES ($1, $2, $3, 1)
		 ON CONFLICT (user_id, day, source) DO UPDATE
		   SET claims = daily_earn_caps.claims + 1
		 WHERE daily_earn_caps.claims < $4
		 RETURNING claims`,
		userID, day, source, limit,
	).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrEarnCapped
	}
	if err != nil {
		return 0, fmt.Errorf("claim earn: %w", err)
	}
	return n, nil
}

// MarkStreakClaimed records today's streak claim, reporting whether this call
// was the one that took it. The answer comes from RETURNING rather than from
// RowsAffected, because `INSERT .. ON CONFLICT DO UPDATE .. WHERE false`
// affects no row and that is indistinguishable from "inserted but reported
// zero" at the Exec level.
func (s *Store) MarkStreakClaimed(ctx context.Context, userID, day string) (bool, error) {
	var took bool
	err := s.pool.QueryRow(ctx,
		`INSERT INTO daily_streaks (user_id, day, claimed)
		 VALUES ($1, $2, true)
		 ON CONFLICT (user_id, day) DO UPDATE SET claimed = true
		 WHERE daily_streaks.claimed = false
		 RETURNING true`,
		userID, day).Scan(&took)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mark streak claimed: %w", err)
	}
	return took, nil
}

// ReleaseEarnClaim gives back a claim taken by ClaimEarn. Used when the
// credit it guarded then failed, so the user is not silently charged a claim
// they never received a reward for.
func (s *Store) ReleaseEarnClaim(ctx context.Context, userID, day, source string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE daily_earn_caps SET claims = greatest(claims - 1, 0)
		 WHERE user_id = $1 AND day = $2 AND source = $3`, userID, day, source)
	return err
}

// ReleaseStreakClaim undoes MarkStreakClaimed after a failed credit.
func (s *Store) ReleaseStreakClaim(ctx context.Context, userID, day string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE daily_streaks SET claimed = false WHERE user_id = $1 AND day = $2`, userID, day)
	return err
}

// --- Conversations and messages ------------------------------------------

// MaxGroupCharacters bounds one billable group turn. Each respondent runs the
// configured chat model, so without a cap a small group could fan out into a
// long, expensive sequential generation. Five named characters is enough for a
// room; larger scenes belong in multiple rooms.
const MaxGroupCharacters = 5

// normalizeConversationKind keeps the legacy direct shape when nothing says
// otherwise, but never lets a group row exist without an explicit marker.
func normalizeConversationKind(kind string) (string, error) {
	switch kind {
	case "":
		return domain.ConversationDirect, nil
	case domain.ConversationDirect, domain.ConversationGroup:
		return kind, nil
	default:
		return "", fmt.Errorf("unknown conversation kind %q", kind)
	}
}

// CreateConversation inserts a direct conversation, or a group conversation
// when CharacterIDs are supplied.
//
// Direct is the pre-existing shape: at most one CharacterID and no roster.
// Group inserts the participants in one transaction so a half-created room can
// never be left behind. Character ownership is checked by the caller before any
// write.
//
// A direct conversation is seeded with the character's own greeting, so opening
// one lands in a scene instead of an empty box. Seeding here rather than at each
// call site is the point: there are seven ways into this function, and a
// character chat with nothing in it looks broken in a way that is easy to miss
// until a reader has already typed their first message.
func (s *Store) CreateConversation(ctx context.Context, c *domain.Conversation) error {
	kind, err := normalizeConversationKind(c.Kind)
	if err != nil {
		return err
	}
	c.Kind = kind
	if len(c.CharacterIDs) > 0 && c.CharacterID != nil {
		return errors.New("conversation: character_id and character_ids are mutually exclusive")
	}
	if kind == domain.ConversationGroup && c.CharacterID != nil {
		return errors.New("conversation: group conversations use character_ids")
	}
	if kind == domain.ConversationDirect && len(c.CharacterIDs) > 0 {
		return errors.New("conversation: direct conversations cannot have character_ids")
	}
	if kind == domain.ConversationGroup && len(c.CharacterIDs) == 0 {
		return errors.New("conversation: group conversations require at least one character")
	}
	if len(c.CharacterIDs) > MaxGroupCharacters {
		return fmt.Errorf("conversation: at most %d characters per group", MaxGroupCharacters)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin conversation: %w", err)
	}
	defer tx.Rollback(ctx)

	// Ownership of every referenced character, checked here rather than only in
	// the handler.
	//
	// This is the chokepoint every caller passes through -- the direct-chat route,
	// the group route and the implicit conversation the completions endpoint
	// creates when a client sends none. Checking in the handlers left the implicit
	// path unchecked entirely, and that was enough: naming someone else's
	// character UUID in a create request seeded the new conversation with that
	// card's private `first_mes`, which is a deterministic read of another
	// account's card prose one UUID at a time.
	//
	// Enforcing it in the store means a new caller cannot forget. The handler
	// checks too, but only to answer 404 rather than 500.
	referenced := c.CharacterIDs
	if c.CharacterID != nil {
		referenced = append([]string{*c.CharacterID}, referenced...)
	}
	for _, id := range referenced {
		if err := s.CharacterUsableBy(ctx, c.UserID, id); err != nil {
			return err
		}
	}

	if err := tx.QueryRow(ctx,
		`INSERT INTO conversations (id, user_id, character_id, kind, title, model)
		 VALUES ($1,$2,$3,$4,$5,$6) RETURNING created_at, updated_at`,
		c.ID, c.UserID, c.CharacterID, c.Kind, c.Title, c.Model,
	).Scan(&c.CreatedAt, &c.UpdatedAt); err != nil {
		return fmt.Errorf("create conversation: %w", err)
	}
	for i, characterID := range c.CharacterIDs {
		if _, err := tx.Exec(ctx,
			`INSERT INTO group_conversation_characters (conversation_id, character_id, position)
			 VALUES ($1,$2,$3)`,
			c.ID, characterID, i); err != nil {
			return fmt.Errorf("create group participants: %w", err)
		}
	}
	// A group has no single speaker, so there is no greeting to open with.
	if kind == domain.ConversationDirect && c.CharacterID != nil {
		if err := seedOpeningSceneTx(ctx, tx, c.ID, c.UserID, *c.CharacterID, c.OpeningSeed); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit conversation: %w", err)
	}
	return nil
}

// participants loads one conversation's roster in position order.
func participants(ctx context.Context, q pgxQuerier, conversationID string) ([]string, error) {
	rows, err := q.Query(ctx,
		`SELECT character_id FROM group_conversation_characters
		  WHERE conversation_id = $1 ORDER BY position, character_id`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("group participants: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var characterID string
		if err := rows.Scan(&characterID); err != nil {
			return nil, fmt.Errorf("group participant scan: %w", err)
		}
		out = append(out, characterID)
	}
	return out, rows.Err()
}

// pgxQuerier is the subset of pool and transaction query methods needed for
// participant reads. Naming the smaller interface says exactly what the helper
// touches, rather than pretending it needs a full store.
type pgxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ConversationParticipants lists a group room's characters in position order.
func (s *Store) ConversationParticipants(ctx context.Context, userID, conversationID string) ([]string, error) {
	conv, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	if conv.Kind == domain.ConversationDirect {
		if conv.CharacterID == nil {
			return nil, nil
		}
		return []string{*conv.CharacterID}, nil
	}
	return participants(ctx, s.pool, conversationID)
}

// Conversations lists a user's conversations, most recent first.
//
// Archived rooms are not navigation candidates: the archive tombstone keeps
// memory and audit rows reachable, but a deleted room should not reappear as a
// chat channel.
func (s *Store) Conversations(ctx context.Context, userID string, limit int) ([]domain.Conversation, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, user_id::text, character_id, kind, title, model, created_at, updated_at,
		        parent_conversation_id::text, branch_root_id::text, branched_at_message_id::text, branch_label
		 FROM conversations WHERE user_id = $1 AND archived_at IS NULL ORDER BY updated_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("conversations: %w", err)
	}
	defer rows.Close()
	out := []domain.Conversation{}
	for rows.Next() {
		var c domain.Conversation
		if err := rows.Scan(&c.ID, &c.UserID, &c.CharacterID, &c.Kind, &c.Title, &c.Model, &c.CreatedAt, &c.UpdatedAt,
			&c.ParentConversationID, &c.BranchRootID, &c.BranchedAtMessageID, &c.BranchLabel); err != nil {
			return nil, fmt.Errorf("conversation scan: %w", err)
		}
		if c.Kind == domain.ConversationGroup {
			ids, err := participants(ctx, s.pool, c.ID)
			if err != nil {
				return nil, err
			}
			c.CharacterIDs = ids
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddMessage appends a message to one of the caller's live conversations.
//
// The userID is part of the write contract, not just the read contract: it
// lets the store assign human turns to the account owner and refuse archived
// rooms at write time instead of letting appends silently pile up where no UI
// can ever read them again.
//
// Reply links are stored atomically with the message. A message without its
// declared replies would render a dangling quote and then permanently lose the
// relation if the second statement failed.
func (s *Store) AddMessage(ctx context.Context, userID string, m *domain.Message) error {
	conv, err := s.ConversationForUser(ctx, userID, m.ConversationID)
	if err != nil {
		return err
	}
	if m.Role == domain.RoleUser {
		m.AuthorUserID = &conv.UserID
		m.CharacterID = nil
	}
	if m.Role == domain.RoleAssistant && m.CharacterID == nil && conv.CharacterID != nil {
		charID := *conv.CharacterID
		m.CharacterID = &charID
	}
	if m.Role == domain.RoleAssistant && conv.Kind == domain.ConversationGroup && m.CharacterID == nil {
		return errors.New("group assistant turns require a character_id")
	}
	m.Content = strings.TrimSpace(m.Content)
	if m.Content == "" {
		return errors.New("message content is required")
	}
	seen := map[string]struct{}{}
	for i, target := range m.Replies {
		if strings.TrimSpace(target) == "" {
			return errors.New("message reply target is required")
		}
		if _, dup := seen[target]; dup {
			return errors.New("message reply targets must be unique")
		}
		seen[target] = struct{}{}
		_ = i
	}
	if len(m.Replies) > 5 {
		return errors.New("a message may reply to at most five messages")
	}

	// Idempotency is a read, not a constraint violation, from the caller's
	// point of view: repeating a send with the same key returns the original
	// row rather than storing a second transcript turn.
	if m.ClientNonce != nil && strings.TrimSpace(*m.ClientNonce) != "" {
		var existingID string
		err := s.pool.QueryRow(ctx,
			`SELECT id::text FROM messages WHERE conversation_id = $1 AND client_nonce = $2`,
			m.ConversationID, m.ClientNonce).Scan(&existingID)
		if err == nil {
			loaded, loadErr := s.messageByID(ctx, existingID)
			if loadErr != nil {
				return loadErr
			}
			*m = *loaded
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("idempotency lookup: %w", err)
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin message: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx,
		`INSERT INTO messages (id, conversation_id, author_user_id, character_id, role, content,
		                       reply_to_message_id, client_nonce, model, input_tokens, output_tokens,
				       edited_at, pinned_at)
		 VALUES ($1,$2,$3,$4,$5,$6,NULL,$7,$8,$9,$10,$11,$12) RETURNING created_at`,
		m.ID, m.ConversationID, m.AuthorUserID, m.CharacterID, m.Role, m.Content,
		m.ClientNonce, m.Model, m.InputTokens, m.OutputTokens,
		m.EditedAt, m.PinnedAt,
	).Scan(&m.CreatedAt); err != nil {
		return fmt.Errorf("add message: %w", err)
	}
	for position, target := range m.Replies {
		var targetConv string
		if err := tx.QueryRow(ctx,
			`SELECT conversation_id::text FROM messages WHERE id = $1 AND deleted_at IS NULL`,
			target).Scan(&targetConv); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("reply target lookup: %w", err)
		}
		if targetConv != m.ConversationID {
			return errors.New("message replies must stay in the same conversation")
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO message_reply_links (message_id, target_message_id, position)
			 VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
			m.ID, target, position); err != nil {
			return fmt.Errorf("reply link: %w", err)
		}
	}
	if _, err := tx.Exec(ctx,
		`UPDATE conversations SET updated_at = now() WHERE id = $1`, m.ConversationID); err != nil {
		return fmt.Errorf("touch conversation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit message: %w", err)
	}
	return nil
}

// ConversationForUser loads a live conversation only if it belongs to the user.
//
// Every conversation lookup must go through this rather than a bare id query:
// the client supplies metadata.conversation_id, and an unscoped read let any
// authenticated user read (and append to) any transcript by UUID. Archived
// rooms are treated as absent here as well as in lists, so a deleted channel
// cannot be revived through a deep link.
func (s *Store) ConversationForUser(ctx context.Context, userID, conversationID string) (*domain.Conversation, error) {
	var c domain.Conversation
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, character_id, kind, title, model, created_at, updated_at,
		        parent_conversation_id::text, branch_root_id::text, branched_at_message_id::text, branch_label
		 FROM conversations WHERE id = $1 AND user_id = $2 AND archived_at IS NULL`,
		conversationID, userID,
	).Scan(&c.ID, &c.UserID, &c.CharacterID, &c.Kind, &c.Title, &c.Model, &c.CreatedAt, &c.UpdatedAt,
		&c.ParentConversationID, &c.BranchRootID, &c.BranchedAtMessageID, &c.BranchLabel)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("conversation for user: %w", err)
	}
	if c.Kind == domain.ConversationGroup {
		ids, err := participants(ctx, s.pool, c.ID)
		if err != nil {
			return nil, err
		}
		c.CharacterIDs = ids
	}
	return &c, nil
}

// UpdateConversation renames or re-models one live room. Ownership and archive
// state are checked first, so a client cannot edit a stranger's transcript by
// UUID or resurrect an archived room.
// SetConversationModel pins a chat to one model.
//
// It is separate from UpdateConversation because the title and the model are not
// edited together: a client renaming a chat must not clear the model someone
// deliberately chose, and choosing a model must not require knowing the title.
// An empty model clears the pin and returns the chat to the deployment default.
func (s *Store) SetConversationModel(ctx context.Context, userID, conversationID, model string) error {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return err
	}
	model = strings.TrimSpace(model)
	if len([]rune(model)) > 120 {
		return errors.New("model name is too long")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE conversations SET model = $3, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND archived_at IS NULL`,
		conversationID, userID, model)
	if err != nil {
		return fmt.Errorf("set conversation model: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateConversation(ctx context.Context, userID, conversationID, title, model string) (*domain.Conversation, error) {
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("conversation title is required")
	}
	if len([]rune(title)) > 100 {
		return nil, errors.New("conversation title is limited to 100 characters")
	}
	conv, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	conv.Title = title
	if model != "" {
		conv.Model = model
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE conversations SET title = $3, model = $4, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND archived_at IS NULL`,
		conversationID, userID, conv.Title, conv.Model)
	if err != nil {
		return nil, fmt.Errorf("update conversation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return conv, nil
}

// ArchiveConversation removes a room from navigation without purging its
// transcript. Memory cards keep their conversation link for audit, so deleting
// the rows would trade one kind of data loss for another.
func (s *Store) ArchiveConversation(ctx context.Context, userID, conversationID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE conversations SET archived_at = now(), updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND archived_at IS NULL`,
		conversationID, userID)
	if err != nil {
		return fmt.Errorf("archive conversation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Messages returns a conversation's visible messages in chronological order.
//
// Soft-deleted rows are excluded from transcripts. Reply links are materialized
// so a reply chain can render without a per-message lookup.
func (s *Store) Messages(ctx context.Context, conversationID string, limit int) ([]domain.Message, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, conversation_id::text, author_user_id::text, character_id,
		        role, content, reply_to_message_id::text, client_nonce, model,
			input_tokens, output_tokens, edited_at, pinned_at, deleted_at, created_at
		 FROM messages
		 WHERE conversation_id = $1 AND deleted_at IS NULL AND superseded_at IS NULL
		 ORDER BY created_at ASC LIMIT $2`,
		conversationID, limit)
	if err != nil {
		return nil, fmt.Errorf("messages: %w", err)
	}
	defer rows.Close()
	out := []domain.Message{}
	for rows.Next() {
		var m domain.Message
		if err := scanMessage(rows, &m); err != nil {
			return nil, fmt.Errorf("message scan: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := loadReplies(ctx, s.pool, out); err != nil {
		return nil, err
	}
	return out, nil
}

// MessagesForUser returns a conversation's messages, refusing conversations
// the user does not own. This is the only read path handlers should use.
func (s *Store) MessagesForUser(ctx context.Context, userID, conversationID string, limit int) ([]domain.Message, error) {
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		return nil, err
	}
	return s.Messages(ctx, conversationID, limit)
}

// --- Memory cards --------------------------------------------------------

// ErrMissingSlotKey is returned when an L3 triple is offered without a slot.
// The unique index only covers rows whose slot_key is non-empty, so accepting
// such a row would write a fact the database cannot contradict-check.
var ErrMissingSlotKey = errors.New("memory card: L3 card requires a slot_key")

// CardOutcome reports what an upsert actually did, so callers can tell a new
// fact from a restatement of one they already hold.
type CardOutcome struct {
	Inserted     bool    // a new row was written
	Duplicate    bool    // the slot already held this exact value; nothing written
	SupersededID *string // the prior row this card replaced
	Retired      bool    // a prior row was retired in this call
}

// UpsertMemoryCard folds a card into the bi-temporal ledger (WS2 L3 fact
// versioning) and reports what happened.
//
// ObjectKey must already be normalised by the caller (lowercased, articles
// stripped). It is what makes "Berlin" and " the berlin. " compare equal, so a
// restatement is recognised as a duplicate rather than as a contradiction.
// Normalisation lives in memory-worker/relations.py; a caller writing from Go
// must apply the same rules.
//
// The slot decides the outcome, never the raw predicate: two phrasings of one
// relation ("lives in" / "moved to") collapse to one slot, so the second is
// recognised as a contradiction of the first rather than coexisting with it.
// A restatement of the same value is a no-op, not a new row. Multi-valued
// slots never retire anything, and neither does an inactive (historical) card.
func (s *Store) UpsertMemoryCard(ctx context.Context, c *domain.MemoryCard) (CardOutcome, error) {
	if c.Layer == "L3" && c.SlotKey == "" {
		return CardOutcome{}, ErrMissingSlotKey
	}

	// The unique index is the final arbiter of a slot, so a losing writer is
	// expected rather than exceptional: two goroutines can both read the slot
	// as vacant before either commits, and only one insert can win. Deadlocks
	// (40P01) are retried for the same reason -- they are a scheduling
	// accident, not a bad request. Re-reading lets the loser converge on the
	// winner's state instead of surfacing a constraint error to the caller.
	const attempts = 5
	for i := 0; i < attempts; i++ {
		out, err := s.upsertMemoryCardOnce(ctx, c)
		if err == nil {
			return out, nil
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23505", "40P01": // unique_violation, deadlock_detected
				c.SupersedesID = nil // recomputed on the next pass
				continue
			}
		}
		return out, err
	}
	return CardOutcome{}, fmt.Errorf(
		"upsert memory card: slot %q still contended after %d attempts", c.SlotKey, attempts)
}

func (s *Store) upsertMemoryCardOnce(ctx context.Context, c *domain.MemoryCard) (CardOutcome, error) {
	var out CardOutcome

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, fmt.Errorf("begin upsert: %w", err)
	}
	defer tx.Rollback(ctx)

	var priorID, priorObject *string
	var priorPinned bool
	var priorPinnedAt *time.Time
	if c.SlotKey != "" {
		// IS NOT DISTINCT FROM so a nil character_id matches a nil argument.
		// Deliberately no FOR UPDATE: locking the slot row first serialises
		// writers into a lock order that deadlocks against the insert below.
		// The unique index is the arbiter and the retry loop converges.
		err = tx.QueryRow(ctx,
			`SELECT id::text, object_key, pinned, pinned_at FROM memory_cards
			 WHERE user_id = $1 AND character_id IS NOT DISTINCT FROM $2
			   AND slot_key = $3 AND is_active = true
			 ORDER BY created_at DESC LIMIT 1`,
			c.UserID, c.CharacterID, c.SlotKey).Scan(&priorID, &priorObject, &priorPinned, &priorPinnedAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("find slot occupant: %w", err)
		}

		// Re-stating a value already held is not a contradiction.
		if priorID != nil && priorObject != nil && *priorObject == c.ObjectKey {
			out.Duplicate = true
			return out, tx.Commit(ctx)
		}
	}

	canRetire := priorID != nil && c.IsActive && !c.MultiValued
	if c.ObservedAt.IsZero() {
		c.ObservedAt = time.Now().UTC()
	}
	if priorPinned && canRetire {
		// A manual pin follows the fact: if the user deliberately pinned the
		// value being replaced, retirement must not silently unpin the new
		// current value.
		c.Pinned = true
		c.PinnedAt = priorPinnedAt
	}
	if canRetire {
		// Retire first, but without the superseded_by link: the unique index
		// forbids two active rows in one slot, so the old row has to go before
		// the new one lands. The link is written after the insert below,
		// because the FK target must already exist.
		if _, err := tx.Exec(ctx,
			`UPDATE memory_cards
			    SET is_active = false, valid_to = now(), updated_at = now()
			  WHERE id = $1`,
			*priorID); err != nil {
			return out, fmt.Errorf("retire superseded card: %w", err)
		}
		c.SupersedesID = priorID
		out.SupersededID = priorID
		out.Retired = true
	}

	err = tx.QueryRow(ctx,
		`INSERT INTO memory_cards
		   (id, user_id, character_id, conversation_id, layer, kind, subject, predicate, object,
		    content, confidence, is_active, pinned, pinned_at, source_message_id,
		    supersedes_id, slot_key, object_key, multi_valued,
		    valid_from, valid_to, observed_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19, now(),
		         CASE WHEN $12 THEN NULL ELSE now() END, $20)
		 RETURNING created_at, updated_at`,
		c.ID, c.UserID, c.CharacterID, c.ConversationID, c.Layer, c.Kind,
		c.Subject, c.Predicate, c.Object, c.Content, c.Confidence, c.IsActive, c.Pinned,
		c.PinnedAt, c.SourceMessageID, c.SupersedesID,
		c.SlotKey, c.ObjectKey, c.MultiValued, c.ObservedAt,
	).Scan(&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return out, fmt.Errorf("upsert memory card: %w", err)
	}
	out.Inserted = true

	// Now that the replacement exists, record the lineage on the retired row.
	if canRetire {
		if _, err := tx.Exec(ctx,
			`UPDATE memory_cards SET superseded_by = $2 WHERE id = $1`, *priorID, c.ID); err != nil {
			return out, fmt.Errorf("link superseded card: %w", err)
		}
	}

	return out, tx.Commit(ctx)
}

// FindActiveCard finds the current active triple for supersede targeting.
func (s *Store) FindActiveCard(ctx context.Context, userID, characterID, subject, predicate string) (*domain.MemoryCard, error) {
	var c domain.MemoryCard
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, character_id, conversation_id, layer, kind,
		        subject, predicate, object, content, confidence, is_active, pinned,
		        pinned_at, source_message_id::text, supersedes_id,
		        superseded_by, slot_key, object_key, multi_valued,
		        valid_from, valid_to, observed_at, created_at, updated_at
		 FROM memory_cards
		 WHERE user_id = $1 AND character_id = $2 AND subject = $3 AND predicate = $4
		   AND is_active = true
		 ORDER BY created_at DESC LIMIT 1`,
		userID, characterID, subject, predicate,
	).Scan(&c.ID, &c.UserID, &c.CharacterID, &c.ConversationID, &c.Layer, &c.Kind,
		&c.Subject, &c.Predicate, &c.Object, &c.Content, &c.Confidence, &c.IsActive,
		&c.Pinned, &c.PinnedAt, &c.SourceMessageID, &c.SupersedesID,
		&c.SupersededBy, &c.SlotKey, &c.ObjectKey, &c.MultiValued,
		&c.ValidFrom, &c.ValidTo, &c.ObservedAt, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find active card: %w", err)
	}
	return &c, nil
}

// MemoryCards lists active cards for a user, optionally scoped to a character.
//
// Character scoping still includes unscoped cards. A manually saved note is
// personal background rather than a fact about one persona, so hiding it from
// the character it was saved alongside would be data loss in the UI.
func (s *Store) MemoryCards(ctx context.Context, userID string, characterID *string, limit int) ([]domain.MemoryCard, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, user_id::text, character_id, conversation_id, layer, kind,
		        subject, predicate, object, content, confidence, is_active, pinned,
		        pinned_at, source_message_id::text, supersedes_id,
		        superseded_by, slot_key, object_key, multi_valued,
		        valid_from, valid_to, observed_at, created_at, updated_at
		 FROM memory_cards
		 WHERE user_id = $1 AND is_active = true
		   AND ($2::text IS NULL OR character_id = $2 OR character_id IS NULL)
		 ORDER BY created_at DESC LIMIT $3`, userID, characterID, limit)

	if err != nil {
		return nil, fmt.Errorf("memory cards: %w", err)
	}
	defer rows.Close()
	out := []domain.MemoryCard{}
	for rows.Next() {
		var c domain.MemoryCard
		if err := rows.Scan(&c.ID, &c.UserID, &c.CharacterID, &c.ConversationID, &c.Layer, &c.Kind,
			&c.Subject, &c.Predicate, &c.Object, &c.Content, &c.Confidence, &c.IsActive,
			&c.Pinned, &c.PinnedAt, &c.SourceMessageID, &c.SupersedesID,
			&c.SupersededBy, &c.SlotKey, &c.ObjectKey, &c.MultiValued,
			&c.ValidFrom, &c.ValidTo, &c.ObservedAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("memory card scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RecalledCard is a memory card plus its cosine distance to the query.
//
// The distance is carried rather than discarded because the ranking it produces
// is only the first stage: a cross-encoder reranker rescores the top N, and
// without the original distance there is no way to tell a confident miss from a
// borderline one.
type RecalledCard struct {
	domain.MemoryCard
	Distance float64
}

// RecallMemoryCards returns the active cards most similar to queryVec.
//
// This is the retrieval half of the memory system. Until it existed the only
// read path was MemoryCards, which is ORDER BY created_at DESC -- so
// memory_embeddings was written on every extraction and never read, and recall
// was effectively "whatever was written most recently".
//
// Scoping is per user and optionally per character, and retired cards are
// excluded here as well as by the slot invariant: a superseded fact must never
// be surfaced just because it is semantically close to the question. Unscoped
// cards (for example manually saved notes or conversation-wide summaries) are
// included in a character-scoped recall because personal background is not
// meaningfully owned by exactly one persona.
//
// queryVec is a pgvector literal such as "[0.1,0.2,...]"; passing the text form
// and casting avoids dragging a pgvector type dependency into the store for one
// call site.
func (s *Store) RecallMemoryCards(ctx context.Context, userID string, characterID *string,
	queryVec string, limit int) ([]RecalledCard, error) {
	if limit <= 0 {
		limit = 8
	}
	if queryVec == "" {
		return nil, errors.New("recall: empty query vector")
	}
	rows, err := s.pool.Query(ctx,
		`SELECT c.id::text, c.user_id::text, c.character_id, c.conversation_id, c.layer, c.kind,
		        c.subject, c.predicate, c.object, c.content, c.confidence, c.is_active,
		        c.pinned, c.pinned_at, c.source_message_id::text,
		        c.supersedes_id, c.superseded_by, c.slot_key, c.object_key, c.multi_valued,
		        c.valid_from, c.valid_to, c.created_at, c.updated_at,
		        (e.embedding <=> $4::vector) AS distance
		 FROM memory_cards c
		 JOIN memory_embeddings e ON e.card_id = c.id
		 WHERE c.user_id = $1 AND c.is_active
		   AND ($2::text IS NULL OR c.character_id = $2 OR c.character_id IS NULL)
		   AND e.embedding IS NOT NULL
		 ORDER BY e.embedding <=> $4::vector
		 LIMIT $3`, userID, characterID, limit, queryVec)
	if err != nil {
		return nil, fmt.Errorf("recall memory cards: %w", err)
	}
	defer rows.Close()
	out := []RecalledCard{}
	for rows.Next() {
		var c domain.MemoryCard
		var distance float64
		if err := rows.Scan(&c.ID, &c.UserID, &c.CharacterID, &c.ConversationID, &c.Layer, &c.Kind,
			&c.Subject, &c.Predicate, &c.Object, &c.Content, &c.Confidence, &c.IsActive,
			&c.Pinned, &c.PinnedAt, &c.SourceMessageID, &c.SupersedesID,
			&c.SupersededBy, &c.SlotKey, &c.ObjectKey, &c.MultiValued,
			&c.ValidFrom, &c.ValidTo, &c.CreatedAt, &c.UpdatedAt, &distance); err != nil {
			return nil, fmt.Errorf("recall memory card scan: %w", err)
		}
		out = append(out, RecalledCard{MemoryCard: c, Distance: distance})
	}
	return out, rows.Err()
}

// DeleteMemoryCard soft-deletes a card (user-facing erase, WS8). Deletion also
// clears the pin: an inactive card must never remain in a pinned surface.
func (s *Store) DeleteMemoryCard(ctx context.Context, userID, cardID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE memory_cards
		    SET is_active = false, pinned = false, pinned_at = NULL, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND is_active = true`, cardID, userID)
	if err != nil {
		return fmt.Errorf("delete memory card: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// Meter subtraction (WS-C): the embedding row and its bytes leave
	// the user's meter. A missing embedding (failed embed) still
	// releases the flat row allowance.
	if _, err := s.pool.Exec(ctx, `
SELECT bump_memory_bytes($1, -memory_card_bytes(content, e.card_id IS NOT NULL))
  FROM memory_cards c
  LEFT JOIN memory_embeddings e ON e.card_id = c.id
 WHERE c.id = $2`, userID, cardID); err != nil {
		// Metering must never fail a delete: log-level concern only.
		return nil
	}
	return nil
}

// MemoryUsage returns the account's metered bytes (WS-C).
func (s *Store) MemoryUsage(ctx context.Context, userID string) (int64, error) {
	var b int64
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(bytes, 0) FROM user_memory_bytes WHERE user_id = $1`,
		userID).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("memory usage: %w", err)
	}
	return b, nil
}

// CountMemoryCards reports a user's active card count (WS7 metering).
func (s *Store) CountMemoryCards(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM memory_cards WHERE user_id = $1 AND is_active = true`, userID).Scan(&n)
	return n, err
}

// ClaimRateLimit takes one unit from a named per-user, per-day allowance.
//
// A token bucket with a day window rather than a minute one: the thing being
// defended against here is import/provider abuse, which is measured in cards
// pulled, not in requests per second. Callers release the claim if the work they
// gated then fails, so a transient error does not spend the user's allowance.
func (s *Store) ClaimRateLimit(ctx context.Context, userID, day, bucket string, limit int) error {
	if limit < 1 {
		return nil
	}
	var n int
	err := s.pool.QueryRow(ctx,
		`INSERT INTO rate_limits (user_id, day, bucket, used)
		 VALUES ($1,$2,$3,1)
		 ON CONFLICT (user_id, day, bucket) DO UPDATE
		   SET used = rate_limits.used + 1
		 WHERE rate_limits.used < $4
		 RETURNING used`, userID, day, bucket, limit).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRateLimited
	}
	if err != nil {
		return fmt.Errorf("claim rate limit: %w", err)
	}
	return nil
}

// ReleaseRateLimit gives a claimed unit back after a failure.
func (s *Store) ReleaseRateLimit(ctx context.Context, userID, day, bucket string) {
	_, _ = s.pool.Exec(ctx,
		`UPDATE rate_limits SET used = greatest(used - 1, 0)
		 WHERE user_id = $1 AND day = $2 AND bucket = $3`, userID, day, bucket)
}

// ErrNotEditable is returned when a card the user does not own, or one the
// memory engine wrote, is edited by hand.
//
// Engine-written cards (L2 summaries, L3 triples) are derived state. Letting a
// person edit one in place would leave the engine and the row disagreeing, and
// the next compaction pass would overwrite the edit anyway -- so the honest
// answer is to refuse rather than accept a change that cannot last.
var ErrNotEditable = errors.New("that memory is not yours to edit")

// userEditableKinds are the layers a person may write directly.
//
// L1 is the working layer: what the user told the character about themselves.
// It is the one layer with no generator, so it would otherwise be unreachable
// from the client.
var userEditableKinds = map[string]bool{"L1": true}

// CreateMemoryCard writes a user-authored memory card.
//
// CreateMemoryCard writes a user-authored memory card. The
// per-account length cap comes from MemoryCardCap: 400 runes free,
// 800 with the memory-intelligence pack (roster #8). The cap fn is
// fail-open to the free limit, so a store error tightens rather than
// loosens.
func (s *Store) CreateMemoryCard(ctx context.Context, c *domain.MemoryCard) error {
	if !userEditableKinds[c.Layer] {
		return ErrNotEditable
	}
	content := strings.TrimSpace(c.Content)
	if content == "" {
		return ErrEmptyMemory
	}
	cap := s.MemoryCardCap(ctx, c.UserID)
	if len([]rune(content)) > cap {
		return ErrMemoryTooLong
	}
	kind := strings.TrimSpace(c.Kind)
	if kind == "" {
		kind = "fact"
	}
	switch kind {
	case "fact", "summary", "trait", "triple":
	default:
		return ErrBadMemoryKind
	}
	subject := strings.TrimSpace(c.Subject)
	if subject == "" {
		subject = "user"
	}

	id := newUUID()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO memory_cards
		   (id, user_id, character_id, conversation_id, layer, kind, subject,
		    predicate, object, content, confidence, is_active, pinned, multi_valued)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,true,$12,false)`,
		id, c.UserID, c.CharacterID, c.ConversationID, c.Layer, kind, subject,
		trimOpt(c.Predicate), trimOpt(c.Object), content, 1.0, c.Pinned)
	if err != nil {
		return fmt.Errorf("create memory card: %w", err)
	}
	c.ID = id
	return nil
}

// UpdateMemoryCard applies a hand edit to a user-authored card.
//
// The layer is not among the updated columns. A card cannot be promoted or
// demoted by editing it -- L1 stays L1 -- because the layer decides which rules
// apply to it, and letting an edit change that would let a hand-written summary
// be passed off as an engine inference.
func (s *Store) UpdateMemoryCard(ctx context.Context, userID, cardID, content, kind string, pinned bool) error {
	var layer string
	err := s.pool.QueryRow(ctx,
		`SELECT layer FROM memory_cards WHERE id = $1 AND user_id = $2 AND is_active = true`,
		cardID, userID).Scan(&layer)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("update memory card lookup: %w", err)
	}
	if !userEditableKinds[layer] {
		return ErrNotEditable
	}

	content = strings.TrimSpace(content)
	if content == "" {
		return ErrEmptyMemory
	}
	if cap := s.MemoryCardCap(ctx, userID); len([]rune(content)) > cap {
		return ErrMemoryTooLong
	}
	kind = strings.TrimSpace(kind)
	if kind != "" {
		switch kind {
		case "fact", "summary", "trait", "triple":
		default:
			return ErrBadMemoryKind
		}
	} else {
		kind = "fact"
	}

	tag, err := s.pool.Exec(ctx,
		`UPDATE memory_cards
		    SET content = $3, kind = $4, pinned = $5,
		        pinned_at = CASE WHEN $5 THEN now() ELSE NULL END,
		        updated_at = now()
		  WHERE id = $1 AND user_id = $2 AND is_active = true`,
		cardID, userID, content, kind, pinned)
	if err != nil {
		return fmt.Errorf("update memory card: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// trimOpt normalises an optional text column.
//
// These columns are NOT NULL with an empty default, not nullable: the engine
// stores a relationless fact as an empty predicate rather than a NULL one, and
// queries filter on that. Sending NULL here therefore fails the not-null
// constraint on every card written without a predicate -- which is most of them,
// since only triples carry a relation.
func trimOpt(s string) string {
	return strings.TrimSpace(s)
}

// Conversation resolves one conversation the user takes part in.
//
// Scoped by user because conversation ids are not secret: they appear in
// websocket URLs, and an unscoped lookup would turn a leaked id into a read of
// someone else's conversation.
func (s *Store) Conversation(ctx context.Context, userID, conversationID string) (*domain.Conversation, error) {
	var c domain.Conversation
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, character_id, title, model, created_at, updated_at
		   FROM conversations
		  WHERE id = $1 AND user_id = $2 AND archived_at IS NULL`,
		conversationID, userID).
		Scan(&c.ID, &c.UserID, &c.CharacterID, &c.Title, &c.Model, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("conversation: %w", err)
	}
	return &c, nil
}

// looksLikeUUID reports whether s is shaped like the canonical UUID form the
// platform uses for its own identifiers.
//
// Shape rather than a parse-and-ignore: the platform has no uuid library in its
// vendor tree, and a hyphen-and-hexadecimal check is enough to tell a platform
// id from a compat id, which is the only question being asked here.
func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// ConversationScoped resolves a conversation from either a platform id or a
// compatibility channel id.
//
// The shipped client only speaks the compatibility surface, so the id it holds
// for a conversation is a compat id; internal callers and the data export hold
// the platform id. Both arrive here, and which one it is must not be the
// caller's problem -- resolving it in one place is why a lookup does not
// silently 500 the first time the client asks.
//
// The user scope applies to the resolved conversation, not the id: a compat id
// belonging to someone else resolves fine and is then rejected, which is the
// same outcome as an unknown id rather than a distinguishable one.
func (s *Store) ConversationScoped(ctx context.Context, userID, idOrCompat string) (*domain.Conversation, error) {
	// Try the platform form only when the id can actually be one.
	//
	// Comparing a compat id against a uuid column is a *type* error, not a
	// "no such row", so it does not come back as ErrNotFound and cannot be
	// retried -- the first implementation returned that error to the caller and
	// every request from the real client, which only ever holds compat ids, came
	// back 500. Deciding by shape first is what makes the fallback reachable.
	if looksLikeUUID(idOrCompat) {
		conv, err := s.ConversationForUser(ctx, userID, idOrCompat)
		if err == nil {
			return conv, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}

	platformID, err := s.PlatformIDByCompatID(ctx, "channel", idOrCompat)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("resolve compat conversation: %w", err)
	}
	return s.ConversationForUser(ctx, userID, platformID)
}

// MemoryOverageCharge asks the billing gate whether a write bringing
// the account to newTotalBytes may proceed: within quota, or the
// overage debit succeeded. False means DEFER (caller skips the write;
// the card/embedding stays pending for a later pass), never drop.
// Quota/block/price arrive from config so economics stay tunable
// without touching SQL.
func (s *Store) MemoryOverageCharge(ctx context.Context, userID string, newTotalBytes, quota, block int64, price int) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT memory_overage_charge($1,$2,$3,$4,$5)`,
		userID, newTotalBytes, quota, block, price).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("memory overage charge: %w", err)
	}
	return ok, nil
}

// MemoryDeferred counts active cards with no embedding yet: writes
// deferred for lack of overage coins, waiting for top-up.
func (s *Store) MemoryDeferred(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
SELECT COUNT(*) FROM memory_cards c
  LEFT JOIN memory_embeddings e ON e.card_id = c.id
 WHERE c.user_id = $1 AND c.is_active AND e.card_id IS NULL`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("memory deferred: %w", err)
	}
	return n, nil
}

// MemorySubState reads the subscription row (nil when the account has
// never gone over quota: free accounts have no row at all).
type MemorySubState struct {
	ActiveUntil time.Time
	GraceSince  *time.Time
	PromptEarn  bool
	// CoveredExtraBytes is the byte amount of overage the account's
	// coins bought this window, on top of the free quota.
	CoveredExtraBytes int64
	HasRow            bool
}

func (s *Store) MemorySub(ctx context.Context, userID string) (*MemorySubState, error) {
	st := &MemorySubState{}
	var au time.Time
	var gs sql.NullTime
	var pe bool
	var ceb int64
	err := s.pool.QueryRow(ctx,
		`SELECT active_until, grace_since, prompt_earn, covered_extra_bytes FROM memory_overage_subs WHERE user_id = $1`,
		userID).Scan(&au, &gs, &pe, &ceb)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("memory sub: %w", err)
	}
	st.HasRow = true
	st.ActiveUntil = au
	if gs.Valid {
		t := gs.Time
		st.GraceSince = &t
	}
	st.PromptEarn = pe
	st.CoveredExtraBytes = ceb
	return st, nil
}

// MemoryOverQuotaUsers lists accounts whose meter exceeds quota (the
// sweeper's working set), oldest grace first.
func (s *Store) MemoryOverQuotaUsers(ctx context.Context, quota int64, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT b.user_id::text FROM user_memory_bytes b
  LEFT JOIN memory_overage_subs s ON s.user_id = b.user_id
 WHERE b.bytes > $1
 ORDER BY s.grace_since NULLS LAST LIMIT $2`, quota, limit)
	if err != nil {
		return nil, fmt.Errorf("memory over-quota users: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("memory over-quota scan: %w", err)
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// SweepMemorySubs runs one billing pass: renew covered subs, start
// grace + prompt on shortfall, trim past-grace accounts to quota.
// Returns (renewed, graced, trimmed, freed_bytes). Fail-open for the
// caller; per-account errors are skipped, never aborting the sweep.
func (s *Store) SweepMemorySubs(ctx context.Context, quota, block int64, price int, grace time.Duration) (renewed, graced, trimmed int, freed int64, err error) {
	users, err := s.MemoryOverQuotaUsers(ctx, quota, 500)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	now := time.Now().UTC()
	for _, uid := range users {
		var bytes int64
		if err := s.pool.QueryRow(ctx,
			`SELECT COALESCE(bytes,0) FROM user_memory_bytes WHERE user_id=$1`, uid).Scan(&bytes); err != nil {
			continue
		}
		before, _ := s.MemorySub(ctx, uid)
		wasGraced := before != nil && before.GraceSince != nil
		// Renewal attempt also re-checks affordability (the charge
		// function mints/extends the window when coins cover it).
		ok, cerr := s.MemoryOverageCharge(ctx, uid, bytes, quota, block, price)
		if cerr != nil {
			continue
		}
		if ok {
			// Count genuine transitions only: grace cleared, or a
			// first window where none was live. Steady-state paid
			// accounts re-confirm silently every sweep.
			if wasGraced || !before.HasRow {
				renewed++
			}
			continue
		}
		// Unaffordable: grace clock already stamped by the charge
		// function. Past grace (and no live window — mid-window
		// growth deferrals never start the clock) -> trim to quota.
		sub, serr := s.MemorySub(ctx, uid)
		if serr != nil || sub.GraceSince == nil {
			continue
		}
		if !now.After(sub.ActiveUntil) {
			continue
		}
		if now.Sub(*sub.GraceSince) < grace {
			graced++
			continue
		}
		// Trim target is the covered ceiling, not the free quota:
		// partial payers keep every byte their coins bought; only
		// uncovered blocks go.
		ceiling, cerr := s.MemoryCoveredQuota(ctx, uid, quota, block)
		if cerr != nil {
			ceiling = quota
		}
		var del, fr int64
		if terr := s.pool.QueryRow(ctx,
			`SELECT deleted, freed FROM memory_trim_to_paid($1,$2)`, uid, ceiling).Scan(&del, &fr); terr != nil {
			continue
		}
		trimmed++
		freed += fr
		// Grace clears only when the meter is back within the covered
		// ceiling. A stale meter with no backing rows (nothing to
		// delete) stays in grace instead of flapping clear → re-grace
		// every sweep.
		var now_bytes int64
		if berr := s.pool.QueryRow(ctx,
			`SELECT COALESCE(bytes,0) FROM user_memory_bytes WHERE user_id=$1`, uid).Scan(&now_bytes); berr == nil && now_bytes <= ceiling {
			_, _ = s.pool.Exec(ctx,
				`UPDATE memory_overage_subs SET grace_since=NULL, prompt_earn=FALSE, updated_at=now() WHERE user_id=$1`, uid)
		}
		_ = del
	}
	return renewed, graced, trimmed, freed, nil
}

// MemoryCoveredQuota computes the byte ceiling an account's paid
// blocks protect: free quota + covered blocks x block size, clamped
// to at least the free quota. The sweeper trims to this, not to the
// free quota, so partial payers keep what they bought.
func (s *Store) MemoryCoveredQuota(ctx context.Context, userID string, freeQuota, block int64) (int64, error) {
	sub, err := s.MemorySub(ctx, userID)
	if err != nil {
		return freeQuota, err
	}
	if sub == nil || !sub.HasRow {
		return freeQuota, nil
	}
	covered := freeQuota + sub.CoveredExtraBytes
	if covered < freeQuota {
		covered = freeQuota
	}
	return covered, nil
}
