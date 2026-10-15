package stoatcompat

// Extended fake-store behaviour for the messaging tests: ownership checks,
// nonce idempotency, tombstones, pins, reactions, read cursors, and windowed
// queries mirror the production contracts closely enough that handler logic
// proven here holds against the real store.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/store"
)

func (f *fakeStore) CharacterForUser(_ context.Context, _ string, charID string) (*domain.Character, error) {
	for _, c := range f.chars {
		if c.ID == charID {
			cp := c
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("no such character")
}

func (f *fakeStore) ConversationForUser(_ context.Context, userID, convID string) (*domain.Conversation, error) {
	if f.archived[convID] {
		return nil, fmt.Errorf("not found")
	}
	for _, c := range f.convs {
		if c.ID == convID {
			if c.UserID != userID {
				return nil, fmt.Errorf("not found")
			}
			cp := c
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("not found")
}

func (f *fakeStore) visible(convID string) []domain.Message {
	out := []domain.Message{}
	for _, m := range f.msgs[convID] {
		if m.DeletedAt == nil && m.SupersededAt == nil {
			out = append(out, m)
		}
	}
	return out
}

// --- variant takes ---------------------------------------------------------
//
// The fake keeps the same rules the store does: takes live beside each other in
// f.msgs, only the un-superseded one is visible, and group membership is what
// makes a message a take.

func (f *fakeStore) MessageVariant(_ context.Context, userID, convID, msgID string) (store.MessageVariantState, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return store.MessageVariantState{}, err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return store.MessageVariantState{}, fmt.Errorf("not found")
	}
	// Mirrors the store: the nullable group decides, not whether the name
	// happens to equal this message's id.
	state := store.MessageVariantState{Group: msgID}
	if m.VariantGroup == nil {
		state.IDs = []string{msgID}
		if m.SupersededAt == nil {
			state.Active = msgID
		}
		return state, nil
	}
	state.Group = *m.VariantGroup
	for _, take := range f.msgs[convID] {
		if take.DeletedAt != nil || take.VariantGroup == nil || *take.VariantGroup != state.Group {
			continue
		}
		state.IDs = append(state.IDs, take.ID)
		if take.SupersededAt == nil {
			state.Active = take.ID
		}
	}
	return state, nil
}

func (f *fakeStore) ConversationVariants(_ context.Context, convID string) (map[string]store.MessageVariantState, error) {
	out := map[string]store.MessageVariantState{}
	for _, m := range f.msgs[convID] {
		if m.DeletedAt != nil || m.VariantGroup == nil {
			continue
		}
		state := out[*m.VariantGroup]
		state.Group = *m.VariantGroup
		state.IDs = append(state.IDs, m.ID)
		if m.SupersededAt == nil {
			state.Active = m.ID
		}
		out[*m.VariantGroup] = state
	}
	return out, nil
}

func (f *fakeStore) SetMessageVariantGroup(_ context.Context, userID, convID, msgID, group string) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	m.VariantGroup = &group
	m.SupersededAt = nil
	return nil
}

func (f *fakeStore) ActivateMessageVariant(_ context.Context, userID, convID, group, keepID string) ([]string, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return nil, err
	}
	superseded := []string{}
	for i, m := range f.msgs[convID] {
		if m.DeletedAt != nil || m.VariantGroup == nil || *m.VariantGroup != group {
			continue
		}
		if m.SupersededAt == nil && m.ID != keepID {
			now := fakeClock
			f.msgs[convID][i].SupersededAt = &now
			superseded = append(superseded, m.ID)
		}
	}
	if keepID != "" {
		m, idx := f.findMsg(convID, keepID)
		if m == nil || m.DeletedAt != nil || m.VariantGroup == nil || *m.VariantGroup != group {
			return nil, fmt.Errorf("not found")
		}
		f.msgs[convID][idx].SupersededAt = nil
	}
	return superseded, nil
}

func (f *fakeStore) LastAssistantMessage(_ context.Context, userID, convID string) (*domain.Message, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return nil, err
	}
	var last *domain.Message
	for _, m := range f.msgs[convID] {
		if m.DeletedAt != nil || m.SupersededAt != nil || m.Role != domain.RoleAssistant {
			continue
		}
		if last == nil || m.CreatedAt.After(last.CreatedAt) {
			copied := m
			last = &copied
		}
	}
	return last, nil
}

func (f *fakeStore) ArchiveConversation(_ context.Context, userID, convID string) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	f.archived[convID] = true
	return nil
}

func (f *fakeStore) DeleteCharacter(_ context.Context, userID, characterID string) error {
	if _, err := f.CharacterForUser(context.Background(), userID, characterID); err != nil {
		return err
	}
	kept := f.convs[:0]
	for _, c := range f.convs {
		if c.CharacterID != nil && *c.CharacterID == characterID {
			f.archived[c.ID] = true
			delete(f.msgs, c.ID)
			continue
		}
		kept = append(kept, c)
	}
	f.convs = kept
	keptChars := f.chars[:0]
	for _, c := range f.chars {
		if c.ID != characterID {
			keptChars = append(keptChars, c)
		}
	}
	f.chars = keptChars
	return nil
}

func (f *fakeStore) MessagesForUser(_ context.Context, userID, convID string, limit int) ([]domain.Message, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return nil, err
	}
	out := f.visible(convID)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) findMsg(convID, msgID string) (*domain.Message, int) {
	for i, m := range f.msgs[convID] {
		if m.ID == msgID {
			return &f.msgs[convID][i], i
		}
	}
	return nil, -1
}

func (f *fakeStore) ChannelMessages(_ context.Context, userID, convID string, q store.ChannelMessageQuery) ([]domain.Message, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	// Newest-first working order, like the production query.
	all := f.visible(convID)
	sort.Slice(all, func(a, b int) bool { return all[a].CreatedAt.After(all[b].CreatedAt) })
	anchorTime := func(id string) time.Time {
		if m, _ := f.findMsg(convID, id); m != nil {
			return m.CreatedAt
		}
		return time.Time{}
	}
	out := []domain.Message{}
	for _, m := range all {
		if q.Before != "" && !m.CreatedAt.Before(anchorTime(q.Before)) {
			continue
		}
		if q.After != "" && !m.CreatedAt.After(anchorTime(q.After)) {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	if q.Sort == "Oldest" {
		for a, b := 0, len(out)-1; a < b; a, b = a+1, b-1 {
			out[a], out[b] = out[b], out[a]
		}
	}
	return out, nil
}

func (f *fakeStore) ChannelSearch(_ context.Context, userID, convID string, q store.ChannelSearchQuery) ([]domain.Message, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return nil, err
	}
	if q.Query != "" && q.PinnedOnly {
		return nil, fmt.Errorf("query and pinned-only are exclusive")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	all := f.visible(convID)
	sort.Slice(all, func(a, b int) bool { return all[a].CreatedAt.After(all[b].CreatedAt) })
	out := []domain.Message{}
	for _, m := range all {
		if q.PinnedOnly && !m.Pinned {
			continue
		}
		if q.Query != "" && !strings.Contains(strings.ToLower(m.Content), strings.ToLower(q.Query)) {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	if q.Sort == "Oldest" {
		for a, b := 0, len(out)-1; a < b; a, b = a+1, b-1 {
			out[a], out[b] = out[b], out[a]
		}
	}
	return out, nil
}

var fakeClock = testNow

func (f *fakeStore) AddMessage(_ context.Context, userID string, m *domain.Message) error {
	conv, err := f.ConversationForUser(context.Background(), userID, m.ConversationID)
	if err != nil {
		return err
	}
	if m.Role == domain.RoleUser {
		m.AuthorUserID = &conv.UserID
		m.CharacterID = nil
	}
	if strings.TrimSpace(m.Content) == "" {
		return fmt.Errorf("message content is required")
	}
	if len(m.Replies) > 5 {
		return fmt.Errorf("too many replies")
	}
	seen := map[string]bool{}
	for _, target := range m.Replies {
		if seen[target] {
			return fmt.Errorf("duplicate reply target")
		}
		seen[target] = true
		tm, _ := f.findMsg(m.ConversationID, target)
		if tm == nil || tm.DeletedAt != nil {
			return fmt.Errorf("unknown reply target")
		}
	}
	if m.ClientNonce != nil && *m.ClientNonce != "" {
		for _, existing := range f.msgs[m.ConversationID] {
			if existing.ClientNonce != nil && *existing.ClientNonce == *m.ClientNonce {
				*m = existing
				return nil
			}
		}
	}
	// The row takes the current fake instant, then the clock advances past
	// it: production's replay invariant is "row predates request start", and
	// the facade's now() reads this same clock, so inserts always land
	// after their request's start while replays predate it.
	m.CreatedAt = fakeClock
	fakeClock = fakeClock.Add(time.Second)
	f.msgs[m.ConversationID] = append(f.msgs[m.ConversationID], *m)
	return nil
}

func (f *fakeStore) EditMessage(_ context.Context, userID, convID, msgID, content string) (*domain.Message, error) {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return nil, err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return nil, fmt.Errorf("not found")
	}
	if m.AuthorUserID == nil || *m.AuthorUserID != userID || m.Role != domain.RoleUser {
		return nil, fmt.Errorf("not found")
	}
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("message content is required")
	}
	now := fakeClock
	m.Content = strings.TrimSpace(content)
	m.EditedAt = &now
	cp := *m
	return &cp, nil
}

// SetConversationModel pins a chat to one model on the fake.
func (f *fakeStore) SetConversationModel(_ context.Context, userID, convID, model string) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	for i := range f.convs {
		if f.convs[i].ID == convID {
			f.convs[i].Model = model
			return nil
		}
	}
	return fmt.Errorf("not found")
}

func (f *fakeStore) UpdateConversation(_ context.Context, userID, convID, title, model string) (*domain.Conversation, error) {
	conv, err := f.ConversationForUser(context.Background(), userID, convID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(title) != "" {
		conv.Title = title
	}
	if strings.TrimSpace(model) != "" {
		conv.Model = model
	}
	for i := range f.convs {
		if f.convs[i].ID == convID {
			f.convs[i] = *conv
		}
	}
	return conv, nil
}

func (f *fakeStore) DeleteMessage(_ context.Context, userID, convID, msgID string) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	now := fakeClock
	m.DeletedAt = &now
	return nil
}

func (f *fakeStore) PinMessage(_ context.Context, userID, convID, msgID string) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	if !m.Pinned {
		pinned := 0
		for _, other := range f.visible(convID) {
			if other.Pinned {
				pinned++
			}
		}
		if pinned >= 50 {
			return fmt.Errorf("pin cap reached")
		}
	}
	m.Pinned = true
	return nil
}

func (f *fakeStore) UnpinMessage(_ context.Context, userID, convID, msgID string) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	m.Pinned = false
	return nil
}

func (f *fakeStore) AddReaction(_ context.Context, userID, convID, msgID, emoji string) error {
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	key := convID + "\x00" + msgID
	if f.reacts == nil {
		f.reacts = map[string]map[string][]string{}
	}
	em := f.reacts[key]
	if em == nil {
		em = map[string][]string{}
		f.reacts[key] = em
	}
	for _, reactor := range em[emoji] {
		if reactor == userID {
			return nil
		}
	}
	em[emoji] = append(em[emoji], userID)
	return nil
}

func (f *fakeStore) RemoveReaction(_ context.Context, userID, convID, msgID, emoji string, removeAll bool) error {
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	em := f.reacts[convID+"\x00"+msgID]
	if em == nil {
		return nil
	}
	if removeAll {
		delete(f.reacts, convID+"\x00"+msgID)
		return nil
	}
	kept := []string{}
	for _, reactor := range em[emoji] {
		if reactor != userID {
			kept = append(kept, reactor)
		}
	}
	em[emoji] = kept
	return nil
}

func (f *fakeStore) Reactions(_ context.Context, _, convID, msgID string) (map[string][]string, error) {
	out := map[string][]string{}
	for emoji, reactors := range f.reacts[convID+"\x00"+msgID] {
		out[emoji] = append([]string{}, reactors...)
	}
	return out, nil
}

func (f *fakeStore) SetConversationRead(_ context.Context, userID, convID, msgID string) error {
	m, _ := f.findMsg(convID, msgID)
	if m == nil || m.DeletedAt != nil {
		return fmt.Errorf("not found")
	}
	if _, err := f.ConversationForUser(context.Background(), userID, convID); err != nil {
		return err
	}
	f.cursors[convID] = msgID
	return nil
}

func (f *fakeStore) CreateConversation(_ context.Context, c *domain.Conversation) error {
	f.convs = append(f.convs, *c)
	return nil
}

func (f *fakeStore) CreateUser(_ context.Context, u *domain.User) error {
	if _, ok := f.users[strings.ToLower(u.Email)]; ok {
		return fmt.Errorf("email already registered")
	}
	f.users[strings.ToLower(u.Email)] = u
	return nil
}

// Moderation fakes: per-user strike counts and suspension flags.
func (f *fakeStore) RecordStrike(_ context.Context, userID, _ string) (int, error) {
	if f.strikes == nil {
		f.strikes = map[string]int{}
	}
	f.strikes[userID]++
	return f.strikes[userID], nil
}

func (f *fakeStore) UserByID(_ context.Context, id string) (*domain.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, fmt.Errorf("unknown user")
}

func (f *fakeStore) StrikesForUser(_ context.Context, userID string) ([]store.StrikeRef, error) {
	out := []store.StrikeRef{}
	for i := 0; i < f.strikes[userID]; i++ {
		out = append(out, store.StrikeRef{Reason: "test"})
	}
	return out, nil
}

func (f *fakeStore) FlagsForUser(_ context.Context, _ string, _ time.Time) ([]flags.Flag, error) {
	return nil, nil
}

func (f *fakeStore) RecordFlag(_ context.Context, _ flags.Flag) error { return nil }

func (f *fakeStore) RecordAppealWithRef(_ context.Context, _ string, _, _ *string, _, _ string) (string, error) {
	return "appeal-fake", nil
}

func (f *fakeStore) ClassifySuspension(_ context.Context, _, _, _ string) (string, string) {
	return "other", "human"
}

func (f *fakeStore) SetBanReason(_ context.Context, _, _ string, _ any) error {
	return nil
}

func (f *fakeStore) CreateQuarantine(_ context.Context, _, _, _, _, _, _, _, _ string, _ map[string]string) error {
	return nil
}

func (f *fakeStore) UpdateQuarantineGeo(_ context.Context, _ string, _ int64, _, _ string, _, _ float64, _, _ bool) error {
	return nil
}

func (f *fakeStore) SessionQuarantined(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func (f *fakeStore) SeenSubnet(_ context.Context, _, _ string, _ time.Time) (bool, error) {
	return false, nil
}

func (f *fakeStore) SetSuspended(_ context.Context, userID string, suspended bool) error {
	for _, u := range f.users {
		if u.ID == userID {
			u.Suspended = suspended
			return nil
		}
	}
	return fmt.Errorf("unknown user")
}

func (f *fakeStore) DeleteSessionsForUser(_ context.Context, userID string) (int64, error) {
	var n int64
	for hash, u := range f.byHash {
		if u.ID == userID {
			delete(f.byHash, hash)
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) SetAttestation(_ context.Context, userID string, score int, blocked bool, _ string) error {
	for _, u := range f.users {
		if u.ID == userID {
			u.RiskScore = score
			u.CoinEarningBlocked = blocked
			return nil
		}
	}
	return fmt.Errorf("unknown user")
}

func (f *fakeStore) ListPublicCharacters(_ context.Context, query string, tags []string, includeMature bool, limit int) ([]domain.Character, error) {
	out := []domain.Character{}
	for _, c := range f.catalog {
		if c.Visibility != "public" || !c.Discoverable || c.DiscoveryState != "approved" {
			continue
		}
		if !includeMature && (c.ContentRating == "mature" || c.ContentRating == "explicit") {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(c.Name+" "+c.Description), strings.ToLower(query)) {
			continue
		}
		out = append(out, c)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) ClonePublicCharacter(_ context.Context, userID, characterID string) (*domain.Character, error) {
	for _, c := range f.catalog {
		if c.ID == characterID && c.Visibility == "public" && c.DiscoveryState == "approved" {
			cp := c
			cp.ID = "clone-" + c.ID
			cp.UserID = userID
			cp.Visibility = "private"
			cp.Discoverable = false
			cp.DiscoveryState = "draft"
			f.chars = append(f.chars, cp)
			f.convs = append(f.convs, domain.Conversation{
				ID: "conv-clone-" + c.ID, UserID: userID,
				CharacterID: &cp.ID, Kind: domain.ConversationDirect,
				Title: cp.Name,
			})
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("not found")
}

func (f *fakeStore) PublishCharacter(_ context.Context, userID, characterID, visibility string, prompts []string) (*domain.Character, error) {
	switch visibility {
	case "private", "unlisted", "public":
	default:
		return nil, fmt.Errorf("unknown character visibility %q", visibility)
	}
	for i, c := range f.chars {
		if c.ID == characterID && c.UserID == userID {
			f.chars[i].Visibility = visibility
			f.chars[i].SamplePrompts = prompts
			if visibility == "public" {
				f.chars[i].Discoverable = true
				f.chars[i].DiscoveryState = "approved"
			} else {
				f.chars[i].Discoverable = false
				f.chars[i].DiscoveryState = "draft"
			}
			cp := f.chars[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("not found")
}
func (f *fakeStore) CompatSettings(_ context.Context, _ string, keys []string) (map[string]store.CompatSetting, error) {
	out := map[string]store.CompatSetting{}
	for _, key := range keys {
		if st, ok := f.settings[key]; ok {
			out[key] = st
		}
	}
	return out, nil
}

func (f *fakeStore) ImportRemoteCard(_ context.Context, userID string, card store.RemoteCard) (*domain.Character, error) {
	if strings.TrimSpace(card.Name) == "" {
		return nil, fmt.Errorf("remote card requires a name")
	}
	c := domain.Character{
		ID:     "remote-" + strings.ReplaceAll(strings.ToLower(card.Name), " ", "-"),
		UserID: userID, Name: card.Name, Creator: card.Creator,
		Description: card.Description, Personality: card.Personality,
		Scenario: card.Scenario, FirstMes: card.FirstMes, Tags: card.Tags,
		AvatarURL: card.AvatarURL, ContentRating: "unknown",
		OwnerSource: card.OwnerSource, Visibility: "private",
		// The rest of the card's prompt material. The fake used to drop these
		// four exactly as the real store did, which is why no test could see
		// that a clone was losing them.
		MesExample:              card.MesExample,
		AlternateGreetings:      card.AlternateGreetings,
		SystemPrompt:            card.SystemPrompt,
		PostHistoryInstructions: card.PostHistoryInstructions,
	}
	f.chars = append(f.chars, c)
	f.convs = append(f.convs, domain.Conversation{
		ID: "conv-remote-" + c.ID, UserID: userID,
		CharacterID: &c.ID, Kind: domain.ConversationDirect, Title: c.Name,
	})
	// A real import opens the chat on the card's greeting; the fake mirrors that
	// so tests see the same transcript shape.
	if greeting := strings.TrimSpace(card.FirstMes); greeting != "" {
		f.msgs["conv-remote-"+c.ID] = []domain.Message{
			{ID: "msg-greeting-" + c.ID, ConversationID: "conv-remote-" + c.ID,
				CharacterID: &c.ID, Role: domain.RoleAssistant, Content: greeting},
		}
	}
	cp := c
	return &cp, nil
}

func (f *fakeStore) SetCompatSetting(_ context.Context, _ string, key string, revision int64, value string) error {
	switch key {
	case "ordering", "notifications", "release-notes", "server-folders":
	default:
		return fmt.Errorf("unknown settings key %q", key)
	}
	if cur, ok := f.settings[key]; !ok || revision > cur.Revision {
		if f.settings == nil {
			f.settings = map[string]store.CompatSetting{}
		}
		f.settings[key] = store.CompatSetting{Key: key, Revision: revision, Value: value}
	}
	return nil
}

// Test-immunity + audit fakes: per-user test tags and an enforcement log.
func (f *fakeStore) IsTestAccount(_ context.Context, userID string) (bool, error) {
	return f.isTest[userID], nil
}

func (f *fakeStore) SetTestAccount(userID string, v bool) {
	if f.isTest == nil {
		f.isTest = map[string]bool{}
	}
	f.isTest[userID] = v
}

func (f *fakeStore) LogEnforcement(_ context.Context, _ *string, _ *string, action string, _ map[string]any) error {
	f.enforceLog = append(f.enforceLog, action)
	return nil
}

func (f *fakeStore) SetSuspendedIP(_ context.Context, _ string, _ string) error { return nil }

func (f *fakeStore) DebitCoins(_ context.Context, _ string, amount int64, _, _, _ string, _ float64, _ *string) (int64, error) {
	return amount, nil
}

func (f *fakeStore) GroupCapacity(_ context.Context, _ string) (int, error) { return 0, nil }
