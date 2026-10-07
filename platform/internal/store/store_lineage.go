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

// maxBranchMessages is the history ceiling for one branch. A branch exists to
// explore a different turn from a specific moment, not to fork a half-million
// message transcript; anything longer than this is a bulk export wearing a
// feature's clothes.
const maxBranchMessages = 400

// maxBranchLabel bounds the human name attached to a branch.
const maxBranchLabel = 120

// SoftReset starts a new storyline for the same character.
//
// This is not a mutation of the existing chat. A soft reset is a sibling: the
// original keeps every message it had, the new one opens at the card's own
// first_mes, and both stay reachable. Collapsing a chat in place would lose
// the story the reader was trying to step out of, which is the one thing a
// reset is never meant to do.
//
// The model pin is inherited deliberately: someone who deliberately chose the
// larger model for this character wants it on the next storyline too.
func (s *Store) SoftReset(ctx context.Context, userID, conversationID string) (*domain.Conversation, error) {
	src, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	if src.Kind != domain.ConversationDirect {
		return nil, errors.New("soft reset: only one-on-one chats can be reset")
	}
	if src.CharacterID == nil {
		return nil, errors.New("soft reset: chat has no character")
	}

	child := &domain.Conversation{
		ID:          newUUID(),
		UserID:      userID,
		CharacterID: src.CharacterID,
		Kind:        domain.ConversationDirect,
		Title:       src.Title,
		Model:       src.Model,
		// Recorded so the chat list can group the storyline, but the child is a
		// reset rather than a fork: no history is carried over.
		ParentConversationID: &src.ID,
		BranchRootID:         lineageRoot(src),
		// Vary the opener across resets so a second try does not open on the
		// same line as the first.
		OpeningSeed: newUUID(),
	}
	if err := s.CreateConversation(ctx, child); err != nil {
		return nil, err
	}
	// CreateConversation opens the direct chat on the card's greeting, so a reset
	// lands in a scene exactly as a first open would.
	return child, nil
}

// BranchConversation copies history up to and including a message, then lets
// the story diverge from there.
//
// Copying rather than linking keeps the branch a real conversation: the model
// gets the replayed turns as ordinary history, so the first reply after a
// branch is written against the same context the reader just read, not against
// a reference to a transcript that has since changed.
func (s *Store) BranchConversation(ctx context.Context, userID, conversationID, messageID, label string) (*domain.Conversation, error) {
	src, err := s.ConversationForUser(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	if src.Kind != domain.ConversationDirect {
		return nil, errors.New("branch: only one-on-one chats can be branched")
	}
	if src.CharacterID == nil {
		return nil, errors.New("branch: chat has no character")
	}

	label = strings.TrimSpace(label)
	if len([]rune(label)) > maxBranchLabel {
		return nil, fmt.Errorf("branch: label at most %d characters", maxBranchLabel)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin branch: %w", err)
	}
	defer tx.Rollback(ctx)

	// The cutoff is resolved inside the transaction and matched against the
	// conversation, which ConversationForUser has already proved belongs to the
	// caller. Matching on the conversation rather than a user column is what
	// stops a message id from another room moving this room's cutoff.
	var cutoff time.Time
	if strings.TrimSpace(messageID) != "" {
		err = tx.QueryRow(ctx,
			`SELECT created_at FROM messages
			  WHERE id = $1 AND conversation_id = $2`,
			messageID, conversationID).Scan(&cutoff)
	} else {
		err = tx.QueryRow(ctx,
			`SELECT COALESCE(max(created_at), now()) FROM messages WHERE conversation_id = $1`,
			conversationID).Scan(&cutoff)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("branch cutoff: %w", err)
	}

	rows, err := tx.Query(ctx,
		`SELECT id::text, role, content, model, author_user_id::text, character_id
		   FROM messages
		  WHERE conversation_id = $1 AND created_at <= $2
		  ORDER BY created_at, id
		  LIMIT $3`,
		conversationID, cutoff, maxBranchMessages)
	if err != nil {
		return nil, fmt.Errorf("branch history: %w", err)
	}
	type replay struct {
		id       string
		role     string
		content  string
		model    string
		authorID *string
		charID   *string
	}
	history := []replay{}
	for rows.Next() {
		var m replay
		if err := rows.Scan(&m.id, &m.role, &m.content, &m.model, &m.authorID, &m.charID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("branch history scan: %w", err)
		}
		history = append(history, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("branch history rows: %w", err)
	}
	if len(history) == 0 {
		return nil, errors.New("branch: nothing to branch from yet")
	}

	child := &domain.Conversation{
		ID:                   newUUID(),
		UserID:               userID,
		CharacterID:          src.CharacterID,
		Kind:                 domain.ConversationDirect,
		Title:                src.Title,
		Model:                src.Model,
		ParentConversationID: &src.ID,
		BranchRootID:         lineageRoot(src),
		BranchLabel:          label,
	}
	if strings.TrimSpace(messageID) != "" {
		child.BranchedAtMessageID = &messageID
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO conversations
		   (id, user_id, character_id, kind, title, model,
		    parent_conversation_id, branch_root_id, branched_at_message_id, branch_label)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		child.ID, userID, child.CharacterID, child.Kind, child.Title, child.Model,
		child.ParentConversationID, child.BranchRootID, child.BranchedAtMessageID, child.BranchLabel); err != nil {
		return nil, fmt.Errorf("create branch: %w", err)
	}

	for _, m := range history {
		if _, err := tx.Exec(ctx,
			`INSERT INTO messages (id, conversation_id, author_user_id, character_id, role, content, model)
			 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			newUUID(), child.ID, m.authorID, m.charID, m.role, m.content, m.model); err != nil {
			return nil, fmt.Errorf("copy branch message: %w", err)
		}
	}

	// Seed the memory watermark to the replayed count, the same way ImportMessages
	// does, so replaying history does not trigger one extraction pass per turn.
	if _, err := tx.Exec(ctx,
		`INSERT INTO memory_state (conversation_id, processed_messages, last_run_at, runs)
		 VALUES ($1,$2, now(), 0)
		 ON CONFLICT (conversation_id) DO UPDATE
		   SET processed_messages = GREATEST(memory_state.processed_messages, EXCLUDED.processed_messages)`,
		child.ID, len(history)); err != nil {
		return nil, fmt.Errorf("seed branch memory watermark: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit branch: %w", err)
	}
	return child, nil
}

// lineageRoot finds the conversation that started a storyline, so siblings can
// be grouped without walking every parent up the chain on each render.
func lineageRoot(src *domain.Conversation) *string {
	if src.BranchRootID != nil {
		return src.BranchRootID
	}
	return &src.ID
}

// seedOpeningSceneTx opens a direct conversation on the card's own greeting, so
// a reader arrives in a scene rather than an empty box.
//
// A new conversation (empty seed) opens on first_mes: that is the scene the card
// author wrote as the way in. Alternate greetings are preferred for a reset,
// where varying the opener is the point; they are chosen by a hash of the seed so
// repeated resets walk through them while any single reset stays reproducible.
//
// A card with no greeting is not an error: the reader simply writes first, which
// is a legitimate way to start.
func seedOpeningSceneTx(ctx context.Context, tx pgx.Tx, convID, userID, characterID, seed string) error {
	var first string
	var alternates []string
	// Scoped by owner as well as by id.
	//
	// The conversation is already rejected if the character is not the caller's,
	// so this predicate should never be the thing that fails -- which is exactly
	// why it is here. The greeting is the card author's private prose, and this
	// query is the one place it leaves the characters table; a scoping mistake
	// anywhere upstream turns it into a read of somebody else's card.
	err := tx.QueryRow(ctx,
		`SELECT first_mes, alternate_greetings
		   FROM characters WHERE id = $1 AND user_id = $2`,
		characterID, userID).Scan(&first, &alternates)
	if errors.Is(err, pgx.ErrNoRows) {
		// A dangling character_id is survivable: the chat opens empty.
		return nil
	}
	if err != nil {
		return fmt.Errorf("opening scene lookup: %w", err)
	}

	greeting := strings.TrimSpace(first)
	if seed != "" && len(alternates) > 0 {
		greeting = strings.TrimSpace(alternates[pickAlternate(seed, len(alternates))])
	}
	if greeting == "" && len(alternates) > 0 {
		// A card can ship alternatives without a default opener.
		greeting = strings.TrimSpace(alternates[0])
	}
	if greeting == "" {
		return nil
	}

	// Resolve the macros the card carries. The greeting is written to the
	// transcript verbatim, so it is the one place a {{user}} token can end up in
	// a persisted message if it is not substituted here -- and then it stays in
	// the transcript forever, because stored messages are not re-rendered.
	greeting = expandGreetingMacros(ctx, tx, greeting, userID, characterID)

	var messageID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO messages (id, conversation_id, character_id, role, content, model)
		 VALUES (gen_random_uuid(),$1,$2,$3,$4,'')
		 RETURNING id::text`,
		convID, characterID, domain.RoleAssistant, greeting).Scan(&messageID); err != nil {
		return fmt.Errorf("seed opening scene: %w", err)
	}

	// The opening scene is not news. Nobody has unread mail in a conversation
	// that did not exist a moment ago, and without this every cloned character
	// would greet its owner with an unread badge they never earned.
	if userID != "" {
		if _, err := tx.Exec(ctx,
			`INSERT INTO channel_reads (user_id, conversation_id, last_message_id, updated_at)
			 VALUES ($1,$2,$3,now())
			 ON CONFLICT (user_id, conversation_id)
			 DO UPDATE SET last_message_id = EXCLUDED.last_message_id, updated_at = now()`,
			userID, convID, messageID); err != nil {
			return fmt.Errorf("seed opening read cursor: %w", err)
		}
	}
	return nil
}

// pickAlternate chooses one of a card's alternate greetings.
//
// FNV-1a over the seed, so the pick is stable for a given conversation and
// varies across them. Indexing with len%2 instead would make every other entry
// unreachable whenever the card happened to ship an even number of them.
func pickAlternate(seed string, n int) int {
	if n <= 0 {
		return 0
	}
	hash := uint32(2166136261)
	for i := 0; i < len(seed); i++ {
		hash ^= uint32(seed[i])
		hash *= 16777619
	}
	return int(hash % uint32(n))
}

// LatestDirectConversationForCharacter returns a character's most recently
// touched one-on-one chat.
//
// "Create channel" on a character's server is how the reference frontend asks for
// another storyline, and it addresses the server rather than a specific chat, so
// something has to decide which storyline to branch from. The most recent one is
// the only defensible answer: branching from an older chat would resurrect a
// story the reader had already moved on from.
func (s *Store) LatestDirectConversationForCharacter(ctx context.Context, userID, characterID string) (*domain.Conversation, error) {
	var c domain.Conversation
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, character_id, kind, title, model,
		        created_at, updated_at,
		        parent_conversation_id::text, branch_root_id::text,
		        branched_at_message_id::text, branch_label
		 FROM conversations
		 WHERE user_id = $1 AND character_id = $2
		   AND kind = 'direct' AND archived_at IS NULL
		 ORDER BY updated_at DESC
		 LIMIT 1`, userID, characterID).Scan(&c.ID, &c.UserID, &c.CharacterID,
		&c.Kind, &c.Title, &c.Model, &c.CreatedAt, &c.UpdatedAt,
		&c.ParentConversationID, &c.BranchRootID, &c.BranchedAtMessageID, &c.BranchLabel)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("latest direct conversation: %w", err)
	}
	return &c, nil
}

// expandGreetingMacros substitutes {{user}} and {{char}} in a card's greeting.
//
// The store has to do this itself rather than reusing the prompt builder's
// expandMacros, because a greeting is persisted -- there is no later re-render to
// catch a token missed here.
func expandGreetingMacros(ctx context.Context, tx pgx.Tx, text, userID, characterID string) string {
	var charName string
	if err := tx.QueryRow(ctx,
		`SELECT name FROM characters WHERE id = $1`, characterID,
	).Scan(&charName); err != nil {
		charName = "the character"
	}
	var username *string
	var displayName string
	if err := tx.QueryRow(ctx,
		`SELECT username, display_name FROM users WHERE id = $1`, userID,
	).Scan(&username, &displayName); err == nil {
		// Same resolution order as the prompt builder: chosen username, then a
		// display name that does not look like an address, then the generic name.
		if username != nil && strings.TrimSpace(*username) != "" {
			text = strings.ReplaceAll(text, "{{user}}", strings.TrimSpace(*username))
		} else if strings.TrimSpace(displayName) != "" && !strings.Contains(displayName, "@") {
			text = strings.ReplaceAll(text, "{{user}}", strings.TrimSpace(displayName))
		} else {
			text = strings.ReplaceAll(text, "{{user}}", "Friend")
		}
	} else {
		text = strings.ReplaceAll(text, "{{user}}", "Friend")
	}
	if charName != "" {
		text = strings.ReplaceAll(text, "{{char}}", charName)
	}
	return text
}
