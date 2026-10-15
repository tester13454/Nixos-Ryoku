package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Express appeals: automated ("faster") lanes routed by ban_reason_code.
//
// A suspension's appeal is filed express only when ClassifySuspension
// says so (minor, or first-offense spam/automation). Express endpoints
// live under /api/me/appeals/ so suspended sessions can reach them;
// every handler re-checks owner-only access. Automation is deliberately
// narrow: unknown codes, repeat offenders, and fraud/evasion/harassment
// stay human, and a rate tripwire freezes all auto-grants on spikes.

// ExpressSpamCooldownHours is the sit-out cost of a spam express
// release. The receipt is filed at suspend time, so its age is the
// ban's age; no separate clock table to drift.
const ExpressSpamCooldownHours = 24

// ExpressAutoGrantTripwire freezes automated releases when more than
// this many auto-grants land in a trailing hour. A spike means the
// automation is being farmed or misfiring; humans take over until an
// operator looks. See AutoGrantedSince.
const ExpressAutoGrantTripwire = 20

// unsuspendAccount reverses the mechanical half of a suspension:
// account flag, earning block, device and network unbans, ban tag.
// Shared by human grants and express auto-releases so the two paths
// can never diverge on what "released" means. Verdict stamping stays
// with the caller (human reviewer id vs empty auto id).
func (s *Server) unsuspendAccount(ctx context.Context, userID string) error {
	if err := s.store.SetSuspended(ctx, userID, false); err != nil {
		return err
	}
	if err := s.store.SetAttestation(ctx, userID, 0, false, `{}`); err != nil {
		s.log.Error("appeal unblock earning", "err", err)
	}
	if s.devices != nil {
		if hashes, herr := s.devices.DeviceHashesForUser(ctx, userID); herr == nil {
			for _, h := range hashes {
				_ = s.devices.UnbanDevice(ctx, h)
			}
		} else {
			s.log.Error("appeal device lookup", "err", herr)
		}
		if u, uerr := s.store.UserByID(ctx, userID); uerr == nil {
			_ = s.devices.UnbanIP(ctx, u.RegistrationIPHash)
			if ips, ierr := s.store.AttestationIPHashes(ctx, userID); ierr == nil {
				for _, h := range ips {
					_ = s.devices.UnbanIP(ctx, h)
				}
			}
			// Plus the exact suspend-time peer IP (recorded at ban
			// time; a differing peer IP otherwise lingers banned).
			if sip, serr := s.store.SuspendedIP(ctx, userID); serr == nil && sip != "" {
				_ = s.devices.UnbanIP(ctx, sip)
				_ = s.store.SetSuspendedIP(ctx, userID, "")
			}
		}
	}
	_ = s.store.ClearBanReason(ctx, userID)
	return nil
}

// handleAppealFlow returns one appeal's routing state for its owner:
// which lane it is in and where an express flow stands. Reviewer
// identity and auto-verdict internals stay server-side.
func (s *Server) handleAppealFlow(w http.ResponseWriter, r *http.Request, u *domain.User) {
	a, err := s.store.AppealByID(r.Context(), r.PathValue("id"))
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.UserID != u.ID {
		openAIErr(w, http.StatusForbidden, "not your appeal", "invalid_request_error")
		return
	}
	var state any = map[string]any{}
	if a.FlowState != "" {
		_ = json.Unmarshal([]byte(a.FlowState), &state)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": a.ID, "status": a.Status, "created_at": a.CreatedAt,
		"reason_code": a.ReasonCode, "flow": a.Flow, "flow_state": state,
	})
}

type expressAttestRequest struct {
	// Confirm is the explicit ritual: the caller asserts the spam
	// stoppage and accepts that a repeat ban loses express forever.
	Confirm bool `json:"confirm"`
}

// handleExpressAttest releases a first-offense spam/automation ban
// after the cooldown is served. Preconditions are re-checked at call
// time (lane, code, cooldown, tripwire) so a row edited by hand buys
// nothing.
func (s *Server) handleExpressAttest(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req expressAttestRequest
	if err := decodeJSON(r, &req); err != nil || !req.Confirm {
		openAIErr(w, http.StatusBadRequest, "explicit confirmation is required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	a, err := s.store.AppealByID(ctx, r.PathValue("id"))
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.UserID != u.ID {
		openAIErr(w, http.StatusForbidden, "not your appeal", "invalid_request_error")
		return
	}
	if a.Status != "open" {
		openAIErr(w, http.StatusConflict, "appeal is already decided", "invalid_request_error")
		return
	}
	if a.Flow != "express" || (a.ReasonCode != store.BanSpam && a.ReasonCode != store.BanAutomation) {
		openAIErr(w, http.StatusForbidden, "this appeal is not express-eligible", "invalid_request_error")
		return
	}
	done, err := s.store.AppealCooldownDone(ctx, a.ID, ExpressSpamCooldownHours)
	if err != nil || !done {
		openAIErr(w, http.StatusConflict, "the cooldown period is not complete yet", "invalid_request_error")
		return
	}
	if n, err := s.store.AutoGrantedSince(ctx, 1); err == nil && n > ExpressAutoGrantTripwire {
		s.log.Error("express tripwire: auto-grant rate spike", "granted_last_hour", n)
		openAIErr(w, http.StatusTooManyRequests, "automated releases are paused; a reviewer will decide", "server_error")
		return
	}
	if err := s.unsuspendAccount(ctx, a.UserID); err != nil {
		s.log.Error("express unsuspend", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not release suspension", "server_error")
		return
	}
	verdict := map[string]any{
		"flow": "spam_attest", "code": a.ReasonCode,
		"cooldown_hours": ExpressSpamCooldownHours, "auto": true,
	}
	if err := s.store.SetAppealVerdict(ctx, a.ID, verdict); err != nil {
		s.log.Error("express verdict stamp", "err", err)
	}
	if err := s.store.UpdateAppealStatus(ctx, a.ID, "granted", "", "express: cooldown served, spam stoppage attested"); err != nil {
		s.log.Error("express grant stamp", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record verdict", "server_error")
		return
	}
	_ = s.store.LogEnforcement(ctx, a.WaveID, &a.UserID, "appeal_granted", map[string]any{
		"appeal": a.ID, "auto": true, "flow": "spam_attest",
		"wave": derefOrEmpty(a.WaveID), "case": derefOrEmpty(a.CaseID),
	})
	s.queueAppealOutcomeMail(r, a.UserID, a.ID, "granted", "automatic express release")
	s.publishEvent(ctx, bus.Event{Type: bus.EventAppealGranted, UserID: a.UserID,
		Detail: map[string]any{"appeal": a.ID, "auto": true}})
	if s.review != nil {
		_ = s.review.UpdateReviewStatusByUser(ctx, a.UserID, "reversed", "", "express auto-release")
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "status": "granted", "flow": "express"})
}

// handleOverturnAppeal lets a reviewer undo an automated grant.
// Terminal appeal rows are never rewritten (the CAS invariant holds):
// instead the account is re-suspended under a new human-lane appeal,
// so the full audit trail survives. Overturn re-bans account +
// devices only — no new IP ban, since the post-grant peer IP is the
// user's live address, not ban evidence.
func (s *Server) handleOverturnAppeal(w http.ResponseWriter, r *http.Request, reviewer *domain.User) {
	id := r.PathValue("id")
	var req appealVerdictRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if req.Reason == "" {
		openAIErr(w, http.StatusBadRequest, "a review reason is required", "invalid_request_error")
		return
	}
	reason := "overturn: " + req.Reason
	ctx := r.Context()
	a, err := s.store.AppealByID(ctx, id)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.Status != "granted" || a.AutoVerdict == nil {
		openAIErr(w, http.StatusConflict, "only automated grants can be overturned", "invalid_request_error")
		return
	}
	if err := s.store.SetSuspended(ctx, a.UserID, true); err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not re-suspend", "server_error")
		return
	}
	if err := s.store.SetAttestation(ctx, a.UserID, 100, true, `{"overturn":true}`); err != nil {
		s.log.Error("overturn attestation", "err", err)
	}
	if _, err := s.store.DeleteSessionsForUser(ctx, a.UserID); err != nil {
		s.log.Error("overturn revoke sessions", "err", err)
	}
	if s.devices != nil {
		if hashes, herr := s.devices.DeviceHashesForUser(ctx, a.UserID); herr == nil {
			for _, h := range hashes {
				_ = s.devices.BanDevice(ctx, h, "overturn_of:"+id)
			}
		}
	}
	_ = s.store.SetBanReason(ctx, a.UserID, store.BanOther, map[string]any{"overturn_of": id})
	newID, err := s.store.RecordAppealWithRef(ctx, a.UserID, nil, nil, store.BanOther, "human")
	if err != nil {
		s.log.Error("overturn appeal receipt", "err", err)
	}
	_ = s.store.LogEnforcement(ctx, nil, &a.UserID, "appeal_overturned", map[string]any{
		"appeal": id, "new_appeal": newID, "reviewer": reviewer.ID,
	})
	s.queueAppealOutcomeMail(r, a.UserID, id, "denied", reason)
	if s.review != nil {
		_ = s.review.UpdateReviewStatusByUser(ctx, a.UserID, "upheld", reviewer.ID, reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"overturned": id, "new_appeal": newID})
}


type expressVerifyRequest struct {
	// FramesB64 are 3-6 JPEG frames (base64) captured live in the
	// browser: face centered, then moving closer, then back. They are
	// forwarded to the sidecar and never stored anywhere.
	FramesB64 []string `json:"frames_b64"`
}

// handleExpressVerify runs the minor age-assurance flow: liveness +
// age estimation via the sidecar, then releases, denies, or routes
// human by the safety margins. Sidecar errors route human — an
// unreachable model must never decide an appeal.
func (s *Server) handleExpressVerify(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req expressVerifyRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if len(req.FramesB64) < 3 || len(req.FramesB64) > 6 {
		openAIErr(w, http.StatusBadRequest, "send 3 to 6 frames", "invalid_request_error")
		return
	}
	for _, f := range req.FramesB64 {
		if len(f) > 5_000_000 {
			openAIErr(w, http.StatusBadRequest, "a frame is too large", "invalid_request_error")
			return
		}
	}
	ctx := r.Context()
	a, err := s.store.AppealByID(ctx, r.PathValue("id"))
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.UserID != u.ID {
		openAIErr(w, http.StatusForbidden, "not your appeal", "invalid_request_error")
		return
	}
	if a.Status != "open" {
		openAIErr(w, http.StatusConflict, "appeal is already decided", "invalid_request_error")
		return
	}
	if a.Flow != "express" || a.ReasonCode != store.BanMinor {
		openAIErr(w, http.StatusForbidden, "this appeal is not express-eligible", "invalid_request_error")
		return
	}
	if n, err := s.store.AutoGrantedSince(ctx, 1); err == nil && n > ExpressAutoGrantTripwire {
		s.log.Error("express tripwire: auto-grant rate spike", "granted_last_hour", n)
		openAIErr(w, http.StatusTooManyRequests, "automated releases are paused; a reviewer will decide", "server_error")
		return
	}
	verdict, err := s.ageVision.Verify(ctx, req.FramesB64)
	if err != nil {
		// Fail to human, never to deny: infra trouble is not evidence.
		s.log.Error("age vision unavailable, routing human", "appeal", a.ID, "err", err)
		_ = s.store.SetAppealFlow(ctx, a.ID, "human", map[string]any{
			"routed": "human", "reason": "sidecar_unavailable",
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"id": a.ID, "status": "open", "flow": "human",
			"note": "automatic check is down; a reviewer will decide",
		})
		return
	}
	_ = s.store.SetAppealVerdict(ctx, a.ID, map[string]any{
		"flow": "minor_assurance", "decision": verdict.Decision,
		"age": verdict.Age, "live_prob": verdict.LiveProb,
		"reasons": verdict.Reasons, "auto": true,
	})
	switch verdict.Decision {
	case "adult":
		if err := s.unsuspendAccount(ctx, a.UserID); err != nil {
			s.log.Error("express unsuspend", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not release suspension", "server_error")
			return
		}
		if err := s.store.UpdateAppealStatus(ctx, a.ID, "granted", "", "express: age assurance passed"); err != nil {
			s.log.Error("express grant stamp", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not record verdict", "server_error")
			return
		}
		_ = s.store.LogEnforcement(ctx, a.WaveID, &a.UserID, "appeal_granted", map[string]any{
			"appeal": a.ID, "auto": true, "flow": "minor_assurance",
			"wave": derefOrEmpty(a.WaveID), "case": derefOrEmpty(a.CaseID),
		})
		s.queueAppealOutcomeMail(r, a.UserID, a.ID, "granted", "automatic express release")
		s.publishEvent(ctx, bus.Event{Type: bus.EventAppealGranted, UserID: a.UserID,
			Detail: map[string]any{"appeal": a.ID, "auto": true}})
		if s.review != nil {
			_ = s.review.UpdateReviewStatusByUser(ctx, a.UserID, "reversed", "", "express auto-release")
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "status": "granted", "flow": "express"})
	case "minor", "spoof":
		// Terminal denial, but the account may immediately file a
		// fresh appeal: with a prior under this code it routes human,
		// so the machine never has the last word alone.
		why := "express: age assurance indicates a minor"
		if verdict.Decision == "spoof" {
			why = "express: presentation attack detected"
		}
		if err := s.store.UpdateAppealStatus(ctx, a.ID, "denied", "", why); err != nil {
			s.log.Error("express deny stamp", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not record verdict", "server_error")
			return
		}
		_ = s.store.LogEnforcement(ctx, a.WaveID, &a.UserID, "appeal_denied", map[string]any{
			"appeal": a.ID, "auto": true, "flow": "minor_assurance",
		})
		s.queueAppealOutcomeMail(r, a.UserID, a.ID, "denied", why)
		s.publishEvent(ctx, bus.Event{Type: bus.EventAppealDenied, UserID: a.UserID,
			Detail: map[string]any{"appeal": a.ID, "auto": true}})
		if s.review != nil {
			_ = s.review.UpdateReviewStatusByUser(ctx, a.UserID, "upheld", "", why)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": a.ID, "status": "denied", "flow": "express",
			"reasons": verdict.Reasons,
			"note": "you can file a new appeal for human review",
		})
	default: // "review" and anything unrecognized: a human decides
		_ = s.store.SetAppealFlow(ctx, a.ID, "human", map[string]any{
			"routed": "human", "reason": "assurance gray zone",
			"age": verdict.Age, "live_prob": verdict.LiveProb,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"id": a.ID, "status": "open", "flow": "human",
			"reasons": verdict.Reasons,
			"note": "a reviewer will decide",
		})
	}
}

type expressDeclineRequest struct {
	// Note records why express was declined (e.g. "no camera").
	// Shown to the reviewer with the case.
	Note string `json:"note"`
}

// handleExpressDecline moves an express appeal to the human lane at
// the owner's request (no camera, prefers a person, etc.). The note
// travels in flow_state so the reviewer sees it. Never a denial:
// declining automation must not prejudice the case.
func (s *Server) handleExpressDecline(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req expressDeclineRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	ctx := r.Context()
	a, err := s.store.AppealByID(ctx, r.PathValue("id"))
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.UserID != u.ID {
		openAIErr(w, http.StatusForbidden, "not your appeal", "invalid_request_error")
		return
	}
	if a.Status != "open" {
		openAIErr(w, http.StatusConflict, "appeal is already decided", "invalid_request_error")
		return
	}
	if err := s.store.SetAppealFlow(ctx, a.ID, "human", map[string]any{
		"routed": "human", "reason": "owner declined express",
		"note": req.Note,
	}); err != nil {
		s.log.Error("express decline", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not update appeal", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "status": "open", "flow": "human"})
}
