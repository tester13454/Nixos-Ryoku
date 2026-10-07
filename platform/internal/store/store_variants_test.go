package store

// Variant tests run against a real database: the rules worth checking here are
// the ones only Postgres can answer -- that a superseded take really leaves the
// transcript, that a group never shows two takes at once, and that a take
// switched back in is the same stored row rather than a copy.

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// seedVariantTurn writes a user turn and one character reply to it.
func seedVariantTurn(t *testing.T, s *Store, userID, charID string) (convID, userMsg, reply string) {
	t.Helper()
	ctx := context.Background()
	c := &domain.Conversation{ID: newID(), UserID: userID, CharacterID: &charID, Title: "t", Kind: domain.ConversationDirect}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	user := &domain.Message{ID: newID(), ConversationID: c.ID, Role: domain.RoleUser, Content: "hello"}
	if err := s.AddMessage(ctx, userID, user); err != nil {
		t.Fatal(err)
	}
	replyMsg := &domain.Message{ID: newID(), ConversationID: c.ID, Role: domain.RoleAssistant,
		CharacterID: &charID, Content: "first take"}
	if err := s.AddMessage(ctx, userID, replyMsg); err != nil {
		t.Fatal(err)
	}
	return c.ID, user.ID, replyMsg.ID
}

func TestVariantsSupersedeAndRestore(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	char := newID()
	seedCharacter(t, s, char)
	convID, _, first := seedVariantTurn(t, s, u, char)

	// The first re-roll adopts the reply into a group named after itself.
	if err := s.SetMessageVariantGroup(ctx, u, convID, first, first); err != nil {
		t.Fatalf("group the reply: %v", err)
	}
	state, err := s.MessageVariant(ctx, u, convID, first)
	if err != nil {
		t.Fatalf("variant state: %v", err)
	}
	if state.Group != first || len(state.IDs) != 1 || state.Active != first {
		t.Fatalf("unexpected state after grouping: %+v", state)
	}

	superseded, err := s.ActivateMessageVariant(ctx, u, convID, first, "")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if len(superseded) != 1 || superseded[0] != first {
		t.Fatalf("retired the wrong takes: %v", superseded)
	}

	// A replacement joins the group and becomes the visible take.
	second := &domain.Message{ID: newID(), ConversationID: convID, Role: domain.RoleAssistant,
		CharacterID: &char, Content: "second take"}
	if err := s.AddMessage(ctx, u, second); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMessageVariantGroup(ctx, u, convID, second.ID, first); err != nil {
		t.Fatalf("group the replacement: %v", err)
	}

	msgs, err := s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(msgs); !equalStr(got, []string{"hello", "second take"}) {
		t.Fatalf("superseded take must leave the transcript: %v", got)
	}

	state, err = s.MessageVariant(ctx, u, convID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Active != second.ID || state.Index(first) != 0 || state.Index(second.ID) != 1 {
		t.Fatalf("unexpected state: %+v", state)
	}

	// Stepping back must bring the original row back, not a copy of it.
	if _, err := s.ActivateMessageVariant(ctx, u, convID, first, first); err != nil {
		t.Fatalf("restore: %v", err)
	}
	msgs, err = s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(msgs); !equalStr(got, []string{"hello", "first take"}) {
		t.Fatalf("original take must return: %v", got)
	}
	restored := msgs[1]
	if restored.ID != first {
		t.Fatalf("restored a copy (%s) instead of the stored take (%s)", restored.ID, first)
	}
	// The replaced take is still on file, so it can be switched to again.
	state, err = s.MessageVariant(ctx, u, convID, first)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.IDs) != 2 {
		t.Fatalf("both takes must remain addressable: %+v", state)
	}
}

func TestVariantsNeverShowTwoTakes(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	char := newID()
	seedCharacter(t, s, char)
	convID, _, first := seedVariantTurn(t, s, u, char)

	if err := s.SetMessageVariantGroup(ctx, u, convID, first, first); err != nil {
		t.Fatal(err)
	}
	for i, content := range []string{"take two", "take three", "take four"} {
		// Each re-roll retires the whole group before its replacement lands.
		if _, err := s.ActivateMessageVariant(ctx, u, convID, first, ""); err != nil {
			t.Fatalf("retire %d: %v", i, err)
		}
		next := &domain.Message{ID: newID(), ConversationID: convID, Role: domain.RoleAssistant,
			CharacterID: &char, Content: content}
		if err := s.AddMessage(ctx, u, next); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMessageVariantGroup(ctx, u, convID, next.ID, first); err != nil {
			t.Fatalf("group %d: %v", i, err)
		}
	}

	msgs, err := s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(msgs); !equalStr(got, []string{"hello", "take four"}) {
		t.Fatalf("exactly one take may be visible: %v", got)
	}

	states, err := s.ConversationVariants(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || len(states[first].IDs) != 4 {
		t.Fatalf("all four takes should be on file: %+v", states)
	}

	// The newest visible message id must be the live take, so read cursors and
	// unread counts follow the reply the reader can actually see.
	latest, err := s.LatestVisibleMessageID(ctx, u, convID)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err = s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if latest != msgs[len(msgs)-1].ID {
		t.Fatalf("latest visible %s does not match the transcript tail %s", latest, msgs[len(msgs)-1].ID)
	}
}

func TestLastAssistantMessage(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	char := newID()
	seedCharacter(t, s, char)
	convID, _, first := seedVariantTurn(t, s, u, char)

	last, err := s.LastAssistantMessage(ctx, u, convID)
	if err != nil {
		t.Fatal(err)
	}
	if last == nil || last.ID != first {
		t.Fatalf("expected the only reply, got %+v", last)
	}

	// Once the take is retired the transcript has no visible reply, and an older
	// one must not be offered for re-roll.
	if err := s.SetMessageVariantGroup(ctx, u, convID, first, first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateMessageVariant(ctx, u, convID, first, ""); err != nil {
		t.Fatal(err)
	}
	last, err = s.LastAssistantMessage(ctx, u, convID)
	if err != nil {
		t.Fatal(err)
	}
	if last != nil {
		t.Fatalf("a superseded take must not be re-rollable: %+v", last)
	}
}
