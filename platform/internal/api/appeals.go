package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/review"
	"github.com/mst/charplatform/internal/store"
)

// Appeals: filing is self-service, verdicts are reviewer-only.
//
// Filing (POST /api/me/appeals) records one open row per account; the wave
// and immediate lanes auto-file on suspension, so a human suspension
// without a receipt cannot happen. Listing (GET /api/me/appeals) shows the
// owner their receipts and outcomes, never reviewer identity.
// Grant/deny (POST /api/review/appeals/{id}/grant|deny) requires the
// reviewer role and executes the full reversal (grant) or records the
// final decision (deny) with audit rows in enforcement_log.

// handleListAppeals returns the caller's own appeal receipts and outcomes.
// Reviewer identity stays server-side: the owner sees what was decided
// and when, never who decided it.
func (s *Server) handleListAppeals(w http.ResponseWriter, r *http.Request, u *domain.User) {
	appeals, err := s.store.AppealsForUser(r.Context(), u.ID, 20)
	if err != nil {
		s.log.Error("list appeals", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load appeals", "server_error")
		return
	}
	out := make([]map[string]any, 0, len(appeals))
	for _, a := range appeals {
		entry := map[string]any{
			"id": a.ID, "status": a.Status, "created_at": a.CreatedAt,
			"reason_code": a.ReasonCode, "flow": a.Flow,
		}
		if a.ReviewedAt != nil {
			entry["reviewed_at"] = *a.ReviewedAt
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"appeals": out})
}

// requireReviewer gates human-verdict routes on the operator tiers that
// may read the queue: reviewer and admin. Admin is the superset, so an
// admin must never fall below a reviewer; 'user' does. The role is
// promoted through the portal's audited promotion route, so this gate
// has no self-service path around it.
func (s *Server) requireReviewer(next authedHandler) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u *domain.User) {
		if u.Role != "reviewer" && u.Role != "admin" {
			openAIErr(w, http.StatusForbidden, "reviewer access required", "invalid_request_error")
			return
		}
		next(w, r, u)
	})
}

type appealVerdictRequest struct {
	Reason string `json:"reason"`
}

// handleGrantAppeal reverses a suspension in full: unsuspend, clear the
// earning block, unban device and network hashes, record the verdict on
// the appeal and in the enforcement log, and mark the review copies
// reversed. Sequential and best-effort across stores (the account,
// devices, and review databases share no transaction), with every step
// logged so a half-finished grant is resumable by re-issuing it.
func (s *Server) handleGrantAppeal(w http.ResponseWriter, r *http.Request, reviewer *domain.User) {
	id := r.PathValue("id")
	var req appealVerdictRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		openAIErr(w, http.StatusBadRequest, "a review reason is required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	a, err := s.store.AppealByID(ctx, id)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.Status != "open" {
		openAIErr(w, http.StatusConflict, "appeal is already decided", "invalid_request_error")
		return
	}
	if err := s.unsuspendAccount(ctx, a.UserID); err != nil {
		s.log.Error("appeal unsuspend", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not reverse suspension", "server_error")
		return
	}
	if err := s.store.UpdateAppealStatus(ctx, id, "granted", reviewer.ID, reason); err != nil {
		s.log.Error("appeal grant stamp", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record verdict", "server_error")
		return
	}
	// wave_id travels as a real FK (not only inside reasons JSON) so
	// the per-wave reversal rate is a GROUP BY, not a JSON trawl.
	_ = s.store.LogEnforcement(ctx, a.WaveID, &a.UserID, "appeal_granted", map[string]any{
		"appeal": id, "reviewer": reviewer.ID,
		"wave": derefOrEmpty(a.WaveID), "case": derefOrEmpty(a.CaseID),
	})
	// Verdict notice by verified email. Best effort after the verdict is
	// recorded: mail must never gate or roll back a human decision.
	s.queueAppealOutcomeMail(r, a.UserID, id, "granted", reason)
	s.publishEvent(ctx, bus.Event{Type: bus.EventAppealGranted, UserID: a.UserID,
		Detail: map[string]any{"appeal": id}})
	if s.review != nil {
		_ = s.review.UpdateReviewStatusByUser(ctx, a.UserID, "reversed", reviewer.ID, reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "granted"})
}

// handleDenyAppeal records the final decision. The suspension and its
// bans stand; the appeal row, the enforcement log, and the review copies
// all carry the denial so the outcome is explainable later.
func (s *Server) handleDenyAppeal(w http.ResponseWriter, r *http.Request, reviewer *domain.User) {
	id := r.PathValue("id")
	var req appealVerdictRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		openAIErr(w, http.StatusBadRequest, "a review reason is required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	a, err := s.store.AppealByID(ctx, id)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "appeal not found", "invalid_request_error")
		return
	}
	if a.Status != "open" {
		openAIErr(w, http.StatusConflict, "appeal is already decided", "invalid_request_error")
		return
	}
	if err := s.store.UpdateAppealStatus(ctx, id, "denied", reviewer.ID, reason); err != nil {
		s.log.Error("appeal deny stamp", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record verdict", "server_error")
		return
	}
	_ = s.store.LogEnforcement(ctx, a.WaveID, &a.UserID, "appeal_denied", map[string]any{
		"appeal": id, "reviewer": reviewer.ID,
		"wave": derefOrEmpty(a.WaveID), "case": derefOrEmpty(a.CaseID),
	})
	s.queueAppealOutcomeMail(r, a.UserID, id, "denied", reason)
	s.publishEvent(ctx, bus.Event{Type: bus.EventAppealDenied, UserID: a.UserID,
		Detail: map[string]any{"appeal": id}})
	if s.review != nil {
		_ = s.review.UpdateReviewStatusByUser(ctx, a.UserID, "upheld", reviewer.ID, reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "denied"})
}

// handleListReviewBans serves the reviewer queue: snapshots of automated
// bans awaiting a human verdict, newest first.
func (s *Server) handleListReviewBans(w http.ResponseWriter, r *http.Request, _ *domain.User) {
	if s.review == nil {
		openAIErr(w, http.StatusServiceUnavailable, "review store is not configured", "invalid_request_error")
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "open"
	}
	rows, err := s.review.ListReviewBans(r.Context(), status, 50)
	if err != nil {
		s.log.Error("list review bans", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load review queue", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bans": s.reviewQueueItems(r.Context(), status, rows)})
}

// reviewQueueItem is one queue entry: the review copy plus the appeal
// a verdict acts on. ReviewBan fields are already snake_cased.
type reviewQueueItem struct {
	review.ReviewBan
	AppealID     string `json:"appeal_id"`
	AppealStatus string `json:"appeal_status"`
	AppealAuto   bool   `json:"appeal_auto"`
}

// reviewQueueItems attaches the newest appeal matching the queue's own
// state (open->open, reversed->granted, upheld->denied), falling back
// to the account's newest appeal when no matching state exists.
func (s *Server) reviewQueueItems(ctx context.Context, status string, rows []review.ReviewBan) []reviewQueueItem {
	want := "open"
	switch status {
	case review.StatusReversed:
		want = "granted"
	case review.StatusUpheld:
		want = "denied"
	}
	out := make([]reviewQueueItem, 0, len(rows))
	cache := map[string][]store.Appeal{}
	for _, b := range rows {
		item := reviewQueueItem{ReviewBan: b}
		if s.store != nil {
			list, cached := cache[b.UserID]
			if !cached {
				if fetched, err := s.store.AppealsForUser(ctx, b.UserID, 20); err == nil {
					list = fetched
				}
				cache[b.UserID] = list
			}
			if len(list) > 0 {
				chosen := list[0]
				for _, a := range list {
					if a.Status == want {
						chosen = a
						break
					}
				}
				item.AppealID = chosen.ID
				item.AppealStatus = chosen.Status
				item.AppealAuto = chosen.AutoVerdict != nil
			}
		}
		out = append(out, item)
	}
	return out
}

func derefOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// handleDeviceStatus reports the caller's newest device-inspection state
// for the session it arrived on. The vocabulary is deliberately coarse:
// a held inspection keeps reading pending until the wave executes, so no
// detection cue leaks through this endpoint.
func (s *Server) handleDeviceStatus(w http.ResponseWriter, r *http.Request, u *domain.User) {
	st, err := s.store.LatestQuarantineStatus(r.Context(), u.ID)
	if err != nil {
		s.log.Error("device status", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load device status", "server_error")
		return
	}
	switch st {
	case store.QuarantinePending, store.QuarantineHeld:
		st = "pending"
	case store.QuarantineReleased, "":
		st = "clear"
	default:
		st = "pending"
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st})
}
