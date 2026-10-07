package store

// Regression: the anchor subqueries in ChannelMessages and ChannelSearch
// compared uuid columns to text parameters, which Postgres rejects at plan
// time ("operator does not exist: uuid = text") whenever a non-empty anchor
// was supplied. Empty anchors never reached the broken comparison, so the
// bug survived until a real client paginated. These tests pin both the empty
// and anchored paths against a live database.

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

func seedTranscript(t *testing.T, s *Store, userID string) (convID string, ids []string) {
	t.Helper()
	ctx := context.Background()
	c := &domain.Conversation{ID: newID(), UserID: userID, Title: "t", Kind: domain.ConversationDirect}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"one", "two", "three"} {
		m := &domain.Message{ID: newID(), ConversationID: c.ID, Role: domain.RoleUser, Content: content}
		if err := s.AddMessage(ctx, userID, m); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	return c.ID, ids
}

func contents(ms []domain.Message) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Content)
	}
	return out
}

func equalStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestChannelMessagesAnchors(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	convID, ids := seedTranscript(t, s, u)

	latest, err := s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Latest"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(latest); !equalStr(got, []string{"three", "two", "one"}) {
		t.Fatalf("latest order: %v", got)
	}

	before, err := s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Latest", Before: ids[2]})
	if err != nil {
		t.Fatalf("before anchor: %v", err)
	}
	if got := contents(before); !equalStr(got, []string{"two", "one"}) {
		t.Fatalf("before anchor: %v", got)
	}

	after, err := s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Latest", After: ids[0]})
	if err != nil {
		t.Fatalf("after anchor: %v", err)
	}
	if got := contents(after); !equalStr(got, []string{"three", "two"}) {
		t.Fatalf("after anchor: %v", got)
	}

	oldest, err := s.ChannelMessages(ctx, u, convID, ChannelMessageQuery{Limit: 50, Sort: "Oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(oldest); !equalStr(got, []string{"one", "two", "three"}) {
		t.Fatalf("oldest order: %v", got)
	}
}

func TestChannelSearchAnchors(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := seedUser(t, s)
	convID, ids := seedTranscript(t, s, u)
	if err := s.PinMessage(ctx, u, convID, ids[1]); err != nil {
		t.Fatal(err)
	}

	pinned, err := s.ChannelSearch(ctx, u, convID, ChannelSearchQuery{PinnedOnly: true, Sort: "Latest"})
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(pinned); !equalStr(got, []string{"two"}) {
		t.Fatalf("pinned search: %v", got)
	}

	text, err := s.ChannelSearch(ctx, u, convID, ChannelSearchQuery{
		Query: "three", Sort: "Latest", Before: ids[2],
	})
	if err != nil {
		t.Fatalf("anchored text search: %v", err)
	}
	if len(text) != 0 {
		t.Fatalf("anchor should exclude the only match: %v", contents(text))
	}
}
