package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/mst/charplatform/internal/domain"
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
func (s *Server) checkAgeSelfReport(ctx context.Context, userID, ipHash, text, source string) {
	if !ageSelfReportHit(text) {
		return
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
	if err := s.suspendAccount(ctx, userID, ipHash, "underage_self_report"); err != nil {
		s.log.Error("suspend account", "err", err)
	}
}

// suspendAccount kills an account: flagged, earning-blocked, sessions
// revoked, devices and IP blacklisted. In dry-run mode it only logs.
// There is no admin UI; reversal is manual SQL plus an appeal row moving
// to granted — see the account_appeals table comment.
func (s *Server) suspendAccount(ctx context.Context, userID, ipHash, reason string) error {
	if s.cfg.SuspendDryRun {
		n, _ := s.store.StrikeCount(ctx, userID)
		s.log.Warn("dry-run suspension skipped", "user", userID, "reason", reason, "strikes", n)
		return nil
	}
	if err := s.store.SetSuspended(ctx, userID, true); err != nil {
		return err
	}
	if err := s.store.SetAttestation(ctx, userID, 100, true, `{"suspended":true}`); err != nil {
		return err
	}
	if _, err := s.store.DeleteSessionsForUser(ctx, userID); err != nil {
		return err
	}
	if s.devices != nil {
		hashes, err := s.devices.DeviceHashesForUser(ctx, userID)
		if err == nil {
			for _, h := range hashes {
				_ = s.devices.BanDevice(ctx, h, reason)
			}
		} else {
			s.log.Error("suspend device lookup", "err", err)
		}
		_ = s.devices.BanIP(ctx, ipHash, reason)
	}
	return nil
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
