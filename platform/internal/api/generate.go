package api

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/api/stoatcompat"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/premium"
	"github.com/mst/charplatform/internal/reqctx"
	"github.com/mst/charplatform/internal/retrieval"
	"github.com/mst/charplatform/internal/store"
)

var _ stoatcompat.Generator = (*Server)(nil)

// GenerateReply produces one persisted assistant turn for a compatibility
// channel send. It runs the same pipeline as the OpenAI-shaped endpoint —
// allowlist, usage gate (with real billing), memory recall, model call — so a
// chat turn costs and remembers exactly like any other turn. Only the prompt
// assembly differs: the server builds the character frame itself instead of
// trusting client-supplied metadata.
func (s *Server) GenerateReply(ctx context.Context, u *domain.User, conv *domain.Conversation,
	char *domain.Character, history []domain.Message) (*domain.Message, error) {
	model := strings.TrimSpace(conv.Model)
	if model == "" {
		model = s.cfg.ModelDefault
	}
	if s.cfg.ModelAllowEnforce {
		resolved, err := s.allowlist.resolve(ctx, model)
		if err != nil {
			return nil, err
		}
		model = resolved
	}

	group := conv.Kind == domain.ConversationGroup
	style := s.activeStylePack(ctx, u)
	// The gate's last argument is an IP hint used to resolve the pricing tier.
	// Passing a placeholder there recorded every compatibility turn at the wrong
	// tier, so the caller's actual address is used when there is one.
	decision, err := s.gate.Evaluate(ctx, u, model, reqctx.ClientIP(ctx), group)
	if err != nil {
		return nil, err
	}
	if !decision.Allowed {
		return nil, &stoatcompat.QuotaError{Reason: decision.Reason}
	}

	user := promptUserName(u)

	msgs := buildPrompt(promptInput{
		Char:          char,
		UserName:      user,
		Group:         group,
		Memory:        s.recallMemoryCtx(ctx, u, char.ID, transcriptForRecall(history)),
		History:       s.trimTranscript(s.transcript(ctx, u, conv, history)),
		Greeting:      greetingFor(char, user, history, s.cfg.ModelContextTokens),
		ContextTokens: s.cfg.ModelContextTokens,
		StylePack:     style,
	}, model)

	genCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	res, err := s.models.Complete(genCtx, adapters.CompletionRequest{
		Model:    model,
		Messages: msgs,
		// Sampling is no longer a single hardcoded pair: temperature without a
		// repetition penalty is what makes small models loop, and top_p alone
		// leaves the sharpest tokens in play. See samplingProfile.
		Sampling: samplingProfile(model, s.samplingOverride...),
	})
	if err != nil {
		return nil, fmt.Errorf("model backend failed: %w", err)
	}
	reply := strings.TrimSpace(res.Content)
	if reply == "" {
		return nil, errors.New("model returned an empty reply")
	}
	charID := char.ID
	m := &domain.Message{
		ID: newID(), ConversationID: conv.ID, Role: domain.RoleAssistant,
		CharacterID: &charID, Content: reply, Model: model,
		InputTokens: res.Usage.InputTokens, OutputTokens: res.Usage.OutputTokens,
	}
	if err := s.store.AddMessage(ctx, u.ID, m); err != nil {
		return nil, err
	}
	return m, nil
}

// greetingFor returns the card's opening message for a chat that has no character
// turn yet, so the very first reply has a scene to answer.
//
// It is deliberately not stored as a message: the conversation should open with
// what the person said, and a stored greeting would appear as a message the
// character never sent here -- while also making every later turn replay the
// opening.
func greetingFor(char *domain.Character, user string, history []domain.Message, contextTokens int) *adapters.ChatMessage {
	if hasAssistantTurn(history) {
		return nil
	}
	opening, ok := openingTurn(char, user, strings.TrimSpace(char.Name), contextTokens)
	if !ok {
		return nil
	}
	return &opening
}

// transcript renders stored rows oldest-first for the model. In group rooms
// every turn carries its speaker name so replies attribute correctly;
// otherwise the model would blend the participants into one voice.
func (s *Server) transcript(ctx context.Context, u *domain.User, conv *domain.Conversation, history []domain.Message) []adapters.ChatMessage {
	group := conv.Kind == domain.ConversationGroup
	names := map[string]string{}
	nameOf := func(charID string) string {
		if name, ok := names[charID]; ok {
			return name
		}
		name := "Assistant"
		if c, err := s.store.CharacterForUser(ctx, u.ID, charID); err == nil {
			name = c.Name
		}
		names[charID] = name
		return name
	}
	out := make([]adapters.ChatMessage, 0, len(history))
	for _, m := range history {
		switch m.Role {
		case domain.RoleUser:
			content := expandHistoryMacros(m.Content, u)
			if group {
				content = promptUserName(u) + ": " + content
			}
			out = append(out, adapters.ChatMessage{Role: "user", Content: content})
		case domain.RoleAssistant:
			content := expandHistoryMacros(m.Content, u)
			if group {
				speaker := "Assistant"
				if m.CharacterID != nil && *m.CharacterID != "" {
					speaker = nameOf(*m.CharacterID)
				}
				content = speaker + ": " + content
			}
			out = append(out, adapters.ChatMessage{Role: "assistant", Content: content})
		}
	}
	return out
}

// expandHistoryMacros resolves {{user}} in stored transcript messages.
//
// Old conversations hold assistant and user turns written before card macros
// were substituted at generation time, so their content can still contain
// {{user}}. If those turns went into the prompt unexpanded, the model echoed the
// literal token in every new reply, and the stored transcript never recovered.
// Resolving it here fixes the symptom going forward for those rows: the model
// stops seeing the token in its context, and fresh replies come out with the
// reader's actual name.
func expandHistoryMacros(content string, u *domain.User) string {
	if strings.TrimSpace(content) == "" {
		return content
	}
	return strings.ReplaceAll(content, "{{user}}", promptUserName(u))
}

// transcriptForRecall adapts stored rows to the recall query builder, which
// only needs the latest user text.
func transcriptForRecall(history []domain.Message) []adapters.ChatMessage {
	out := make([]adapters.ChatMessage, 0, len(history))
	for _, m := range history {
		if m.Role == domain.RoleUser || m.Role == domain.RoleAssistant {
			out = append(out, adapters.ChatMessage{Role: string(m.Role), Content: m.Content})
		}
	}
	return out
}

// GenericUserName is what a character calls a reader who has not chosen a name.
//
// Generic rather than derived, deliberately. The obvious fallback -- the local
// part of the email address -- means an address that has not opted into anything
// gets written into a prompt and sent to the model on every single turn, and the
// first thing anybody learns from a leaked transcript is a stranger's email.
const GenericUserName = "Friend"

// DefaultUserName is what a new account is given before they choose one.
//
// Assigned at registration rather than resolved lazily, so the name a character
// uses is stable and visible to the reader instead of silently changing.
const DefaultUserName = "Friend"

// promptUserName is the name substituted for {{user}}.
//
// Resolution order:
//
//  1. The username the reader chose or was assigned at registration. Every new
//     account gets the generic one, so this is almost always populated and is the
//     point of the field.
//  2. The display name, but only when it does not look like an email address.
//     DisplayName was historically defaulted to the email, so treating it as a
//     name unconditionally would still put addresses into prompts.
//  3. The generic name.
//
// Notably absent: the email address, or the part of it before the "@". A
// reader's address is theirs, and putting it into a prompt that is sent -- and,
// for consenting users, stored for training -- is how an identifier turns into a
// data point. A generic name costs nothing and names no one.
func promptUserName(u *domain.User) string {
	if name := strings.TrimSpace(deref(u.Username)); name != "" {
		return name
	}
	if name := strings.TrimSpace(u.DisplayName); name != "" && !looksLikeEmail(name) {
		return name
	}
	return GenericUserName
}

// looksLikeEmail reports whether s is shaped like an address.
//
// Used only to decide whether a display name is safe to speak to a model with. It
// is deliberately loose: a false positive costs a generic name, while a false
// negative puts an address in a prompt.
func looksLikeEmail(s string) bool {
	at := strings.Index(s, "@")
	// Any "@" with something on both sides counts.
	//
	// Requiring a dotted domain would let "reader@localhost" and "x@y" through,
	// and this check exists to decide whether a string may be *spoken to a model*.
	// The cost of being wrong in the cautious direction is one generic name; the
	// cost of being wrong the other way is an address in every prompt.
	return at > 0 && at < len(s)-1 && !strings.Contains(s, " ")
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// recallMemoryCtx is the context-rooted core of recallMemory: the HTTP
// handler wrapper below keeps the legacy call site compiling while the
// compatibility generator calls this directly.
func (s *Server) recallMemoryCtx(ctx context.Context, u *domain.User, characterID string, msgs []adapters.ChatMessage) string {
	if s.memory == nil {
		return ""
	}
	query := lastUserText(msgs)
	if query == "" {
		return ""
	}
	var charPtr *string
	if characterID != "" {
		charPtr = &characterID
	}
	rctx, cancel := context.WithTimeout(ctx, s.cfg.RetrievalTimeout)
	defer cancel()
	cards, err := s.memory.Recall(rctx, u.ID, charPtr, query)
	if err != nil {
		s.log.Warn("memory recall failed; continuing without memory",
			"error", err, "user", u.ID)
		return ""
	}
	if len(cards) == 0 {
		return ""
	}
	// Grace read-lock (overage subscription): unpaid past-due accounts
	// read only the free quota's worth, most-recent-first. Paid and
	// free accounts never reach this branch.
	cards = s.capGraceRecall(ctx, u.ID, cards)
	if len(cards) == 0 {
		return ""
	}
	block := retrieval.Format(cards)
	if block == "" {
		return ""
	}
	s.log.Debug("memory recall", "user", u.ID, "cards", len(cards))
	return block
}

// capGraceRecall enforces the overage read lock: accounts in unpaid
// grace read at most quota bytes, most-recent-first (predictable,
// matching the MemoryCards list order). Everyone else passes through
// untouched. Fail-open: any lookup error returns the full list.
func (s *Server) capGraceRecall(ctx context.Context, userID string, cards []store.RecalledCard) []store.RecalledCard {
	sub, err := s.store.MemorySub(ctx, userID)
	if err != nil || sub == nil || !sub.HasRow || sub.GraceSince == nil {
		return cards
	}
	if time.Now().UTC().Before(sub.ActiveUntil) {
		return cards
	}
	ordered := append([]store.RecalledCard(nil), cards...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].MemoryCard.CreatedAt.After(ordered[j].MemoryCard.CreatedAt)
	})
	var total int64
	out := ordered[:0]
	for _, c := range ordered {
		sz := int64(len(c.MemoryCard.Content)) + 4096
		if total+sz > s.cfg.MemoryQuotaBytes && len(out) > 0 {
			break
		}
		total += sz
		out = append(out, c)
	}
	return out
}

// activeStylePack resolves the account's steering pack directives for
// this turn: empty when none is set, or the owned pack's prompt text.
// Fail-open: any error means the house style, never a failed turn.
func (s *Server) activeStylePack(ctx context.Context, u *domain.User) string {
	id, err := s.store.StylePack(ctx, u.ID)
	if err != nil || id == "" {
		return ""
	}
	pack, err := premium.ByID(id)
	if err != nil {
		return ""
	}
	owned, err := s.store.HasEntitlement(ctx, u.ID, premium.FeatureID(id))
	if err != nil || !owned {
		return ""
	}
	return pack.Prompt
}
