package stoatcompat

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// ageSelfReport mirrors internal/api's check, which this package cannot
// import back. Same patterns, same scope: account surfaces only, never
// chat content (in-character roleplay is not a confession).
var (
	reAgeIm = regexp.MustCompile(`(?i)\bi\s*(?:[''’]?\s*m|am)\s+(9|1[0-7])\b`)
	reMinor = regexp.MustCompile(`(?i)\bi\s*(?:[''’]?\s*m|am)\s+a\s+minor\b`)
	reBorn  = regexp.MustCompile(`(?i)\bborn\s+in\s+20(09|1\d|2[0-6])\b`)
)

func ageSelfReportHit(text string) bool {
	t := strings.TrimSpace(text)
	return reAgeIm.MatchString(t) || reMinor.MatchString(t) || reBorn.MatchString(t)
}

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
		// TosAccepted confirms the owner agreed to the ToS, Privacy Policy
		// and Community Guidelines. Registration is refused without it.
		TosAccepted bool `json:"tos_accepted"`
		// Device carries pre-registration stable signals for the
		// banned-device check. Optional: absent means unchecked at the door
		// (the post-login attestation still records and gates).
		Device *attest.DeviceSignals `json:"device,omitempty"`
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
	if !req.TosAccepted {
		compatErr(w, http.StatusBadRequest, "TermsAcceptanceRequired")
		return
	}
	if _, err := f.store.UserByEmail(r.Context(), email); err == nil {
		compatErr(w, http.StatusConflict, "EmailInUse")
		return
	}
	ipHash := attest.IPHashOrEmpty(tokenSecret, peerIP(r), time.Now())
	// Re-registration block, before the password hash burns CPU: banned
	// devices and IPs never get an account. Fail-open when the devices
	// store is absent; fail closed on a positive match. The message stays
	// neutral (no ban oracle).
	if f.devices != nil {
		if req.Device != nil {
			if banned, err := f.devices.IsBannedDevice(r.Context(), attest.StableHash(req.Device.Signals())); err == nil && banned {
				compatErr(w, http.StatusForbidden, "RegistrationUnavailable")
				return
			}
		}
		if banned, err := f.devices.IsBannedIP(r.Context(), ipHash); err == nil && banned {
			compatErr(w, http.StatusForbidden, "RegistrationUnavailable")
			return
		}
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
	now := time.Now().UTC()
	policyVer := store.PolicyVersion
	u := &domain.User{
		ID: newPlatformID(), Email: email, DisplayName: name,
		PasswordHash: hash, Tier: domain.TierFree, GeoTier: "B",
		// Confirmed at signup (registration refuses without it).
		AgeVerified: true,
		// ToS/Privacy acceptance, stamped like any other agreement.
		TosAgreedAt: &now,
		PolicyVersion: &policyVer,
		// Blocked until a clean onboarding attestation clears it. The
		// IP hash is empty when no secret is configured (tooling), in
		// which case velocity attribution is skipped server-side.
		CoinEarningBlocked: true,
		RegistrationIPHash: ipHash,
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
	// Underage self-report on the chosen display name strikes (never
	// blocks signup: suspension revokes sessions, ending access on next
	// use rather than mid-request).
	if ageSelfReportHit(name) {
		if n, err := f.store.RecordStrike(r.Context(), u.ID, "underage_self_report:display_name"); err == nil && n >= 3 {
			f.suspend(r.Context(), u.ID, ipHash, "underage_self_report")
		} else if err != nil {
			f.log.Error("record strike", "err", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// suspend mirrors the first-party suspension path (see internal/api
// moderation.go): flag, earning-block, session revocation, device and IP
// blacklist. Duplicated rather than shared because the facade cannot
// import the api package back. Dry-run is the default; going live is an
// explicit SetSuspendDryRun(false).
func (f *Facade) suspend(ctx context.Context, userID, ipHash, reason string) {
	if f.suspendDryRun {
		f.log.Warn("dry-run suspension skipped", "user", userID, "reason", reason)
		return
	}
	if err := f.store.SetSuspended(ctx, userID, true); err != nil {
		f.log.Error("suspend account", "err", err)
		return
	}
	if err := f.store.SetAttestation(ctx, userID, 100, true, `{"suspended":true}`); err != nil {
		f.log.Error("suspend attestation", "err", err)
		return
	}
	if _, err := f.store.DeleteSessionsForUser(ctx, userID); err != nil {
		f.log.Error("suspend revoke sessions", "err", err)
		return
	}
	if f.devices != nil {
		// Best effort per list: a failed device ban must not skip the IP
		// ban or leave the account half-suspended.
		if hashes, err := f.devices.DeviceHashesForUser(ctx, userID); err == nil {
			for _, h := range hashes {
				_ = f.devices.BanDevice(ctx, h, reason)
			}
		} else {
			f.log.Error("suspend device lookup", "err", err)
		}
		_ = f.devices.BanIP(ctx, ipHash, reason)
	}
}
