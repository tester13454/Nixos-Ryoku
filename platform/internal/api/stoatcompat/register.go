package stoatcompat

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// handleAccountCreate registers a platform account from the fork's sign-up
// form. It enforces the same rules as the first-party registration (email
// shape, minimum password length, unique email) so both doors issue
// equivalent accounts. The fork logs in immediately afterwards because the
// discovery document advertises email verification as disabled — this
// backend has no mailer, so there is no verification step to complete.
func (f *Facade) handleAccountCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		// AgeVerified confirms the owner is 18 or older. Registration is
		// refused without it: the age gate lives at signup, not in settings.
		AgeVerified bool `json:"age_verified"`
		// Region selects the training-data default (opt-out everywhere
		// except the opt-in regions; empty fails safe to opt-in).
		Region string `json:"region"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidCredentials")
		return
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	if !strings.Contains(email, "@") || len(req.Password) < 10 {
		compatErr(w, http.StatusBadRequest, "InvalidCredentials")
		return
	}
	if !req.AgeVerified {
		compatErr(w, http.StatusBadRequest, "AgeVerificationRequired")
		return
	}
	if _, err := f.store.UserByEmail(r.Context(), email); err == nil {
		compatErr(w, http.StatusConflict, "EmailInUse")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		f.fail(w, "hash password", err)
		return
	}
	name := email
	if i := strings.Index(name, "@"); i > 0 {
		name = name[:i]
	}
	u := &domain.User{
		ID: newPlatformID(), Email: email, DisplayName: name,
		PasswordHash: hash, Tier: domain.TierFree, GeoTier: "B",
		// Confirmed at signup (registration refuses without it).
		AgeVerified: true,
		// Blocked until a clean onboarding attestation clears it. The
		// IP hash is empty when no secret is configured (tooling), in
		// which case velocity attribution is skipped server-side.
		CoinEarningBlocked: true,
		RegistrationIPHash: attest.IPHashOrEmpty(tokenSecret, peerIP(r), time.Now()),
	}
	// Training-data default follows the region, stamped like a real
	// opt-in click. No geo fallback here: this door has no country
	// resolution, and only an explicit region may opt someone in.
	// Anything not shaped like an alpha-2 code lands on empty, which
	// fails safe to opt-in.
	region := strings.ToUpper(strings.TrimSpace(req.Region))
	if !store.IsKnownCountry(region) {
		region = ""
	}
	u.Region = region
	if store.DefaultTrainingConsent(u.Region) {
		ver := store.CurrentConsentVersion
		now := time.Now().UTC()
		u.ConsentTraining = true
		u.ConsentVersion = &ver
		u.ConsentAt = &now
	}
	if err := f.store.CreateUser(r.Context(), u); err != nil {
		f.fail(w, "create user", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
