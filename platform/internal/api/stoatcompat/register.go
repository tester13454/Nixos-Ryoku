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
	"github.com/mst/charplatform/internal/enforcement"
	"github.com/mst/charplatform/internal/geoasn"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/mail"
	"github.com/mst/charplatform/internal/review"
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
		// Neutral response: never reveal whether the address is registered.
		f.log.Info("stoat register for an existing address", "email", email, "remote", peerIP(r))
		writeJSON(w, http.StatusOK, map[string]any{})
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
	// Geo parity with the first-party door (WS-D): the ASN table (when
	// wired) resolves the peer IP like registration does. Fail-open B:
	// unmapped IPs must not be priced differently per door.
	geoTier := "B"
	if f.geoasn != nil {
		if info, ok := f.geoasn.Lookup(peerIP(r)); ok && info.Country != "" {
			if t, _ := geoasn.TierFor(info.Country); t != "" {
				geoTier = t
			}
		}
	}
	u := &domain.User{
		ID: newPlatformID(), Email: email, DisplayName: name,
		PasswordHash: hash, Tier: domain.TierFree, GeoTier: geoTier,
		// Confirmed at signup (registration refuses without it).
		AgeVerified: true,
		// ToS/Privacy acceptance, stamped like any other agreement.
		TosAgreedAt:   &now,
		PolicyVersion: &policyVer,
		// Blocked at registration; only a verified Linkvertise strict hash unblocks. The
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
	// Issue a verification link so Stoat-registered accounts can verify
	// their address through the first-party flow. Best effort: a failure
	// here must not block registration.
	if raw, err := f.store.IssueEmailVerifyToken(r.Context(), u.ID, store.VerifyTokenTTL); err == nil {
		subject, body := mail.VerifyLinkBody(f.baseURL, raw)
		_, _ = f.store.EnqueueMail(r.Context(), u.Email, mail.TemplateVerifyLink, subject, body)
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// suspend mirrors the first-party suspension path (see internal/api
// moderation.go): flag, earning-block, session revocation, device and IP
// blacklist, appeal receipt, review copy. Duplicated rather than shared
// because the facade cannot import the api package back. Enforcement is
// live; SuspendDryRun is an emergency kill-switch only.
func (f *Facade) suspend(ctx context.Context, userID, ipHash, reason string) {
	dry := f.suspendDryRun
	if f.switches != nil {
		dry = f.switches.DryRun(dry)
	}
	if dry {
		f.log.Warn("dry-run suspension skipped", "user", userID, "reason", reason)
		return
	}
	// Test-account immunity, mirroring first-party suspendAccount:
	// the ban label still lands everywhere visible (callers flag and
	// file receipts before/after), but the irreversible act refuses.
	if istest, terr := f.store.IsTestAccount(ctx, userID); terr == nil && istest {
		f.log.Warn("test-account suspension refused", "user", userID, "reason", reason)
		_ = f.store.LogEnforcement(ctx, nil, &userID, "test_account_would_suspend", map[string]any{
			"reason": reason,
		})
		return
	}
	if err := f.store.SetSuspended(ctx, userID, true); err != nil {
		f.log.Error("suspend account", "err", err)
		return
	}
	// Same suspend-time IP record as the first-party path, so grant
	// reversals unban exactly what the ban banned.
	if err := f.store.SetSuspendedIP(ctx, userID, ipHash); err != nil {
		f.log.Error("suspend record ip", "err", err)
	}
	if err := f.store.SetAttestation(ctx, userID, 100, true, `{"suspended":true}`); err != nil {
		f.log.Error("suspend attestation", "err", err)
		return
	}
	if _, err := f.store.DeleteSessionsForUser(ctx, userID); err != nil {
		f.log.Error("suspend revoke sessions", "err", err)
		return
	}
	var hashes []string
	if f.devices != nil {
		// Best effort per list: a failed device ban must not skip the IP
		// ban or leave the account half-suspended.
		var err error
		hashes, err = f.devices.DeviceHashesForUser(ctx, userID)
		if err == nil {
			em := &flags.DeviceEmitter{Base: flags.New(f.store), Lookup: f.devices}
			for _, h := range hashes {
				_ = f.devices.BanDevice(ctx, h, reason)
				// Same F1 linkage as the first-party path, via the
				// shared emitter (including the evasion premium).
				if linked, lerr := f.devices.LinkedAccounts(ctx, []string{h}); lerr == nil {
					_ = em.FlagHashBanned(ctx, h, reason, linked)
				}
			}
		} else {
			f.log.Error("suspend device lookup", "err", err)
		}
		_ = f.devices.BanIP(ctx, ipHash, reason)
	}
	// Same receipts as the first-party path: an appeal row so the ban is
	// reviewable, and a review snapshot so a human can decide it.
	var waveID *string
	label := review.LabelImmediateBan
	if wid, ok := strings.CutPrefix(reason, "enforcement_wave:"); ok && wid != "" {
		waveID = &wid
		label = review.LabelWaveBan
	}
	code, flow := f.store.ClassifySuspension(ctx, userID, reason, "")
	if err := f.store.SetBanReason(ctx, userID, code, map[string]any{"reason": reason}); err != nil {
		f.log.Error("suspend ban reason", "err", err)
	}
	if _, err := f.store.RecordAppealWithRef(ctx, userID, waveID, nil, code, flow); err != nil {
		f.log.Error("suspend appeal receipt", "err", err)
	}
	if f.review != nil {
		f.writeReviewCopy(ctx, userID, label, reason, waveID, hashes)
	}
}

// writeReviewCopy snapshots a facade-originated ban for human review.
// Same shape as the first-party copy: account detail plus strikes, recent
// flags with the aggregate score, and device hashes, labeled by pipeline.
func (f *Facade) writeReviewCopy(ctx context.Context, userID, label, reason string, waveID *string, hashes []string) {
	u, err := f.store.UserByID(ctx, userID)
	if err != nil {
		f.log.Error("review copy user", "err", err)
		return
	}
	strikes, _ := f.store.StrikesForUser(ctx, userID)
	recentFlags, _ := f.store.FlagsForUser(ctx, userID, f.now().UTC().Add(-90*24*time.Hour))
	score := enforcement.ScoreAccount(recentFlags)
	snapStrikes := make([]review.StrikeRef, 0, len(strikes))
	for _, st := range strikes {
		snapStrikes = append(snapStrikes, review.StrikeRef{Reason: st.Reason, CreatedAt: st.CreatedAt})
	}
	snapFlags := make([]review.FlagRef, 0, len(recentFlags))
	for _, fl := range recentFlags {
		snapFlags = append(snapFlags, review.FlagRef{
			Family: fl.Family, Kind: fl.Kind, Weight: fl.Weight,
			Evidence: fl.Evidence, ObservedAt: fl.ObservedAt.UTC().Format(time.RFC3339),
		})
	}
	wid := ""
	if waveID != nil {
		wid = *waveID
	}
	username := ""
	if u.Username != nil {
		username = *u.Username
	}
	if err := f.review.RecordWaveBan(ctx, newPlatformID(), review.Snapshot{
		UserID: userID, Email: u.Email, Username: username, DisplayName: u.DisplayName,
		Tier: string(u.Tier), Region: u.Region, Coins: u.Coins,
		AccountCreated: &u.CreatedAt, RiskScore: u.RiskScore,
		Strikes: snapStrikes, Flags: snapFlags, DeviceHashes: hashes,
		WaveID: wid, Score: score.Total, Families: score.Families(),
		Label: label, Reason: reason,
	}); err != nil {
		f.log.Error("review copy write", "err", err)
	}
}
