package store

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// These run against a real Postgres, so they cover the things a fake cannot:
// that migration 0014 actually applies, that the lineage foreign keys behave,
// and that a branch's replayed messages really land in the new conversation.

// seedCard inserts a character with a greeting, which is what a reset opens on.
func seedCard(t *testing.T, s *Store, userID, id, firstMes string, alternates ...string) {
	t.Helper()
	// The column is NOT NULL, so a variadic with no values has to be sent as an
	// empty array rather than as SQL NULL.
	if alternates == nil {
		alternates = []string{}
	}
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO characters (id, name, user_id, first_mes, alternate_greetings)
		 VALUES ($1,$2,$3,$4,$5)`,
		id, id, userID, firstMes, alternates)
	if err != nil {
		t.Fatalf("seed card: %v", err)
	}
}

// seedDirectChat makes the one-on-one room the storyline helpers operate on.
func seedDirectChat(t *testing.T, s *Store, userID, characterID string) string {
	t.Helper()
	id := newID()
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO conversations (id, user_id, character_id, kind, title, model)
		 VALUES ($1,$2,$3,'direct','Story','rp-8b')`, id, userID, characterID)
	if err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	return id
}

func addTurn(t *testing.T, s *Store, convID string, role domain.Role, content string) string {
	t.Helper()
	id := newID()
	if _, err := s.pool.Exec(context.Background(),
		`INSERT INTO messages (id, conversation_id, role, content) VALUES ($1,$2,$3,$4)`,
		id, convID, string(role), content); err != nil {
		t.Fatalf("add turn: %v", err)
	}
	return id
}

func TestRecordEngagementMovesAffinityAndKeepsTheLog(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	n, err := s.RecordEngagement(ctx, u, []EngagementEvent{
		{Kind: EngagementChatSend, CharacterID: "char-a", ActiveMS: 0},
		{Kind: EngagementChatSend, CharacterID: "char-a", ActiveMS: 0},
		{Kind: EngagementCardSkip, CardID: "card-x", Creator: "Ada", Tags: []string{"Fantasy"}, ActiveMS: 300},
	})
	if err != nil {
		t.Fatalf("RecordEngagement: %v", err)
	}
	if n != 3 {
		t.Fatalf("recorded %d, want 3", n)
	}

	scores, err := s.AffinityScores(ctx, u, 50)
	if err != nil {
		t.Fatalf("AffinityScores: %v", err)
	}
	byKey := map[string]float64{}
	for _, sc := range scores {
		byKey[sc.Key] = sc.Affinity
	}

	// Two sends is 6.0; the skip costs 0.5.
	if got := byKey["character:char-a"]; got < 5.9 || got > 6.1 {
		t.Fatalf("character affinity = %v, want ~6", got)
	}
	// Taste is stored on the tag and creator, not only on the card, so something
	// the reader has never seen can still surface.
	if got := byKey["tag:fantasy"]; got >= 0 {
		t.Fatalf("a skip should leave tag affinity negative, got %v", got)
	}
	if got := byKey["creator:ada"]; got >= 0 {
		t.Fatalf("a skip should leave creator affinity negative, got %v", got)
	}

	// The raw rows survive, which is what makes the scores re-tunable later.
	var logged int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM engagement_events WHERE user_id = $1`, u).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if logged != 3 {
		t.Fatalf("event log holds %d rows, want 3", logged)
	}
}

func TestRecordEngagementRejectsBadInput(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	if _, err := s.RecordEngagement(ctx, u, []EngagementEvent{{Kind: "clicked"}}); err == nil {
		t.Fatal("an unknown kind should be refused")
	}
	if _, err := s.RecordEngagement(ctx, u, []EngagementEvent{{Kind: EngagementChatDwell, ActiveMS: -1}}); err == nil {
		t.Fatal("negative dwell should be refused")
	}

	batch := make([]EngagementEvent, maxEngagementBatch+1)
	for i := range batch {
		batch[i] = EngagementEvent{Kind: EngagementChatOpen}
	}
	if _, err := s.RecordEngagement(ctx, u, batch); err == nil {
		t.Fatal("an oversized batch should be refused")
	}

	// A rejected batch must leave nothing behind.
	var logged int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM engagement_events WHERE user_id = $1`, u).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if logged != 0 {
		t.Fatalf("a refused batch wrote %d rows", logged)
	}
}

// Dwell is clamped rather than rejected, so a client with a broken clock cannot
// use one absurd event to dominate the scores.
func TestRecordEngagementClampsAbsurdDwell(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	if _, err := s.RecordEngagement(ctx, u, []EngagementEvent{
		{Kind: EngagementChatDwell, CardID: "c", ActiveMS: 99_999_999},
	}); err != nil {
		t.Fatalf("RecordEngagement: %v", err)
	}
	var stored int
	if err := s.pool.QueryRow(ctx,
		`SELECT active_ms FROM engagement_events WHERE user_id = $1`, u).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != maxDwellEvent {
		t.Fatalf("stored dwell = %d, want the clamp at %d", stored, maxDwellEvent)
	}
}

func TestServedCardIDsTracksViewsOnly(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()

	if _, err := s.RecordEngagement(ctx, u, []EngagementEvent{
		{Kind: EngagementCardView, CardID: "seen-1"},
		{Kind: EngagementCardSkip, CardID: "skipped-1"},
		{Kind: EngagementChatOpen, CardID: "chat-1"},
	}); err != nil {
		t.Fatal(err)
	}

	served, err := s.ServedCardIDs(ctx, u, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := served["seen-1"]; !ok {
		t.Fatalf("a viewed card should count as served, got %v", served)
	}
	// A skip is the opposite of having been shown something new, and must not
	// count as served.
	if _, ok := served["skipped-1"]; ok {
		t.Fatalf("a skipped card should not count as served, got %v", served)
	}

	if err := s.RecordServed(ctx, u, 3); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordServed(ctx, u, 2); err != nil {
		t.Fatal(err)
	}
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT served_count FROM recommendation_state WHERE user_id = $1`, u).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 5 {
		t.Fatalf("served_count = %d, want 5", total)
	}
}

func TestSoftResetOpensASiblingAndLeavesTheOriginal(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-yuki", "The rain has not stopped all week.")
	src := seedDirectChat(t, s, u, "char-yuki")
	addTurn(t, s, src, domain.RoleUser, "hello")
	addTurn(t, s, src, domain.RoleAssistant, "hi")

	child, err := s.SoftReset(ctx, u, src)
	if err != nil {
		t.Fatalf("SoftReset: %v", err)
	}
	if child.ID == src {
		t.Fatal("reset must create a new conversation")
	}
	if child.CharacterID == nil || *child.CharacterID != "char-yuki" {
		t.Fatal("reset must keep the same character")
	}
	if child.ParentConversationID == nil || *child.ParentConversationID != src {
		t.Fatalf("parent = %v, want %s", child.ParentConversationID, src)
	}
	if child.BranchRootID == nil || *child.BranchRootID != src {
		t.Fatalf("root = %v, want %s", child.BranchRootID, src)
	}
	// The model pin is inherited deliberately: someone who chose the larger
	// model for this character wants it on the next storyline too.
	if child.Model != "rp-8b" {
		t.Fatalf("model = %q, want the inherited pin", child.Model)
	}

	// The source keeps its history, and the child opens in a scene.
	if got := countMessages(t, s, src); got != 2 {
		t.Fatalf("source has %d messages, want 2", got)
	}
	if got := countMessages(t, s, child.ID); got != 1 {
		t.Fatalf("reset chat has %d messages, want one greeting", got)
	}

	// And it is readable as an ordinary conversation of the user's.
	listed, err := s.Conversations(ctx, u, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 {
		t.Fatalf("both chats should be listed, got %d", len(listed))
	}
}

func TestSoftResetUsesAnAlternateGreetingWhenTheCardHasOne(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-alt", "Default opener.", "Second opener.", "Third opener.")
	src := seedDirectChat(t, s, u, "char-alt")

	child, err := s.SoftReset(ctx, u, src)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := s.MessagesForUser(ctx, u, child.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected one greeting, got %d", len(msgs))
	}
	// Which alternate is picked is derived from the new chat's id, so the
	// property worth asserting is that one of them was used at all: a reset
	// that reuses first_mes makes every fresh start identical.
	if msgs[0].Content != "Second opener." && msgs[0].Content != "Third opener." {
		t.Fatalf("greeting = %q, want one of the card's alternates", msgs[0].Content)
	}
}

func TestBranchReplaysUpToTheCutoffIntoANewTranscript(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-b", "Hello.")
	src := seedDirectChat(t, s, u, "char-b")
	addTurn(t, s, src, domain.RoleUser, "one")
	cutoff := addTurn(t, s, src, domain.RoleAssistant, "two")
	addTurn(t, s, src, domain.RoleUser, "three")

	child, err := s.BranchConversation(ctx, u, src, cutoff, "what if I stayed")
	if err != nil {
		t.Fatalf("BranchConversation: %v", err)
	}
	if child.BranchLabel != "what if I stayed" {
		t.Fatalf("label = %q", child.BranchLabel)
	}
	if child.BranchedAtMessageID == nil || *child.BranchedAtMessageID != cutoff {
		t.Fatalf("cutoff = %v, want %s", child.BranchedAtMessageID, cutoff)
	}

	msgs, err := s.MessagesForUser(ctx, u, child.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("branch replayed %d messages, want 2", len(msgs))
	}
	if msgs[0].Content != "one" || msgs[1].Content != "two" {
		t.Fatalf("replayed in the wrong order: %q then %q", msgs[0].Content, msgs[1].Content)
	}
	// A branch is its own transcript, not a second view of the original.
	if msgs[0].ID == "" || msgs[0].ID == cutoff {
		t.Fatalf("branch must mint new message ids, got %q", msgs[0].ID)
	}
	if got := countMessages(t, s, src); got != 3 {
		t.Fatalf("branching truncated the source: %d messages", got)
	}
}

func TestBranchRejectsACutoffFromAnotherChat(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-c", "Hello.")
	src := seedDirectChat(t, s, u, "char-c")
	addTurn(t, s, src, domain.RoleUser, "mine")

	other := seedDirectChat(t, s, u, "char-c")
	foreign := addTurn(t, s, other, domain.RoleUser, "theirs")

	if _, err := s.BranchConversation(ctx, u, src, foreign, ""); err == nil {
		t.Fatal("a message from another chat should not be able to move the cutoff")
	}
}

func TestBranchWithNoCutoffReplaysEverything(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-d", "Hello.")
	src := seedDirectChat(t, s, u, "char-d")
	addTurn(t, s, src, domain.RoleUser, "one")
	addTurn(t, s, src, domain.RoleAssistant, "two")

	child, err := s.BranchConversation(ctx, u, src, "", "")
	if err != nil {
		t.Fatalf("BranchConversation: %v", err)
	}
	if got := countMessages(t, s, child.ID); got != 2 {
		t.Fatalf("expected the whole transcript, got %d", got)
	}
}

func TestBranchOfAnEmptyChatIsRefused(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-e", "Hello.")
	src := seedDirectChat(t, s, u, "char-e")

	if _, err := s.BranchConversation(ctx, u, src, "", ""); err == nil {
		t.Fatal("branching an empty chat should be refused")
	}
}

// Deleting a storyline must not take its siblings with it; they simply become
// roots, which is what they already were in effect.
func TestDeletingAParentKeepsItsChildren(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-f", "Hello.")
	src := seedDirectChat(t, s, u, "char-f")
	addTurn(t, s, src, domain.RoleUser, "one")

	child, err := s.BranchConversation(ctx, u, src, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM conversations WHERE id = $1 AND user_id = $2`, src, u); err != nil {
		t.Fatal(err)
	}

	survivor, err := s.ConversationForUser(ctx, u, child.ID)
	if err != nil {
		t.Fatalf("the child should survive its parent: %v", err)
	}
	if survivor.ParentConversationID != nil {
		t.Fatalf("parent link should be cleared, got %v", *survivor.ParentConversationID)
	}
}

func TestSoftResetAndBranchRejectGroups(t *testing.T) {
	s := testStore(t)
	u := seedUser(t, s)
	ctx := context.Background()
	seedCard(t, s, u, "char-g", "Hello.")

	groupID := newID()
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO conversations (id, user_id, kind, title) VALUES ($1,$2,'group','Room')`,
		groupID, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO group_conversation_characters (conversation_id, character_id, position)
		 VALUES ($1,'char-g',0)`, groupID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.SoftReset(ctx, u, groupID); err == nil {
		t.Fatal("a group room should not be resettable")
	}
	if _, err := s.BranchConversation(ctx, u, groupID, "", ""); err == nil {
		t.Fatal("a group room should not be branchable")
	}
}

func countMessages(t *testing.T, s *Store, convID string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM messages WHERE conversation_id = $1`, convID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
