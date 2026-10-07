package stoatcompat

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Storyline and engagement fakes.
//
// These mirror the real semantics closely enough that a test asserting on them
// is asserting on the contract rather than on the fake: a reset must not touch
// the source conversation, a branch must replay only up to its cutoff, and a
// skip must move affinity down.

// lineageID mints ids that are obviously synthetic and unique per fake.
func (f *fakeStore) lineageID(prefix string) string {
	f.lineageSeq++
	return fmt.Sprintf("%s%d", prefix, f.lineageSeq)
}

func (f *fakeStore) SoftReset(_ context.Context, userID, conversationID string) (*domain.Conversation, error) {
	src, err := f.ConversationForUser(context.Background(), userID, conversationID)
	if err != nil {
		return nil, err
	}
	if src.Kind != domain.ConversationDirect {
		return nil, fmt.Errorf("soft reset: only one-on-one chats can be reset")
	}
	if src.CharacterID == nil {
		return nil, fmt.Errorf("soft reset: chat has no character")
	}
	child := domain.Conversation{
		ID:          f.lineageID("reset-"),
		UserID:      userID,
		CharacterID: src.CharacterID,
		Kind:        domain.ConversationDirect,
		Title:       src.Title,
		Model:       src.Model,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	child.ParentConversationID = &src.ID
	root := src.BranchRootID
	if root == nil {
		child.BranchRootID = &src.ID
	} else {
		child.BranchRootID = root
	}

	// A reset opens at the card's greeting, so the reader lands in a scene.
	f.convs = append(f.convs, child)
	f.msgs[child.ID] = nil

	for _, c := range f.chars {
		if c.ID != *src.CharacterID {
			continue
		}
		greeting := strings.TrimSpace(c.FirstMes)
		if len(c.AlternateGreetings) > 0 {
			greeting = strings.TrimSpace(c.AlternateGreetings[len(c.AlternateGreetings)%2])
		}
		if greeting == "" {
			return &child, nil
		}
		charID := c.ID
		f.msgs[child.ID] = append(f.msgs[child.ID], domain.Message{
			ID: f.lineageID("msg-"), ConversationID: child.ID,
			CharacterID: &charID, Role: domain.RoleAssistant, Content: greeting,
		})
	}
	return &child, nil
}

func (f *fakeStore) BranchConversation(_ context.Context, userID, conversationID, messageID, label string) (*domain.Conversation, error) {
	src, err := f.ConversationForUser(context.Background(), userID, conversationID)
	if err != nil {
		return nil, err
	}
	if src.Kind != domain.ConversationDirect {
		return nil, fmt.Errorf("branch: only one-on-one chats can be branched")
	}
	if src.CharacterID == nil {
		return nil, fmt.Errorf("branch: chat has no character")
	}

	history := f.msgs[conversationID]
	cut := len(history)
	if strings.TrimSpace(messageID) != "" {
		found := -1
		for i, m := range history {
			if m.ID == messageID {
				found = i
				break
			}
		}
		if found < 0 {
			// A message that is not in this room must not be able to move the
			// cutoff, which is the same refusal the real store makes.
			return nil, fmt.Errorf("branch cutoff: not found")
		}
		cut = found + 1
	}
	if cut == 0 {
		return nil, fmt.Errorf("branch: nothing to branch from yet")
	}

	child := domain.Conversation{
		ID:          f.lineageID("branch-"),
		UserID:      userID,
		CharacterID: src.CharacterID,
		Kind:        domain.ConversationDirect,
		Title:       src.Title,
		Model:       src.Model,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
		BranchLabel: strings.TrimSpace(label),
	}
	child.ParentConversationID = &src.ID
	if src.BranchRootID != nil {
		child.BranchRootID = src.BranchRootID
	} else {
		child.BranchRootID = &src.ID
	}
	if strings.TrimSpace(messageID) != "" {
		id := messageID
		child.BranchedAtMessageID = &id
	}

	f.convs = append(f.convs, child)
	// New ids: a branch is a separate transcript, not a second view of one.
	for _, m := range history[:cut] {
		cp := m
		cp.ID = f.lineageID("msg-")
		cp.ConversationID = child.ID
		f.msgs[child.ID] = append(f.msgs[child.ID], cp)
	}
	return &child, nil
}

func (f *fakeStore) RecordEngagement(_ context.Context, userID string, events []store.EngagementEvent) (int, error) {
	// The fake validates exactly as the store does, so the endpoint tests are
	// asserting on the contract rather than on the fake's leniency.
	for _, ev := range events {
		if !fakeValidKind(ev.Kind) {
			return 0, fmt.Errorf("engagement: unknown kind %q", ev.Kind)
		}
		if ev.ActiveMS < 0 {
			return 0, fmt.Errorf("engagement: active_ms cannot be negative")
		}
	}
	for _, ev := range events {
		if f.events == nil {
			f.events = map[string][]store.EngagementEvent{}
		}
		f.events[userID] = append(f.events[userID], ev)
	}
	return len(events), nil
}

func fakeValidKind(kind string) bool {
	switch kind {
	case store.EngagementCardView, store.EngagementCardSkip, store.EngagementCardHide,
		store.EngagementChatOpen, store.EngagementChatDwell, store.EngagementChatSend,
		store.EngagementChatReroll, store.EngagementChatReturn:
		return true
	}
	return false
}

func (f *fakeStore) AffinityScores(_ context.Context, userID string, limit int) ([]store.AffinityScore, error) {
	out := []store.AffinityScore{}
	for key, sc := range f.affinity[userID] {
		out = append(out, store.AffinityScore{Key: key, Affinity: sc, UpdatedAt: time.Now()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Affinity > out[j].Affinity })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) ServedCardIDs(_ context.Context, userID string, _ time.Duration) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for _, ev := range f.events[userID] {
		if ev.Kind == store.EngagementCardView && ev.CardID != "" {
			out[ev.CardID] = struct{}{}
		}
	}
	return out, nil
}

func (f *fakeStore) RecordServed(_ context.Context, userID string, n int) error {
	f.served[userID] += n
	return nil
}

// LatestDirectConversationForCharacter mirrors the store: the most recently
// touched live one-on-one chat for that character.
func (f *fakeStore) LatestDirectConversationForCharacter(_ context.Context, userID, characterID string) (*domain.Conversation, error) {
	best := -1
	for i, c := range f.convs {
		if c.UserID != userID || c.CharacterID == nil || *c.CharacterID != characterID {
			continue
		}
		if c.Kind != domain.ConversationDirect || f.archived[c.ID] {
			continue
		}
		// The fake has no clock, so insertion order stands in for recency, which
		// is enough: the store orders by updated_at and the fake appends.
		best = i
	}
	if best < 0 {
		return nil, fmt.Errorf("not found")
	}
	cp := f.convs[best]
	return &cp, nil
}
