package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/domain"
)

// A card the user writes is the working layer, and it is the only layer they may
// write. The others are derived by the engine.
func TestCreateMemoryCardDefaultsToTheWorkingLayer(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	card := domain.MemoryCard{UserID: uid, Layer: "L1", Content: "The reader is a lamplighter."}
	if err := s.CreateMemoryCard(ctx, &card); err != nil {
		t.Fatal(err)
	}
	if card.ID == "" {
		t.Fatal("the created card has no id")
	}

	cards, err := s.MemoryCards(ctx, uid, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range cards {
		if c.ID == card.ID {
			found = true
			if c.Kind != "fact" {
				t.Errorf("kind defaulted to %q, want fact", c.Kind)
			}
			if c.Subject != "user" {
				t.Errorf("subject defaulted to %q, want user", c.Subject)
			}
			if !c.IsActive {
				t.Error("a new card is not active")
			}
		}
	}
	if !found {
		t.Fatal("the created card is not listed")
	}
}

// Engine-written layers are not hand-editable. Accepting an edit would leave the
// engine and the row disagreeing, and the next compaction pass would overwrite
// it -- so the write is refused rather than silently lost.
func TestEngineLayersCannotBeHandWritten(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	for _, layer := range []string{"L2", "L3", "", "l1 "} {
		card := domain.MemoryCard{UserID: uid, Layer: layer, Content: "invented by a user"}
		err := s.CreateMemoryCard(ctx, &card)
		switch strings.TrimSpace(layer) {
		case "L1":
			if err != nil {
				t.Errorf("layer %q was refused: %v", layer, err)
			}
		default:
			if !errors.Is(err, ErrNotEditable) {
				t.Errorf("layer %q: err = %v, want ErrNotEditable", layer, err)
			}
		}
	}
}

// An edit cannot change the layer. The layer decides which rules apply, so an
// edit that moved a card between layers would let a hand-written summary be
// passed off as an engine inference.
func TestUpdateCannotChangeTheLayer(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	card := domain.MemoryCard{UserID: uid, Layer: "L1", Content: "before"}
	if err := s.CreateMemoryCard(ctx, &card); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMemoryCard(ctx, uid, card.ID, "after", "summary", false); err != nil {
		t.Fatal(err)
	}
	cards, _ := s.MemoryCards(ctx, uid, nil, 50)
	for _, c := range cards {
		if c.ID != card.ID {
			continue
		}
		if c.Content != "after" || c.Kind != "summary" {
			t.Errorf("edit did not apply: content=%q kind=%q", c.Content, c.Kind)
		}
		if c.Layer != "L1" {
			t.Errorf("the layer changed to %q during an edit", c.Layer)
		}
	}
}

func TestUpdateRejectsBadInput(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)
	card := domain.MemoryCard{UserID: uid, Layer: "L1", Content: "before"}
	if err := s.CreateMemoryCard(ctx, &card); err != nil {
		t.Fatal(err)
	}

	if err := s.UpdateMemoryCard(ctx, uid, card.ID, "   ", "fact", false); !errors.Is(err, ErrEmptyMemory) {
		t.Errorf("blank content: err = %v, want ErrEmptyMemory", err)
	}
	if err := s.UpdateMemoryCard(ctx, uid, card.ID, strings.Repeat("x", maxUserMemoryRunes+1), "fact", false); !errors.Is(err, ErrMemoryTooLong) {
		t.Errorf("oversized content: err = %v, want ErrMemoryTooLong", err)
	}
	if err := s.UpdateMemoryCard(ctx, uid, card.ID, "fine", "nonsense-kind", false); !errors.Is(err, ErrBadMemoryKind) {
		t.Errorf("bad kind: err = %v, want ErrBadMemoryKind", err)
	}
}

// One user's edit must not reach another's card. Ownership is part of the WHERE
// clause rather than checked first, so there is no window between the check and
// the write.
func TestMemoryCardsAreScopedToTheirOwner(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	mine := seedUser(t, s)
	theirs := seedUser(t, s)

	card := domain.MemoryCard{UserID: mine, Layer: "L1", Content: "private"}
	if err := s.CreateMemoryCard(ctx, &card); err != nil {
		t.Fatal(err)
	}

	if err := s.UpdateMemoryCard(ctx, theirs, card.ID, "hijacked", "fact", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("a foreign update: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteMemoryCard(ctx, theirs, card.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a foreign delete: err = %v, want ErrNotFound", err)
	}
	cards, _ := s.MemoryCards(ctx, mine, nil, 50)
	for _, c := range cards {
		if c.ID == card.ID && c.Content == "hijacked" {
			t.Fatal("another account edited this card")
		}
	}
}

// Pinning has to record when, and unpinning has to clear it. A pin with no
// timestamp cannot be ordered or expired.
func TestPinningRecordsAndClearsItsTimestamp(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)
	card := domain.MemoryCard{UserID: uid, Layer: "L1", Content: "pinned fact"}
	if err := s.CreateMemoryCard(ctx, &card); err != nil {
		t.Fatal(err)
	}

	pinned := domain.MemoryCard{UserID: uid, Layer: "L1", Content: "pinned", Pinned: true}
	if err := s.CreateMemoryCard(ctx, &pinned); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMemoryCard(ctx, uid, pinned.ID, pinned.Content, "fact", false); err != nil {
		t.Fatal(err)
	}
	cards, _ := s.MemoryCards(ctx, uid, nil, 50)
	for _, c := range cards {
		if c.ID == pinned.ID && c.PinnedAt != nil {
			t.Error("an unpinned card kept its pinned_at")
		}
	}
}

// Resolving a conversation scopes the memory list, and it is the only read path
// that knows a conversation id belongs to a user.
//
// This also pins the query to columns that exist. The first version filtered on
// `deleted_at`, which the table does not have: the query compiled, built, passed
// every test, and then answered 500 for every request in production. A lookup
// that is only ever exercised through a route is exactly the code that needs its
// own test.
func TestConversationResolvesAndIsScoped(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	mine := seedUser(t, s)
	theirs := seedUser(t, s)

	conv := &domain.Conversation{
		ID: newUUID(), UserID: mine, Title: "a chat",
	}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	got, err := s.Conversation(ctx, mine, conv.ID)
	if err != nil {
		t.Fatalf("resolve own conversation: %v", err)
	}
	if got.ID != conv.ID {
		t.Fatalf("resolved %q, wanted %q", got.ID, conv.ID)
	}
	if _, err := s.Conversation(ctx, theirs, conv.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user resolved the conversation: %v", err)
	}
	if _, err := s.Conversation(ctx, mine, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
}

// The shipped client holds a compat channel id, not the platform conversation id,
// so both have to resolve. The first version of the memory route accepted only
// the platform form and answered 500 for every request the real client made --
// while passing every test, because nothing in the suite went through the
// compatibility layer.
func TestConversationScopedAcceptsBothIdForms(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	conv := &domain.Conversation{ID: newUUID(), UserID: uid, Title: "a chat"}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	compatID, err := s.CompatID(ctx, "channel", conv.ID, time.Now())
	if err != nil {
		t.Fatalf("mint compat id: %v", err)
	}

	for label, id := range map[string]string{"platform": conv.ID, "compat": compatID} {
		got, err := s.ConversationScoped(ctx, uid, id)
		if err != nil {
			t.Errorf("%s id: %v", label, err)
			continue
		}
		if got.ID != conv.ID {
			t.Errorf("%s id resolved to %q, wanted %q", label, got.ID, conv.ID)
		}
	}

	// A stranger's compat id must not resolve, or the compat form would be a way
	// around the ownership check the platform form applies.
	other := seedUser(t, s)
	if _, err := s.ConversationScoped(ctx, other, compatID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a foreign compat id resolved: %v", err)
	}
}

func TestLooksLikeUUID(t *testing.T) {
	yes := []string{
		"01913072-5c2b-7a1e-9d33-4f2b8c1a0e11",
		"00000000-0000-0000-0000-000000000000",
	}
	for _, s := range yes {
		if !looksLikeUUID(s) {
			t.Errorf("%q should look like a uuid", s)
		}
	}
	// A compat id is ULID-shaped and must not be tried against a uuid column.
	no := []string{
		"01M4962H0BV4B2X5P0A2B72486",
		"not-an-id",
		"",
		"01913072-5c2b-7a1e-9d33-4f2b8c1a0e1",   // one char short
		"01913072-5c2b-7a1e-9d33-4f2b8c1a0e111", // one char long
		"01913072x5c2b-7a1e-9d33-4f2b8c1a0e11",  // hyphen in the wrong place
		"01913072-5c2b-7a1e-9d33-4f2b8c1a0e1z",  // not hex
	}
	for _, s := range no {
		if looksLikeUUID(s) {
			t.Errorf("%q should not look like a uuid", s)
		}
	}
}

// MessageByCompatForUser is reachable only through the feedback route, so
// nothing in the suite exercised it: it compiled, built, and answered 500 for
// every rating.
//
// The failure was a SELECT whose column order did not match scanMessage. That
// does not error as a type or arity problem -- it scans the right number of
// values into the wrong fields -- so the only reliable guard is reading a real
// message back and asserting on its fields.
func TestMessageByCompatForUserReadsTheWholeRow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	conv := &domain.Conversation{ID: newUUID(), UserID: uid, Title: "a chat"}
	if err := s.CreateConversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	msg := &domain.Message{
		ID: newUUID(), ConversationID: conv.ID, Role: "assistant",
		Content: "The gate is sealed at dusk.", Model: "rp-14b",
		InputTokens: 11, OutputTokens: 7,
	}
	if err := s.AddMessage(ctx, uid, msg); err != nil {
		t.Fatal(err)
	}
	compatID, err := s.CompatID(ctx, "message", msg.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.MessageByCompatForUser(ctx, uid, compatID)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got.Content != msg.Content {
		t.Errorf("content = %q, want %q", got.Content, msg.Content)
	}
	if got.Role != "assistant" {
		t.Errorf("role = %q, want assistant", got.Role)
	}
	if got.Model != "rp-14b" {
		t.Errorf("model = %q, want rp-14b", got.Model)
	}
	if got.ConversationID != conv.ID {
		t.Errorf("conversation = %q, want %q", got.ConversationID, conv.ID)
	}
	if got.InputTokens != 11 || got.OutputTokens != 7 {
		t.Errorf("token counts = %d/%d, want 11/7", got.InputTokens, got.OutputTokens)
	}
	if got.CreatedAt.IsZero() {
		t.Error("created_at did not come back")
	}

	// Ownership still applies on the compat path, or it would be a way around it.
	other := seedUser(t, s)
	if _, err := s.MessageByCompatForUser(ctx, other, compatID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another account read the message: %v", err)
	}
	if _, err := s.MessageByCompatForUser(ctx, uid, "not-a-real-compat-id"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
}
