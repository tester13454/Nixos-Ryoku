package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/premium"
	"github.com/mst/charplatform/internal/store"
)

// Prompt inspection.
//
// Roleplay quality is impossible to tune blind: when a reply comes out flat there
// is no way to tell whether the card was never sent, a macro went unresolved, the
// history was trimmed in the wrong place, or the model simply wanted a different
// temperature. Each of those looks identical from the outside.
//
// So the assembled prompt is available for inspection. It carries only material
// the caller already owns -- their own character card, their own conversation, and
// what the model remembered about them -- and never another character's card or
// any backend configuration.

// handlePromptPreview returns exactly what would be sent for this chat, without
// generating anything or spending a turn.
func (s *Server) handlePromptPreview(w http.ResponseWriter, r *http.Request, u *domain.User) {
	convID := strings.TrimSpace(r.URL.Query().Get("conversation"))
	if convID == "" {
		openAIErr(w, http.StatusBadRequest, "conversation is required", "invalid_request")
		return
	}
	conv, err := s.resolveConversation(r, u, convID)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "conversation not found", "not_found")
		return
	}
	var char *domain.Character
	switch {
	case conv.CharacterID != nil && *conv.CharacterID != "":
		char, err = s.store.CharacterForUser(r.Context(), u.ID, *conv.CharacterID)
	case len(conv.CharacterIDs) > 0:
		char, err = s.store.CharacterForUser(r.Context(), u.ID, conv.CharacterIDs[0])
	}
	if err != nil || char == nil {
		openAIErr(w, http.StatusNotFound, "character not found", "not_found")
		return
	}
	history, err := s.store.ChannelMessages(r.Context(), u.ID, conv.ID, store.ChannelMessageQuery{
		Limit: 50, Sort: "Latest",
	})
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "history unavailable", "server_error")
		return
	}
	user := promptUserName(u)
	model := strings.TrimSpace(conv.Model)
	if model == "" {
		model = s.cfg.ModelDefault
	}
	msgs := buildPrompt(promptInput{
		Char:     char,
		UserName: user,
		Group:    conv.Kind == domain.ConversationGroup,
		Memory:   s.recallMemoryCtx(r.Context(), u, char.ID, transcriptForRecall(history)),
		History:  s.trimTranscript(s.transcript(r.Context(), u, conv, history)),
		Greeting: greetingFor(char, user, history, s.cfg.ModelContextTokens),
		StylePack: func() string {
			id, err := s.store.StylePack(r.Context(), u.ID)
			if err != nil || id == "" {
				return ""
			}
			p, err := premium.ByID(id)
			if err != nil {
				return ""
			}
			return p.Prompt
		}(),
	}, model)

	rendered := make([]map[string]string, 0, len(msgs))
	for _, m := range msgs {
		rendered = append(rendered, map[string]string{"role": m.Role, "content": m.Content})
	}
	writeJSONIndented(w, http.StatusOK, map[string]any{
		"model":     model,
		"family":    familyName(familyFor(model)),
		"character": char.Name,
		"messages":  rendered,
		// The prompt as one blob, which is what a model actually reads once its
		// template has packed it.
		"transcript": flattenPrompt(rendered),
	})
}

func familyName(f promptFamily) string {
	if f == familyStrict {
		return "strict"
	}
	return "lenient"
}

func flattenPrompt(msgs []map[string]string) string {
	var b strings.Builder
	for _, m := range msgs {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("[" + strings.ToUpper(m["role"]) + "]\n")
		b.WriteString(m["content"])
	}
	return b.String()
}

func writeJSONIndented(w http.ResponseWriter, status int, payload any) {
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		http.Error(w, "encode failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

// resolveConversation accepts either id shape a caller might hold.
//
// The OpenAI-shaped API deals in platform ids while the compatibility client deals
// in protocol ids, and an inspector that only understood one of them would be
// unusable from half the callers that could most use it.
func (s *Server) resolveConversation(r *http.Request, u *domain.User, id string) (*domain.Conversation, error) {
	if conv, err := s.store.ConversationForUser(r.Context(), u.ID, id); err == nil {
		return conv, nil
	}
	platformID, err := s.store.PlatformIDByCompatID(r.Context(), "channel", id)
	if err != nil {
		return nil, err
	}
	return s.store.ConversationForUser(r.Context(), u.ID, platformID)
}
