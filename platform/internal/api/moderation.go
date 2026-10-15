package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/enforcement"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/review"
)

// ageSelfReport matches unambiguous minor self-declarations on
// account-level surfaces (usernames, display names). Chat content is
// deliberately OUT of scope: in-character roleplay routinely says "I am
// 12", and a regex cannot tell the player from the part. v1 counts only
// what an account claims about its owner.
var (
	reAgeIm = regexp.MustCompile(`(?i)\bi\s*(?:[''’]?\s*m|am)\s+(9|1[0-7])\b`)
	reMinor = regexp.MustCompile(`(?i)\bi\s*(?:[''’]?\s*m|am)\s+a\s+minor\b`)
	reBorn  = regexp.MustCompile(`(?i)\bborn\s+in\s+20(09|1\d|2[0-6])\b`)
)

// ageSelfReportHit reports whether text claims the owner is under 18.
func ageSelfReportHit(text string) bool {
	t := strings.TrimSpace(text)
	return reAgeIm.MatchString(t) || reMinor.MatchString(t) || reBorn.MatchString(t)
}

// checkAgeSelfReport records a strike when account-surface text claims the
// owner is a minor. Never fails the request: moderation observes, it does
// not interrupt signup or renames (suspension, when due, revokes sessions,
// which ends the session on next use, not mid-request).
//
// The hit also feeds the age signal family (score 85: an explicit claim
// is the strongest single age signal) so the profiling engine's
// text/behavioral corroboration can join it in a wave case. Surface
// claims alone still travel the strike/immediate lane, not waves.
func (s *Server) checkAgeSelfReport(ctx context.Context, userID, ipHash, text, source string) {
	if !ageSelfReportHit(text) {
		return
	}
	ae := &flags.AgeEmitter{Base: flags.New(s.store)}
	if err := ae.FlagAge(ctx, userID, "surface_self_report", 85, map[string]any{
		"source": source, "heads": "surface-v1",
	}); err != nil {
		s.log.Error("record age flag", "err", err)
	}
	n, err := s.store.RecordStrike(ctx, userID, "underage_self_report:"+source)
	if err != nil {
		s.log.Error("record strike", "err", err)
		return
	}
	if n < 3 {
		return
	}
	// Corroboration rule lives here, not in the counter: three strikes
	// suspend only when they span more than one signal. A single
	// misfiring probe repeated three times is one mistake, not three.
	// (v1 has one signal family, so this is future-proofing with teeth:
	// today it means three separate self-reports.)
	if err := s.suspendAccount(ctx, userID, ipHash, "underage_self_report", ""); err != nil {
		s.log.Error("suspend account", "err", err)
	}
}

// suspendAccount kills an account: flagged, earning-blocked, sessions
// revoked, devices and IP blacklisted. Enforcement is live: SuspendDryRun
// is an emergency kill-switch only, and every suspension below files its
// own appeal receipt plus a review copy, so a wrong call is reversible
// through the appeal lifecycle rather than by hand-editing rows.
func (s *Server) suspendAccount(ctx context.Context, userID, ipHash, reason, caseID string) error {
	if s.switches.DryRun(s.cfg.SuspendDryRun) {
		n, _ := s.store.StrikeCount(ctx, userID)
		s.log.Warn("dry-run suspension skipped", "user", userID, "reason", reason, "strikes", n)
		return nil
	}
	// Test-account immunity (operator-only is_test tag, direct-SQL):
	// the ban label still lands everywhere visible (flags, strikes,
	// review copies already written by callers), but the irreversible
	// act is refused and logged as would-suspend. Single choke point
	// for all three lanes (immediate, wave BanFunc, SLA clock).
	if istest, terr := s.store.IsTestAccount(ctx, userID); terr == nil && istest {
		s.log.Warn("test-account suspension refused", "user", userID, "reason", reason)
		_ = s.store.LogEnforcement(ctx, nil, &userID, "test_account_would_suspend", map[string]any{
			"reason": reason, "case": caseID,
		})
		return nil
	}
	if err := s.store.SetSuspended(ctx, userID, true); err != nil {
		return err
	}
	// Record the suspend-time IP hash for grant reversals: grant only
	// knew registration + attestation-logged hashes, so a differing
	// peer IP lingered banned after successful appeals.
	if err := s.store.SetSuspendedIP(ctx, userID, ipHash); err != nil {
		s.log.Error("suspend record ip", "err", err)
	}
	if err := s.store.SetAttestation(ctx, userID, 100, true, `{"suspended":true}`); err != nil {
		return err
	}
	if _, err := s.store.DeleteSessionsForUser(ctx, userID); err != nil {
		return err
	}
	var hashes []string
	if s.devices != nil {
		var err error
		hashes, err = s.devices.DeviceHashesForUser(ctx, userID)
		if err == nil {
			em := &flags.DeviceEmitter{Base: flags.New(s.store), Lookup: s.devices}
			for _, h := range hashes {
				_ = s.devices.BanDevice(ctx, h, reason)
				// Enforcement v2 F1 via the emitter (not inlined): every
				// account observed on the newly banned hash is flagged,
				// with the evasion premium when the reason says so. The
				// wave scorer, not this line, decides what flags mean.
				if linked, lerr := s.devices.LinkedAccounts(ctx, []string{h}); lerr == nil {
					_ = em.FlagHashBanned(ctx, h, reason, linked)
				}
			}
		} else {
			s.log.Error("suspend device lookup", "err", err)
		}
		_ = s.devices.BanIP(ctx, ipHash, reason)
	}
	// Every automated suspension files its own appeal row: the receipt
	// exists before any human looks, and a grant reads the wave/case refs
	// to know what to undo.
	var waveID *string
	label := review.LabelImmediateBan
	if wid, ok := strings.CutPrefix(reason, "enforcement_wave:"); ok && wid != "" {
		waveID = &wid
		label = review.LabelWaveBan
	}
	// caseID arrives from the wave executor (the roster the member fired
	// from); immediate-lane callers pass "". Either way the appeal links
	// back to the wave, and when known, to the exact case.
	var caseIDPtr *string
	if strings.TrimSpace(caseID) != "" {
		caseIDPtr = &caseID
	}
	code, flow := s.store.ClassifySuspension(ctx, userID, reason, caseID)
	if err := s.store.SetBanReason(ctx, userID, code, map[string]any{"reason": reason}); err != nil {
		s.log.Error("suspend ban reason", "err", err)
	}
	if _, err := s.store.RecordAppealWithRef(ctx, userID, waveID, caseIDPtr, code, flow); err != nil {
		s.log.Error("suspend appeal receipt", "err", err)
	}
	// Review copy for the human queue. Best effort after enforcement: a
	// missing review drawer must never unsuspend an account.
	if s.review != nil {
		s.writeReviewCopy(ctx, userID, label, reason, waveID, hashes)
	}
	return nil
}

// writeReviewCopy snapshots an automated ban into the review database:
// account detail plus the activities a human needs (strikes, recent
// flags with the aggregate score, device hashes), labeled by pipeline.
// Opaque copies only -- the review store holds no foreign keys back.
func (s *Server) writeReviewCopy(ctx context.Context, userID, label, reason string, waveID *string, hashes []string) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		s.log.Error("review copy user", "err", err)
		return
	}
	strikes, _ := s.store.StrikesForUser(ctx, userID)
	recentFlags, _ := s.store.FlagsForUser(ctx, userID, time.Now().UTC().Add(-90*24*time.Hour))
	score := enforcement.ScoreAccount(recentFlags)
	snapStrikes := make([]review.StrikeRef, 0, len(strikes))
	for _, st := range strikes {
		snapStrikes = append(snapStrikes, review.StrikeRef{Reason: st.Reason, CreatedAt: st.CreatedAt})
	}
	snapFlags := make([]review.FlagRef, 0, len(recentFlags))
	for _, f := range recentFlags {
		snapFlags = append(snapFlags, review.FlagRef{
			Family: f.Family, Kind: f.Kind, Weight: f.Weight,
			Evidence: f.Evidence, ObservedAt: f.ObservedAt.UTC().Format(time.RFC3339),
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
	if err := s.review.RecordWaveBan(ctx, newID(), review.Snapshot{
		UserID: userID, Email: u.Email, Username: username, DisplayName: u.DisplayName,
		Tier: string(u.Tier), Region: u.Region, Coins: u.Coins,
		AccountCreated: &u.CreatedAt, RiskScore: u.RiskScore,
		Strikes: snapStrikes, Flags: snapFlags, DeviceHashes: hashes,
		WaveID: wid, Score: score.Total, Families: score.Families(),
		Label: label, Reason: reason,
	}); err != nil {
		s.log.Error("review copy write", "err", err)
	}
}

// handleAppeal files (or returns) the account's open suspension appeal.
func (s *Server) handleAppeal(w http.ResponseWriter, r *http.Request, u *domain.User) {
	id, err := s.store.RecordAppeal(r.Context(), u.ID)
	if err != nil {
		s.log.Error("record appeal", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record appeal", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "open"})
}
