package linkvertise

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/store"
)

var (
	ErrLVNotEnabled   = errors.New("linkvertise not enabled")
	ErrLVInvalidPack  = errors.New("invalid coin pack")
	ErrLVCallbackFail = errors.New("callback verification failed")
	ErrLVGeoBlocked   = errors.New("linkvertise not available in your region")
	ErrLVNoAttest     = errors.New("missing linkvertise completion proof")
	ErrLVAttestFailed = errors.New("linkvertise completion proof rejected")
	ErrLVNoAPIToken   = errors.New("linkvertise API token not configured")
)

type LinkvertiseAds struct {
	cfg        *config.LinkvertiseConfig
	store      *store.Store
	httpClient *http.Client
}

func New(cfg *config.LinkvertiseConfig, st *store.Store) *LinkvertiseAds {
	return &LinkvertiseAds{
		cfg:        cfg,
		store:      st,
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}
}

func (l *LinkvertiseAds) IssueToken(ctx context.Context, userID, packID, ip, ua, anubisToken string) (string, string, error) {
	if !l.cfg.Enabled {
		return "", "", ErrLVNotEnabled
	}

	// Geo gating lives in the API handler, which owns the geo adapter.
	// This adapter only mints and verifies sessions.
	sess, err := l.store.CreateLVSession(ctx, userID, packID, l.getLVLinkID(packID), ip, ua, anubisToken, l.cfg)
	if err != nil {
		return "", "", err
	}

	// Identifiers only. No secret travels to the browser: Linkvertise
	// forwards the query string to our destination URL, and anything in it
	// is attacker-visible. Proof of ad completion comes from Linkvertise
	// itself (the ?hash it appends when anti-bypass is enabled on the
	// Target-Link), verified server-to-server in Verify.
	redirectURL := fmt.Sprintf("%s/%s?session=%s&user_id=%s",
		l.cfg.BaseURL, sess.LVLinkID, url.QueryEscape(sess.SessionToken), url.QueryEscape(userID))
	return redirectURL, sess.SessionToken, nil
}

// Verify credits nothing itself; it only establishes that the callback
// represents a real completed ad flow. Checks run cheap-first so a forged or
// premature callback is rejected without spending a Linkvertise API call:
//
//  1. session exists, belongs to userID, not expired
//  2. server-side dwell (now - created_at) meets the minimum
//  3. Linkvertise anti-bypass hash verifies against their API (fail closed)
//  4. atomic single-use completion
func (l *LinkvertiseAds) Verify(ctx context.Context, userID, sessionToken, lvHash string) (adapters.AdVerification, int64, error) {
	if !l.cfg.Enabled {
		return adapters.AdVerification{Valid: false, Reason: ErrLVNotEnabled.Error()}, 0, ErrLVNotEnabled
	}

	sess, err := l.store.GetLVSession(ctx, sessionToken)
	if err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}

	if sess.UserID != userID {
		return adapters.AdVerification{Valid: false, Reason: "session owner mismatch"}, 0, errors.New("owner mismatch")
	}

	if time.Now().After(sess.ExpiresAt) {
		return adapters.AdVerification{Valid: false, Reason: "session expired"}, 0, store.ErrLVSessionExpired
	}

	elapsed := time.Since(sess.CreatedAt)
	if elapsed < time.Duration(l.cfg.MinDwellSecs)*time.Second {
		return adapters.AdVerification{Valid: false, Reason: fmt.Sprintf("dwell time must be at least %d seconds (elapsed %.0fs)", l.cfg.MinDwellSecs, elapsed.Seconds())}, 0, fmt.Errorf("dwell time too short")
	}

	if strings.TrimSpace(lvHash) == "" {
		return adapters.AdVerification{Valid: false, Reason: "missing completion proof"}, 0, ErrLVNoAttest
	}

	if ok, verr := l.verifyAntiBypass(ctx, lvHash); verr != nil || !ok {
		reason := "completion proof rejected"
		if verr != nil {
			reason = verr.Error()
		}
		return adapters.AdVerification{Valid: false, Reason: reason}, 0, ErrLVAttestFailed
	}

	_, err = l.store.CompleteLVSession(ctx, sessionToken)
	if err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}

	return adapters.AdVerification{Valid: true, Network: "linkvertise"}, sess.CoinAmount, nil
}

// verifyAntiBypass checks the ?hash Linkvertise appended to our destination
// URL against their verification API. TRUE (consumed server-side, valid ~10s)
// is the only accept; every other outcome, including transport failure,
// rejects. Fail closed: an unverifiable proof must never mint coins.
func (l *LinkvertiseAds) verifyAntiBypass(ctx context.Context, hash string) (bool, error) {
	if strings.TrimSpace(l.cfg.APIKey) == "" {
		return false, ErrLVNoAPIToken
	}
	endpoint := strings.TrimRight(l.cfg.VerifyURL, "/")
	reqURL := endpoint + "?token=" + url.QueryEscape(l.cfg.APIKey) + "&hash=" + url.QueryEscape(hash)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, nil)
	if err != nil {
		return false, fmt.Errorf("anti-bypass request: %w", err)
	}
	resp, err := l.httpClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("anti-bypass call: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return false, fmt.Errorf("anti-bypass read: %w", err)
	}
	if strings.TrimSpace(string(body)) != "TRUE" {
		return false, nil
	}
	return true, nil
}

func (l *LinkvertiseAds) getLVLinkID(packID string) string {
	for _, p := range l.cfg.CoinPacks {
		if p.ID == packID {
			return p.LVLinkID
		}
	}
	return ""
}
