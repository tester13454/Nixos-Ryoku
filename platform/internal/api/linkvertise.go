package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

type linkvertiseStartRequest struct {
	PackID      string `json:"pack_id"`
	AnubisToken string `json:"anubis_token,omitempty"`
}

type linkvertiseStartResponse struct {
	RedirectURL  string `json:"redirect_url"`
	SessionToken string `json:"session_token"`
	ExpiresAt    string `json:"expires_at"`
}

func (s *Server) handleLinkvertiseStart(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if !s.cfg.Linkvertise.Enabled {
		openAIErr(w, http.StatusNotImplemented, "linkvertise not enabled", "not_implemented")
		return
	}

	var req linkvertiseStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}

	pack := s.findLVPack(req.PackID)
	if pack == nil {
		openAIErr(w, http.StatusBadRequest, "invalid pack", "invalid_request_error")
		return
	}

	ip := peerIP(r)
	ua := r.UserAgent()

	redirectURL, sessionToken, err := s.lvAds.IssueToken(r.Context(), u.ID, req.PackID, ip, ua, req.AnubisToken)
	if err != nil {
		s.handleLVError(w, err)
		return
	}

	s.trackLVEvent(r.Context(), u.ID, "linkvertise_started", map[string]any{
		"pack": req.PackID, "ip": ip, "anubis": req.AnubisToken != "",
	})

	writeJSON(w, http.StatusOK, linkvertiseStartResponse{
		RedirectURL:  redirectURL,
		SessionToken: sessionToken,
		ExpiresAt:    time.Now().Add(s.cfg.Linkvertise.SessionTTL).Format(time.RFC3339),
	})
}

type linkvertiseVerifyRequest struct {
	SessionToken string `json:"session_token"`
}

type linkvertiseVerifyResponse struct {
	Status       string `json:"status"`
	CoinsAwarded int64  `json:"coins_awarded,omitempty"`
}

func (s *Server) handleLinkvertiseVerify(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req linkvertiseVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}

	sess, err := s.store.GetLVSession(r.Context(), req.SessionToken)
	if err != nil {
		if errors.Is(err, store.ErrLVSessionNotFound) {
			writeJSON(w, http.StatusOK, linkvertiseVerifyResponse{Status: "expired"})
			return
		}
		openAIErr(w, http.StatusInternalServerError, "session lookup failed", "server_error")
		return
	}

	if sess.UserID != u.ID {
		writeJSON(w, http.StatusOK, linkvertiseVerifyResponse{Status: "failed"})
		return
	}

	if sess.CompletedAt != nil {
		writeJSON(w, http.StatusOK, linkvertiseVerifyResponse{
			Status:       "completed",
			CoinsAwarded: sess.CoinAmount,
		})
		return
	}

	if time.Now().After(sess.ExpiresAt) {
		writeJSON(w, http.StatusOK, linkvertiseVerifyResponse{Status: "expired"})
		return
	}

	writeJSON(w, http.StatusOK, linkvertiseVerifyResponse{Status: "pending"})
}

func (s *Server) handleLinkvertiseCallback(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Linkvertise.Enabled {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	sessionToken := r.URL.Query().Get("session")
	userID := r.URL.Query().Get("user_id")
	status := r.URL.Query().Get("status")
	dwellSecsStr := r.URL.Query().Get("dwell_secs")
	hmacSig := r.URL.Query().Get("hmac")

	if sessionToken == "" || userID == "" {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": "missing_params"})
		http.Redirect(w, r, "/?error=invalid_callback", http.StatusFound)
		return
	}

	if status != "completed" {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": "status_" + status})
		http.Redirect(w, r, "/?error=incomplete", http.StatusFound)
		return
	}

	dwellSecs, _ := strconv.Atoi(dwellSecsStr)
	if dwellSecs == 0 {
		dwellSecs = s.cfg.Linkvertise.MinDwellSecs
	}

	ver, coins, err := s.lvAds.Verify(r.Context(), userID, sessionToken, hmacSig, dwellSecs)
	if err != nil || !ver.Valid {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": ver.Reason, "err": err})
		http.Redirect(w, r, "/?error=verification_failed", http.StatusFound)
		return
	}

	// Credit coins
	gt := s.gate.GeoTier(r.Context(), &domain.User{ID: userID}, "")
	payout := int64(float64(coins) * gt.Multiplier)
	if payout < 1 {
		payout = 1
	}

	refID := sessionToken
	bal, err := s.store.CreditCoins(r.Context(), userID, payout,
		domain.LedgerAdReward, "linkvertise", gt.Tier, gt.Multiplier, &refID)
	if err != nil {
		s.log.Error("lv credit coins", "err", err)
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": "credit_failed"})
		http.Redirect(w, r, "/?error=credit_failed", http.StatusFound)
		return
	}

	s.trackLVEvent(r.Context(), userID, "linkvertise_completed", map[string]any{
		"coins": payout, "pack": "unknown", "dwell_secs": dwellSecs, "balance": bal,
	})

	http.Redirect(w, r, "/?lv_success=1&coins="+strconv.FormatInt(payout, 10), http.StatusFound)
}

func (s *Server) findLVPack(packID string) *config.LinkvertiseCoinPack {
	for _, p := range s.cfg.Linkvertise.CoinPacks {
		if p.ID == packID {
			return &p
		}
	}
	return nil
}

func (s *Server) handleLVError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrLVRateLimited):
		openAIErr(w, http.StatusTooManyRequests, "rate limit exceeded", "rate_limit")
	case errors.Is(err, store.ErrLVGeoBlocked):
		openAIErr(w, http.StatusForbidden, "not available in your region", "geo_blocked")
	case errors.Is(err, store.ErrLVAnubisRequired):
		openAIErr(w, http.StatusForbidden, "anubis verification required", "anubis_required")
	default:
		s.log.Error("linkvertise start", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not start linkvertise session", "server_error")
	}
}

func (s *Server) trackLVEvent(ctx context.Context, userID, event string, props map[string]any) {
	s.log.Info("linkvertise_event", "user", userID, "event", event, "props", props)
}


