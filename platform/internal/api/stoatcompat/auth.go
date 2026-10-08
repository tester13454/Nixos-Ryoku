package stoatcompat

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/auth"
)

// handleLogin exchanges platform email + password credentials for a Stoat
// session. It reuses the platform's own credential check and session store,
// so both the first-party API and this facade share one password policy, one
// throttle budget, and one revocation path.
func (f *Facade) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email        string `json:"email"`
		Password     string `json:"password"`
		FriendlyName string `json:"friendly_name"`
		// The MFA variant of DataLogin carries mfa_ticket instead.
		MFATicket string `json:"mfa_ticket"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidCredentials")
		return
	}
	if req.MFATicket != "" {
		// The platform has no second factor; say so plainly instead of
		// half-completing a challenge the fork cannot resolve.
		compatErr(w, http.StatusBadRequest, "MFANotSupported")
		return
	}
	u, err := f.store.UserByEmail(r.Context(), strings.TrimSpace(strings.ToLower(req.Email)))
	if err != nil || !auth.VerifyPassword(req.Password, u.PasswordHash) {
		compatErr(w, http.StatusUnauthorized, "InvalidCredentials")
		return
	}
	if u.Suspended {
		compatErr(w, http.StatusForbidden, "AccountSuspended")
		return
	}
	tok, err := f.auth.Issue()
	if err != nil {
		f.fail(w, "issue session", err)
		return
	}
	if err := f.store.PutSession(r.Context(), tok.Hash, u.ID, tok.ExpiresAt); err != nil {
		f.fail(w, "persist session", err)
		return
	}
	now := f.now()
	sessID, err := f.store.CompatID(r.Context(), "session", tok.Hash, now)
	if err != nil {
		f.fail(w, "session compat id", err)
		return
	}
	userID, err := f.store.CompatID(r.Context(), "user", u.ID, now)
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result":  "Success",
		"_id":     sessID,
		"user_id": userID,
		"token":   tok.Value,
		"name":    req.FriendlyName,
	})
}

// handleLogout revokes the session named by X-Session-Token. Unknown tokens
// still answer success so logout is idempotent from the client's view.
func (f *Facade) handleLogout(w http.ResponseWriter, r *http.Request) {
	if raw := r.Header.Get("X-Session-Token"); raw != "" {
		_ = f.store.DeleteSession(r.Context(), f.auth.Hash(raw))
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
