package api

// Premium theme catalog (roster #6). Themes are CSS variable sets
// applied client-side; the backend sells the entitlement and serves
// the catalog. One-time purchase, owned forever.

import (
	"net/http"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Theme is one purchasable look.
type Theme struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Vars are the CSS custom properties the client applies when the
	// theme is active. Kept server-side so the catalog is versioned
	// with the code and clients never hardcode pack contents.
	Vars map[string]string `json:"vars"`
}

var themeCatalog = []Theme{
	{
		ID:   "midnight",
		Name: "Midnight",
		Vars: map[string]string{
			"--md-sys-color-background":        "#0d1117",
			"--md-sys-color-surface":           "#161b22",
			"--md-sys-color-surface-container": "#1c2128",
			"--md-sys-color-primary":           "#58a6ff",
			"--md-sys-color-on-surface":        "#e6edf3",
		},
	},
	{
		ID:   "ember",
		Name: "Ember",
		Vars: map[string]string{
			"--md-sys-color-background":        "#1a1210",
			"--md-sys-color-surface":           "#241a16",
			"--md-sys-color-surface-container": "#2d211b",
			"--md-sys-color-primary":           "#ff8a65",
			"--md-sys-color-on-surface":        "#f5e8e0",
		},
	},
	{
		ID:   "forest",
		Name: "Forest",
		Vars: map[string]string{
			"--md-sys-color-background":        "#0f1a12",
			"--md-sys-color-surface":           "#16241a",
			"--md-sys-color-surface-container": "#1d2d21",
			"--md-sys-color-primary":           "#7ee787",
			"--md-sys-color-on-surface":        "#e2f0e5",
		},
	},
	{
		ID:   "rose",
		Name: "Rose",
		Vars: map[string]string{
			"--md-sys-color-background":        "#1a1016",
			"--md-sys-color-surface":           "#241820",
			"--md-sys-color-surface-container": "#2d1f28",
			"--md-sys-color-primary":           "#f778ba",
			"--md-sys-color-on-surface":        "#f7e8f0",
		},
	},
}

// handleListThemes serves the premium theme catalog with owned/active
// state.
func (s *Server) handleListThemes(w http.ResponseWriter, r *http.Request, u *domain.User) {
	owned := map[string]bool{}
	if ents, err := s.store.ListEntitlements(r.Context(), u.ID); err == nil {
		for _, e := range ents {
			if e.ExpiresAt == nil || e.ExpiresAt.After(time.Now()) {
				owned[e.Feature] = true
			}
		}
	}
	out := make([]map[string]any, 0, len(themeCatalog))
	for _, t := range themeCatalog {
		out = append(out, map[string]any{
			"id": t.ID, "name": t.Name, "vars": t.Vars,
			"price": 40, "owned": owned["theme:"+t.ID],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"themes": out})
}

// handleBuyTheme purchases a theme (owned forever, 40 coins).
func (s *Server) handleBuyTheme(w http.ResponseWriter, r *http.Request, u *domain.User) {
	id := r.PathValue("id")
	found := false
	for _, t := range themeCatalog {
		if t.ID == id {
			found = true
		}
	}
	if !found {
		openAIErr(w, http.StatusNotFound, "unknown theme", "invalid_request_error")
		return
	}
	if _, err := s.store.PurchaseEntitlement(r.Context(), u.ID,
		"theme:"+id, 40, 0, "{}"); err == store.ErrInsufficientCoins {
		openAIErr(w, http.StatusPaymentRequired, "not enough coins", "insufficient_coins")
		return
	} else if err != nil {
		s.log.Error("theme purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "owned": true})
}
