package api

// Character endpoints (Phase 2).
//
// These exist because `character_id` was accepted from the client with no
// matching server-side ownership: the `characters` table had no Go code at all,
// so a value either matched a pre-seeded row or caused a foreign-key 500.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

func (s *Server) handleListCharacters(w http.ResponseWriter, r *http.Request, u *domain.User) {
	chars, err := s.store.ListCharacters(r.Context(), u.ID, 500)
	if err != nil {
		s.log.Error("list characters", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load characters", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"characters": chars})
}

func (s *Server) handleGetCharacter(w http.ResponseWriter, r *http.Request, u *domain.User) {
	c, err := s.store.CharacterForUser(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		if isNotFound(err) {
			openAIErr(w, http.StatusNotFound, "character not found", "invalid_request_error")
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not load character", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"character": c})
}

type importCharacterRequest struct {
	Card struct {
		Name        string `json:"name"`
		Creator     string `json:"creator"`
		Description string `json:"description"`
		Personality string `json:"personality"`
		Scenario    string `json:"scenario"`
		FirstMes    string `json:"first_mes"`
		MesExample  string `json:"mes_example"`
		// AlternateGreetings are alternative openers. They are imported rather
		// than generated: the author's own alternatives are the point of the
		// field, and a synthesised greeting would be indistinguishable from one
		// they wrote.
		AlternateGreetings      []string `json:"alternate_greetings"`
		SystemPrompt            string   `json:"system_prompt"`
		PostHistoryInstructions string   `json:"post_history_instructions"`
		Tags                    []string `json:"tags"`
		AvatarURL               string   `json:"avatar_url"`
		ContentRating           string   `json:"content_rating"`
		Lorebook                string   `json:"lorebook"`
	} `json:"character_card"`
	// imported_history is the user's own prior conversation with this card.
	History []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"imported_history"`
	// Source labels where the card came from, for provenance.
	Source string `json:"source"`
	// Title for the created conversation.
	Title string `json:"title"`
	// Model for the created conversation.
	Model string `json:"model"`
}

// handleImportCharacter imports a card plus an optional transcript.
//
// This is the server side of the client-side extractor: the browser does the
// fetching and normalisation, then hands over a standard payload. The platform
// never holds or requests third-party credentials.
func (s *Server) handleImportCharacter(w http.ResponseWriter, r *http.Request, u *domain.User) {
	// Age holds freeze bot creation alongside earning: an account under
	// underage investigation cannot add new bots, but keeps reading and
	// chatting so the monitor has behavior to judge.
	if u.AgeHold {
		openAIErr(w, http.StatusForbidden,
			"bot creation is frozen while your account is under age review", "age_hold")
		return
	}
	var req importCharacterRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}

	// Untrusted text on its way to becoming instructions. A card's system_prompt
	// replaces ours, so without this a pasted card could speak with the
	// authority of the system role.
	clean := store.SanitizeTextCard{
		Description:             req.Card.Description,
		Personality:             req.Card.Personality,
		Scenario:                req.Card.Scenario,
		FirstMes:                req.Card.FirstMes,
		MesExample:              req.Card.MesExample,
		SystemPrompt:            req.Card.SystemPrompt,
		PostHistoryInstructions: req.Card.PostHistoryInstructions,
		AlternateGreetings:      req.Card.AlternateGreetings,
		Lorebook:                req.Card.Lorebook,
	}
	clean.Sanitise()
	req.Card.Description = clean.Description
	req.Card.Personality = clean.Personality
	req.Card.Scenario = clean.Scenario
	req.Card.FirstMes = clean.FirstMes
	req.Card.MesExample = clean.MesExample
	req.Card.SystemPrompt = clean.SystemPrompt
	req.Card.PostHistoryInstructions = clean.PostHistoryInstructions
	req.Card.AlternateGreetings = clean.AlternateGreetings
	req.Card.Lorebook = clean.Lorebook

	// Daily allowance before any provider or parsing work is done, so a caller
	// who is over the limit costs nothing. Released again below if the import
	// itself fails.
	if err := s.store.ClaimRateLimit(r.Context(), u.ID, store.Today(), "import", s.cfg.ImportDailyLimit); err != nil {
		if errors.Is(err, store.ErrRateLimited) {
			openAIErr(w, http.StatusTooManyRequests,
				"daily import limit reached, try again tomorrow", "rate_limit_error")
			return
		}
		s.log.Error("claim import allowance", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not import", "server_error")
		return
	}
	importClaimed := true
	// Anything past this point must release the claim if it does not land.
	defer func() {
		if importClaimed {
			s.store.ReleaseRateLimit(r.Context(), u.ID, store.Today(), "import")
		}
	}()

	name := strings.TrimSpace(req.Card.Name)
	if name == "" {
		openAIErr(w, http.StatusBadRequest, "character_card.name is required", "invalid_request_error")
		return
	}
	if len(req.History) > 5000 {
		openAIErr(w, http.StatusRequestEntityTooLarge,
			"imported_history is limited to 5000 messages", "invalid_request_error")
		return
	}

	source := req.Source
	if source == "" {
		source = "import"
	}
	owner := "import:" + source
	card := &domain.Character{
		UserID:                  u.ID,
		Name:                    name,
		Creator:                 req.Card.Creator,
		Description:             clean.Description,
		Personality:             clean.Personality,
		Scenario:                clean.Scenario,
		FirstMes:                clean.FirstMes,
		MesExample:              clean.MesExample,
		AlternateGreetings:      clean.AlternateGreetings,
		SystemPrompt:            clean.SystemPrompt,
		PostHistoryInstructions: clean.PostHistoryInstructions,
		Tags:                    req.Card.Tags,
		AvatarURL:               req.Card.AvatarURL,
		ContentRating:           req.Card.ContentRating,
		Lorebook:                clean.Lorebook,
		OwnerSource:             owner,
		ContentHash: cardDigest(req.Card.Name, clean.Description,
			clean.Personality, clean.Scenario, clean.FirstMes),
	}

	saved, err := s.store.UpsertCharacter(r.Context(), card)
	if err == nil {
		// The card is stored, so the allowance is spent.
		importClaimed = false
	}
	if err != nil {
		s.log.Error("import character", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not save character", "server_error")
		return
	}

	title := req.Title
	if title == "" {
		title = name
	}
	model := req.Model
	if model == "" {
		model = s.cfg.ModelDefault
	}
	conv := &domain.Conversation{ID: newID(), UserID: u.ID, Title: title, Model: model}
	cid := saved.ID
	conv.CharacterID = &cid
	if err := s.store.CreateConversation(r.Context(), conv); err != nil {
		s.log.Error("import conversation", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not save conversation", "server_error")
		return
	}

	imported := 0
	if len(req.History) > 0 {
		msgs := make([]domain.Message, 0, len(req.History))
		for _, h := range req.History {
			role := domain.RoleUser
			if h.Role == "assistant" || h.Role == "character" {
				role = domain.RoleAssistant
			}
			if strings.TrimSpace(h.Content) == "" {
				continue
			}
			msgs = append(msgs, domain.Message{Role: role, Content: h.Content, Model: model})
		}
		imported, err = s.store.ImportMessages(r.Context(), conv.ID, u.ID, msgs)
		if err != nil {
			s.log.Error("import messages", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not save history", "server_error")
			return
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"character":       saved,
		"conversation_id": conv.ID,
		"messages":        imported,
	})
}

// cardDigest fingerprints the parts of a card that define its behaviour.
// Used for idempotent re-import; deliberately excludes avatar bytes so a
// re-download of the same persona does not create a duplicate row.
func cardDigest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strings.TrimSpace(p)))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func isNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}

// handleCreateCharacter builds a character from scratch (roster #5):
// same sanitisation and insert path as import, no transcript, and it
// stays private — publishing to Discover is a separate 15-coin step
// via the publish route.
func (s *Server) handleCreateCharacter(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req importCharacterRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if strings.TrimSpace(req.Card.Name) == "" {
		openAIErr(w, http.StatusBadRequest, "a character needs a name", "invalid_request_error")
		return
	}

	clean := store.SanitizeTextCard{
		Description:             req.Card.Description,
		Personality:             req.Card.Personality,
		Scenario:                req.Card.Scenario,
		FirstMes:                req.Card.FirstMes,
		MesExample:              req.Card.MesExample,
		SystemPrompt:            req.Card.SystemPrompt,
		PostHistoryInstructions: req.Card.PostHistoryInstructions,
		AlternateGreetings:      req.Card.AlternateGreetings,
		Lorebook:                req.Card.Lorebook,
	}
	clean.Sanitise()

	creator := strings.TrimSpace(u.DisplayName)
	if creator == "" {
		creator = u.Email
	}
	c := &domain.Character{
		ID:            newID(),
		UserID:        u.ID,
		Name:          strings.TrimSpace(req.Card.Name),
		Creator:       creator,
		Description:   clean.Description,
		Personality:   clean.Personality,
		Scenario:      clean.Scenario,
		FirstMes:      clean.FirstMes,
		MesExample:    clean.MesExample,
		AlternateGreetings: clean.AlternateGreetings,
		SystemPrompt:  clean.SystemPrompt,
		PostHistoryInstructions: clean.PostHistoryInstructions,
		Tags:          req.Card.Tags,
		AvatarURL:     strings.TrimSpace(req.Card.AvatarURL),
		ContentRating: strings.TrimSpace(req.Card.ContentRating),
		Lorebook:      clean.Lorebook,
		OwnerSource:   "user",
	}
	if c.ContentRating == "" {
		c.ContentRating = "safe"
	}
	if _, err := s.store.UpsertCharacter(r.Context(), c); err != nil {
		s.log.Error("create character", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not create character", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": c.ID, "name": c.Name})
}
