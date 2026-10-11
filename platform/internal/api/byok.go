package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/adapters/oai"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// BYOK routes: write-only key management + the 50-coin monthly unlock.
//
// The key is stored encrypted at rest and NEVER returned after PUT --
// the GET endpoint reports presence + endpoint only. Zero-log semantics
// live in the completion path (completions.go), not here.

const byokProvider = "openai-compatible"

// buildUserModel assembles a per-request OpenAI-compatible adapter for
// a BYOK turn. Returns nil when the account is not BYOK-eligible or
// the store cannot answer (fail open: no BYOK, server models only).
func (s *Server) buildUserModel(ctx context.Context, userID string) (adapters.ModelPort, bool, error) {
	if s == nil || s.store == nil {
		return nil, false, nil
	}
	ok, endpoint, err := s.store.HasProviderKey(ctx, userID, byokProvider)
	if err != nil || !ok {
		return nil, false, err
	}
	active, _, err := s.store.ByokActive(ctx, userID)
	if err != nil || !active {
		return nil, false, err
	}
	_, key, _, err := s.store.ProviderKey(ctx, userID, byokProvider)
	if err != nil || key == "" {
		return nil, false, err
	}
	return s.oaiFor(endpoint, key), true, nil
}

// oaiFor builds a per-request OpenAI adapter against a user endpoint.
func (s *Server) oaiFor(endpoint, key string) adapters.ModelPort {
	return oai.New(oai.Options{BaseURL: endpoint, APIKey: key})
}

// handlePutProviderKey stores (or replaces) the caller's key after a
// live validation call against their endpoint. The plaintext is read
// from the request body, validated, encrypted, and never echoed back.
func (s *Server) handlePutProviderKey(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req struct {
		Endpoint string `json:"endpoint"`
		Key      string `json:"key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	endpoint := strings.TrimRight(strings.TrimSpace(req.Endpoint), "/")
	key := strings.TrimSpace(req.Key)
	if endpoint == "" || key == "" {
		openAIErr(w, http.StatusBadRequest,
			"endpoint and key are required", "invalid_request_error")
		return
	}
	if !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://127.0.0.1") &&
		!strings.HasPrefix(endpoint, "http://localhost") {
		openAIErr(w, http.StatusBadRequest,
			"endpoint must be https (loopback http allowed)", "invalid_request_error")
		return
	}
	// Validate before storing: ping the user's endpoint. A wrong key
	// should fail here, not on their first paid turn.
	if p, ok := s.oaiFor(endpoint, key).(adapters.Pinger); ok {
		if err := p.Ping(r.Context()); err != nil {
			openAIErr(w, http.StatusBadGateway,
				"could not reach the endpoint with that key", "provider_unreachable")
			return
		}
	}
	if err := s.store.SetProviderKey(r.Context(), u.ID, byokProvider, endpoint, key); err != nil {
		s.log.Error("byok store key", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not store key", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider": byokProvider, "endpoint": endpoint, "stored": true,
	})
}

// handleGetProviderKey reports presence and endpoint -- never the key.
func (s *Server) handleGetProviderKey(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ok, endpoint, err := s.store.HasProviderKey(r.Context(), u.ID, byokProvider)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not read key state", "server_error")
		return
	}
	active, until, err := s.store.ByokActive(r.Context(), u.ID)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not read entitlement", "server_error")
		return
	}
	resp := map[string]any{
		"provider": byokProvider, "has_key": ok,
		"active": active, "price_coins": store.ByokUnlockPrice,
	}
	if ok {
		resp["endpoint"] = endpoint
	}
	if active {
		resp["active_until"] = until.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleDeleteProviderKey wipes the stored key immediately.
func (s *Server) handleDeleteProviderKey(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if err := s.store.DeleteProviderKey(r.Context(), u.ID, byokProvider); err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not delete key", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// handleUnlockByok debits 50 coins and stamps the 30-day window.
func (s *Server) handleUnlockByok(w http.ResponseWriter, r *http.Request, u *domain.User) {
	until, err := s.store.GrantByokMonth(r.Context(), u.ID)
	if errors.Is(err, store.ErrInsufficientCoins) {
		openAIErr(w, http.StatusPaymentRequired,
			"not enough coins for the BYOK unlock", "insufficient_coins")
		return
	}
	if err != nil {
		s.log.Error("byok unlock", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not unlock BYOK", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active_until": until.UTC().Format(time.RFC3339),
		"charged_coins": store.ByokUnlockPrice,
	})
}
