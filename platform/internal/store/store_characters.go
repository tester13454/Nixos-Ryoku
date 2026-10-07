package store

// Characters: per-user ownership, import provenance, and idempotent re-import.
//
// The `characters` table existed in the schema from the first migration but no
// Go code ever touched it, so `character_id` could only ever reference a
// pre-seeded row and any client-supplied value became a foreign-key 500. These
// methods give it ownership (so one user cannot address another's character)
// and a content hash (so importing the same card twice is a no-op).

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/mst/charplatform/internal/domain"
)

// UpsertCharacter inserts or updates a character the user owns.
//
// Idempotency comes from content_hash: re-importing an unchanged card updates
// the existing row rather than creating a second one. The unique index on
// (user_id, content_hash) is the real guard against concurrent duplicates.
func (s *Store) UpsertCharacter(ctx context.Context, c *domain.Character) (*domain.Character, error) {
	if c.UserID == "" {
		return nil, errors.New("upsert character: user_id is required")
	}
	// pgx encodes a nil slice as SQL NULL, and characters.tags is NOT NULL.
	if c.Tags == nil {
		c.Tags = []string{}
	}
	if c.AlternateGreetings == nil {
		// pgx encodes a nil slice as SQL NULL, and the column is NOT NULL.
		c.AlternateGreetings = []string{}
	}
	if c.ContentHash != "" {
		// Try the idempotent path first: only write when the digest changed.
		row := s.pool.QueryRow(ctx,
			`UPDATE characters
			    SET name=$3, creator=$4, description=$5, personality=$6, scenario=$7,
			        first_mes=$8, tags=$9, avatar_url=$10, content_rating=$11,
			        lorebook=$12, owner_source=$13,
			        mes_example=$14, alternate_greetings=$15, system_prompt=$16,
			        post_history_instructions=$17,
			        imported_at=now(), updated_at=now()
			  WHERE user_id=$1 AND content_hash=$2
			  RETURNING id, name, content_hash`,
			c.UserID, c.ContentHash, c.Name, c.Creator, c.Description,
			c.Personality, c.Scenario, c.FirstMes, c.Tags, c.AvatarURL,
			c.ContentRating, c.Lorebook, c.OwnerSource,
			c.MesExample, c.AlternateGreetings, c.SystemPrompt,
			c.PostHistoryInstructions)
		var out domain.Character
		if err := row.Scan(&out.ID, &out.Name, &out.ContentHash); err == nil {
			return &out, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("upsert character (update): %w", err)
		}
	}

	if c.ID == "" {
		c.ID = newUUID()
	}
	err := s.pool.QueryRow(ctx,
		`INSERT INTO characters
		   (id, user_id, name, creator, description, personality, scenario, first_mes,
		    tags, avatar_url, content_rating, lorebook, owner_source, content_hash,
		    mes_example, alternate_greetings, system_prompt, post_history_instructions,
		    imported_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,now())
		 ON CONFLICT (user_id, content_hash) WHERE content_hash <> ''
		 DO UPDATE SET name = EXCLUDED.name, updated_at = now()
		 RETURNING id`,
		c.ID, c.UserID, c.Name, c.Creator, c.Description, c.Personality,
		c.Scenario, c.FirstMes, c.Tags, c.AvatarURL, c.ContentRating,
		c.Lorebook, c.OwnerSource, c.ContentHash,
		c.MesExample, c.AlternateGreetings, c.SystemPrompt,
		c.PostHistoryInstructions,
	).Scan(&c.ID)
	if err != nil {
		return nil, fmt.Errorf("upsert character: %w", err)
	}
	return c, nil
}

// CharacterForUser loads a character the user owns.
func (s *Store) CharacterForUser(ctx context.Context, userID, characterID string) (*domain.Character, error) {
	var c domain.Character
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, creator, description, personality, scenario, first_mes,
		        tags, avatar_url, content_rating, owner_source, lorebook, visibility,
			discoverable, discovery_state, sample_prompts, use_count, created_at,
			mes_example, alternate_greetings, system_prompt, post_history_instructions
		 FROM characters WHERE id = $1 AND user_id = $2`,
		characterID, userID,
	).Scan(&c.ID, &c.Name, &c.Creator, &c.Description, &c.Personality, &c.Scenario,
		&c.FirstMes, &c.Tags, &c.AvatarURL, &c.ContentRating, &c.OwnerSource,
		&c.Lorebook, &c.Visibility, &c.Discoverable, &c.DiscoveryState,
		&c.SamplePrompts, &c.UseCount, &c.CreatedAt,
		&c.MesExample, &c.AlternateGreetings, &c.SystemPrompt,
		&c.PostHistoryInstructions)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("character for user: %w", err)
	}
	if c.Tags == nil {
		c.Tags = []string{}
	}
	if c.SamplePrompts == nil {
		c.SamplePrompts = []string{}
	}
	if c.AlternateGreetings == nil {
		c.AlternateGreetings = []string{}
	}
	return &c, nil
}

// ListCharacters returns the user's characters, most recently imported first.
func (s *Store) ListCharacters(ctx context.Context, userID string, limit int) ([]domain.Character, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, creator, description, personality, scenario, first_mes,
		        tags, avatar_url, content_rating, owner_source, lorebook,
			visibility, discoverable, discovery_state, sample_prompts, use_count,
			created_at, mes_example, alternate_greetings, system_prompt,
			post_history_instructions
		 FROM characters WHERE user_id = $1
		 ORDER BY coalesce(imported_at, created_at) DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list characters: %w", err)
	}
	defer rows.Close()
	out := []domain.Character{}
	for rows.Next() {
		var c domain.Character
		if err := rows.Scan(&c.ID, &c.Name, &c.Creator, &c.Description, &c.Personality,
			&c.Scenario, &c.FirstMes, &c.Tags, &c.AvatarURL, &c.ContentRating,
			&c.OwnerSource, &c.Lorebook, &c.Visibility, &c.Discoverable, &c.DiscoveryState,
			&c.SamplePrompts, &c.UseCount, &c.CreatedAt,
			&c.MesExample, &c.AlternateGreetings, &c.SystemPrompt,
			&c.PostHistoryInstructions); err != nil {
			return nil, fmt.Errorf("character scan: %w", err)
		}
		if c.Tags == nil {
			c.Tags = []string{}
		}
		if c.SamplePrompts == nil {
			c.SamplePrompts = []string{}
		}
		if c.AlternateGreetings == nil {
			c.AlternateGreetings = []string{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ImportMessages bulk-inserts a transcript and pre-seeds the memory watermark
// so the extraction worker picks the conversation up exactly once.
//
// The watermark row is what stops an imported history of N turns from causing
// N extraction passes: with processed_messages already at the full count, the
// conversation is not "due" until TRIGGER_EVERY *new* messages arrive.
func (s *Store) ImportMessages(ctx context.Context, convID, userID string,
	msgs []domain.Message) (int, error) {
	if len(msgs) == 0 {
		return 0, nil
	}
	conv, err := s.ConversationForUser(ctx, userID, convID)
	if err != nil {
		return 0, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin import: %w", err)
	}
	defer tx.Rollback(ctx)

	for i := range msgs {
		if msgs[i].ID == "" {
			msgs[i].ID = newUUID()
		}
		msgs[i].ConversationID = convID
		// Imported history predates per-message attribution, so derive the same
		// authorship the write path would assign rather than leaving them
		// anonymous for the compatibility layer.
		if msgs[i].Role == domain.RoleUser {
			msgs[i].AuthorUserID = &conv.UserID
		}
		if msgs[i].Role == domain.RoleAssistant && msgs[i].CharacterID == nil {
			msgs[i].CharacterID = conv.CharacterID
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO messages (id, conversation_id, author_user_id, character_id, role, content, model)
			 VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (id) DO NOTHING`,
			msgs[i].ID, convID, msgs[i].AuthorUserID, msgs[i].CharacterID,
			msgs[i].Role, msgs[i].Content, msgs[i].Model); err != nil {
			return 0, fmt.Errorf("import message: %w", err)
		}
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO memory_state (conversation_id, processed_messages, last_run_at, runs)
		 VALUES ($1,$2, now(), 0)
		 ON CONFLICT (conversation_id) DO UPDATE
		   SET processed_messages = GREATEST(memory_state.processed_messages, EXCLUDED.processed_messages)`,
		convID, len(msgs)); err != nil {
		return 0, fmt.Errorf("seed memory watermark: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit import: %w", err)
	}
	return len(msgs), nil
}

// DeleteCharacter removes a character and every conversation belonging to it.
//
// Both halves are required. Deleting the character alone leaves its
// conversations behind with a null character_id, which the compatibility layer
// still projects as rooms -- so the character would vanish from the rail while
// its empty chats remained, which is the exact confusion this exists to avoid.
// Messages, read cursors, memory and participants all cascade from the
// conversation, so clearing them is not this function's job.
func (s *Store) DeleteCharacter(ctx context.Context, userID, characterID string) error {
	if _, err := s.CharacterForUser(ctx, userID, characterID); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin character delete: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx,
		`DELETE FROM conversations WHERE user_id = $1 AND character_id = $2`,
		userID, characterID); err != nil {
		return fmt.Errorf("delete character conversations: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM characters WHERE id = $1 AND user_id = $2`,
		characterID, userID); err != nil {
		return fmt.Errorf("delete character: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit character delete: %w", err)
	}
	return nil
}

// CharacterOwner returns the account that created a character.
//
// Unscoped by design: this answers "is this card the reader's own?", not "can the
// reader read it". A reader can hold a conversation with a character they did not
// create, and the training exclusion turns on that distinction, so the lookup has
// to work for a character the caller has no rights over.
func (s *Store) CharacterOwner(ctx context.Context, characterID string) (string, error) {
	var owner *string
	err := s.pool.QueryRow(ctx,
		`SELECT user_id::text FROM characters WHERE id = $1`, characterID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("character owner: %w", err)
	}
	if owner == nil {
		// A card with no owning account is not the reader's own work, and must
		// not be treated as though it were.
		return "", ErrNotFound
	}
	return *owner, nil
}

// MessageByCompatForUser loads a message from a compatibility id, proving
// ownership of its conversation in the same step.
//
// The feedback route is reached with a compat message id because the client only
// speaks that surface, while the ownership check needs the conversation. Unknown
// ids and another account's messages both surface as ErrNotFound so the id space
// is not oracle-able across accounts.
func (s *Store) MessageByCompatForUser(ctx context.Context, userID, compatMessageID string) (*domain.Message, error) {
	platformID, err := s.PlatformIDByCompatID(ctx, "message", compatMessageID)
	if err != nil {
		return nil, ErrNotFound
	}
	var conversationID string
	if err := s.pool.QueryRow(ctx,
		`SELECT conversation_id::text FROM messages WHERE id = $1 AND deleted_at IS NULL`,
		platformID).Scan(&conversationID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("message conversation: %w", err)
	}
	if _, err := s.ConversationForUser(ctx, userID, conversationID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var m domain.Message
	if err := scanMessage(s.pool.QueryRow(ctx,
		// The column list has to match scanMessage's order exactly. It is not
		// self-describing -- a different order scans into the wrong fields rather
		// than failing -- so it is copied from the canonical read rather than
		// written out from the struct.
		`SELECT id::text, conversation_id::text, author_user_id::text, character_id,
		        role, content, reply_to_message_id::text, client_nonce, model,
		        input_tokens, output_tokens, edited_at, pinned_at, deleted_at, created_at
		 FROM messages
		 WHERE id = $1 AND deleted_at IS NULL`, platformID),
		&m); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("message for feedback: %w", err)
	}
	return &m, nil
}

// ErrCharacterNotUsable is returned when a character exists but belongs to
// another account.
var ErrCharacterNotUsable = errors.New("character not found")

// CharacterUsableBy reports whether a character may be chatted with by an
// account.
//
// Deliberately weaker than CharacterForUser, and the difference is the point.
// CharacterForUser answers "may this reader read this card", which must stay
// strict: a card owned by another account is not readable, and loosening it
// would expose every private card in the instance.
//
// This answers the narrower question "may this reader start a chat with it", for
// which a card with no owner is fair game. Platform-seeded characters have no
// owning account and are the shared catalogue; refusing them would make the whole
// seeded cast unchattainable. A card owned by somebody else is still refused.
func (s *Store) CharacterUsableBy(ctx context.Context, userID, characterID string) error {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (
		     SELECT 1 FROM characters
		      WHERE id = $1 AND (user_id = $2 OR user_id IS NULL))`,
		characterID, userID).Scan(&ok)
	if err != nil {
		return fmt.Errorf("character usable by: %w", err)
	}
	if !ok {
		return ErrCharacterNotUsable
	}
	return nil
}
