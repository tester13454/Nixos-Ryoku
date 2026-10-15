package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/enforcement"
	"github.com/mst/charplatform/internal/store"
)

// Reviewer ops console: quarantine overrides, wave monitor, runtime
// kill-switches, mail outbox. Reads are reviewer-visible; every
// mutation is admin-only, reason-required, throttled, and audited.
// The worker stays the normal path — human override exists for stuck
// or disputed rows, not as the primary driver.

// handleListQuarantine returns device rows awaiting a verdict.
func (s *Server) handleListQuarantine(w http.ResponseWriter, r *http.Request, _ *domain.User) {
	rows, err := s.store.PendingQuarantines(r.Context(), 50)
	if err != nil {
		s.log.Error("portal quarantine list", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load quarantine", "server_error")
		return
	}
	if rows == nil {
		rows = []store.PendingQuarantine{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pending": rows})
}

type quarantineResolveRequest struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// handleResolveQuarantine applies a human verdict to a pending device
// row: "released" registers the device, "held" flags the account into
// the wave pipeline — the same two outcomes the worker produces, with
// the operator recorded as inspector. Admin-only.
func (s *Server) handleResolveQuarantine(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req quarantineResolveRequest
	reason, ok := opReason(w, r, &req, func(q *quarantineResolveRequest) string { return q.Reason })
	if !ok {
		return
	}
	if req.Decision != store.QuarantineReleased && req.Decision != store.QuarantineHeld {
		openAIErr(w, http.StatusBadRequest, "decision must be released or held", "invalid_request_error")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid quarantine id", "invalid_request_error")
		return
	}
	if err := s.store.ResolveQuarantine(r.Context(), id, req.Decision,
		map[string]any{"operator": u.ID, "reason": reason}); err != nil {
		s.log.Error("portal quarantine resolve", "err", err)
		openAIErr(w, http.StatusConflict, "could not resolve quarantine", "server_error")
		return
	}
	s.auditOp(r.Context(), "op_quarantine", nil, u.ID, reason, map[string]any{
		"quarantine": id, "decision": req.Decision,
	})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "decision": req.Decision})
}

// handleListWaves returns unexecuted waves with scheduled-case counts.
func (s *Server) handleListWaves(w http.ResponseWriter, r *http.Request, _ *domain.User) {
	waves, err := s.store.OpenWaves(r.Context())
	if err != nil {
		s.log.Error("portal wave list", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load waves", "server_error")
		return
	}
	if waves == nil {
		waves = []store.OpenWaveInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"waves": waves})
}

type waveCancelRequest struct {
	Reason string `json:"reason"`
}

// handleCancelWave stops an open wave before it executes. Executed
// waves are history (409) — reversals go per-account through
// appeals. Admin-only.
func (s *Server) handleCancelWave(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req waveCancelRequest
	reason, ok := opReason(w, r, &req, func(q *waveCancelRequest) string { return q.Reason })
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := s.store.CancelWave(r.Context(), id); err != nil {
		openAIErr(w, http.StatusConflict, "wave is not open", "invalid_request_error")
		return
	}
	s.auditOp(r.Context(), "op_wave_cancel", nil, u.ID, reason, map[string]any{"wave": id})
	writeJSON(w, http.StatusOK, map[string]any{"wave": id, "status": "cancelled"})
}

// handleGetSwitches reports effective enforcement posture: the config
// base, any live portal override, and the read-only cadence values.
func (s *Server) handleGetSwitches(w http.ResponseWriter, r *http.Request, _ *domain.User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"enforcement_mode":       string(s.switches.Mode(modeOrDefault(s.cfg.EnforcementMode))),
		"enforcement_overridden": s.switches.ModeSet(),
		"suspend_dry_run":        s.switches.DryRun(s.cfg.SuspendDryRun),
		"dry_run_overridden":     s.switches.DryRunSet(),
		"wave_delay_hours":       s.cfg.WaveDelayHours,
		"age_hold_sla_hours":     s.cfg.AgeHoldSLAHours,
	})
}

func modeOrDefault(raw string) enforcement.Mode {
	if raw == "enforce" {
		return enforcement.ModeEnforce
	}
	return enforcement.ModeObserve
}

type switchSetRequest struct {
	// EnforcementMode: "observe", "enforce", or "config" (clear override).
	EnforcementMode *string `json:"enforcement_mode"`
	// SuspendDryRunRaw keeps three states apart: absent (no change),
	// true/false (set), and null (clear back to config). A plain *bool
	// collapses absent and null, which would make a kill-switch
	// override impossible to clear from the portal.
	SuspendDryRunRaw json.RawMessage `json:"suspend_dry_run"`
	Reason           string          `json:"reason"`
}

// handleSetSwitches flips enforcement posture at runtime. Partial
// updates allowed; "config"/null clears back to config. A flip takes
// effect on the next scheduled pass without a restart. Admin-only,
// and every flip is audited — a silent posture change must be
// impossible.
func (s *Server) handleSetSwitches(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req switchSetRequest
	reason, ok := opReason(w, r, &req, func(q *switchSetRequest) string { return q.Reason })
	if !ok {
		return
	}
	detail := map[string]any{}
	if req.EnforcementMode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.EnforcementMode)) {
		case "observe":
			m := enforcement.ModeObserve
			s.switches.SetMode(&m)
			detail["enforcement_mode"] = "observe"
		case "enforce":
			m := enforcement.ModeEnforce
			s.switches.SetMode(&m)
			detail["enforcement_mode"] = "enforce"
		case "config", "":
			s.switches.SetMode(nil)
			detail["enforcement_mode"] = "config"
		default:
			openAIErr(w, http.StatusBadRequest, "enforcement_mode must be observe, enforce, or config", "invalid_request_error")
			return
		}
	}
	if len(req.SuspendDryRunRaw) > 0 {
		if string(req.SuspendDryRunRaw) == "null" {
			s.switches.SetDryRun(nil)
			detail["suspend_dry_run"] = "config"
		} else {
			var d bool
			if err := json.Unmarshal(req.SuspendDryRunRaw, &d); err != nil {
				openAIErr(w, http.StatusBadRequest, "suspend_dry_run must be true, false, or null", "invalid_request_error")
				return
			}
			s.switches.SetDryRun(&d)
			detail["suspend_dry_run"] = d
		}
	}
	if len(detail) == 0 {
		openAIErr(w, http.StatusBadRequest, "nothing to change", "invalid_request_error")
		return
	}
	s.log.Warn("portal kill-switch flip", "operator", u.ID, "detail", detail)
	s.auditOp(r.Context(), "op_switch", nil, u.ID, reason, detail)
	writeJSON(w, http.StatusOK, map[string]any{"switches": detail})
}

// handleListMail returns failed/queued mail for the ops monitor.
func (s *Server) handleListMail(w http.ResponseWriter, r *http.Request, _ *domain.User) {
	rows, err := s.store.DeadLetters(r.Context(), 50)
	if err != nil {
		s.log.Error("portal mail list", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load mail", "server_error")
		return
	}
	if rows == nil {
		rows = []store.DeadLetter{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"mail": rows})
}

type mailRequeueRequest struct {
	Reason string `json:"reason"`
}

// handleRequeueMail resets a parked row for redelivery. Admin-only.
func (s *Server) handleRequeueMail(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req mailRequeueRequest
	reason, ok := opReason(w, r, &req, func(q *mailRequeueRequest) string { return q.Reason })
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := s.store.RequeueMail(r.Context(), id); err != nil {
		openAIErr(w, http.StatusNotFound, "mail row not found or already sent", "invalid_request_error")
		return
	}
	s.auditOp(r.Context(), "op_mail_requeue", nil, u.ID, reason, map[string]any{"mail": id})
	writeJSON(w, http.StatusOK, map[string]any{"mail": id, "status": "queued"})
}
