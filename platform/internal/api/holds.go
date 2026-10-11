package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/review"
)

// Escalated underage holds: reviewer verdicts and the review-copy writer.
//
// A hold freezes earning and bot creation while chat stays open; the
// watchlist monitor builds the case. Reviewers see age_hold copies in
// the same queue as bans and decide release (hold cleared, monitoring
// stood down) or ban (full suspendAccount with its own appeal). The SLA
// clock in the profiler bans untouched holds when reviewers run out.

// RecordAgeHoldReview writes the age_hold review copy when a hold is
// placed: account detail, strikes, recent flags with the aggregate
// score, and device hashes -- the reviewer's day-one context. Called
// from the profiler via callback; fail-open like everything detection.
func (s *Server) RecordAgeHoldReview(ctx context.Context, userID string, score int, kinds []string) {
	if s.review == nil {
		return
	}
	var hashes []string
	if s.devices != nil {
		hashes, _ = s.devices.DeviceHashesForUser(ctx, userID)
	}
	s.writeReviewCopy(ctx, userID, review.LabelAgeHold,
		"age_hold_placed", nil, hashes)
	_ = s.store.LogEnforcement(ctx, nil, &userID, "age_hold_placed", map[string]any{
		"score": score, "kinds": kinds,
	})
}

// HoldBanFunc exposes suspension to the profiler's SLA clock. The clock
// lives in another package; the hammer stays here with everything else
// that can end an account.
func (s *Server) HoldBanFunc() func(ctx context.Context, userID, ipHash, reason, caseID string) error {
	return func(ctx context.Context, userID, ipHash, reason, caseID string) error {
		return s.suspendAccount(ctx, userID, ipHash, reason, caseID)
	}
}

// handleReleaseHold clears an escalated hold: earning restored to its
// attestation-consistent state, roster row dropped, verdict logged, and
// the hold's review copies marked reversed. Reviewer-gated like every
// other verdict.
func (s *Server) handleReleaseHold(w http.ResponseWriter, r *http.Request, reviewer *domain.User) {
	uid := strings.TrimSpace(r.PathValue("id"))
	if uid == "" {
		openAIErr(w, http.StatusBadRequest, "missing account id", "invalid_request_error")
		return
	}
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
	u, err := s.store.UserByID(ctx, uid)
	if err != nil || u == nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	if !u.AgeHold {
		openAIErr(w, http.StatusConflict, "account is not held", "invalid_request_error")
		return
	}
	if err := s.store.SetAgeHold(ctx, uid, false); err != nil {
		s.log.Error("hold release", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not release hold", "server_error")
		return
	}
	_ = s.store.WatchlistRemove(ctx, uid)
	_ = s.store.LogEnforcement(ctx, nil, &uid, "age_hold_released", map[string]any{
		"reviewer": reviewer.ID, "reason": reason,
	})
	s.publishEvent(ctx, bus.Event{Type: bus.EventAppealGranted, UserID: uid,
		Detail: map[string]any{"hold": true, "reviewer": reviewer.ID}})
	if s.review != nil {
		_ = s.review.UpdateReviewStatusByUser(ctx, uid, "reversed", reviewer.ID, reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": uid, "status": "released"})
}

// handleBanHold converts an escalated hold into a full suspension: the
// standard kill switch (sessions revoked, devices/IPs banned, appeal
// auto-filed with its own review copy), plus the hold's copies marked
// upheld. Reviewer-gated like every other verdict.
func (s *Server) handleBanHold(w http.ResponseWriter, r *http.Request, reviewer *domain.User) {
	uid := strings.TrimSpace(r.PathValue("id"))
	if uid == "" {
		openAIErr(w, http.StatusBadRequest, "missing account id", "invalid_request_error")
		return
	}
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
	u, err := s.store.UserByID(ctx, uid)
	if err != nil || u == nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	if !u.AgeHold {
		openAIErr(w, http.StatusConflict, "account is not held", "invalid_request_error")
		return
	}
	_ = s.store.WatchlistRemove(ctx, uid)
	if err := s.suspendAccount(ctx, uid, "", "age_hold_upheld:"+reviewer.ID, ""); err != nil {
		s.log.Error("hold ban", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not suspend account", "server_error")
		return
	}
	_ = s.store.LogEnforcement(ctx, nil, &uid, "age_hold_banned", map[string]any{
		"reviewer": reviewer.ID, "reason": reason,
	})
	if s.review != nil {
		_ = s.review.UpdateReviewStatusByUser(ctx, uid, "upheld", reviewer.ID, reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": uid, "status": "banned"})
}
