package linkvertise

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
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

	// Geo check: compare user's IP-derived country against AllowedCountries if configured
	if len(l.cfg.AllowedCountries) > 0 {
		country := l.getCountryFromIP(ctx, ip)
		if country != "" && !contains(l.cfg.AllowedCountries, country) {
			return "", "", ErrLVGeoBlocked
		}
	}

	sess, err := l.store.CreateLVSession(ctx, userID, packID, l.getLVLinkID(packID), ip, ua, anubisToken, l.cfg)
	if err != nil {
		return "", "", err
	}

	redirectURL := fmt.Sprintf("%s/%s?session=%s&user_id=%s&hmac=%s&status=completed",
		l.cfg.BaseURL, sess.LVLinkID, url.QueryEscape(sess.SessionToken), url.QueryEscape(userID),
		url.QueryEscape(sess.HMACSignature))
	return redirectURL, sess.SessionToken, nil
}

func (l *LinkvertiseAds) Verify(ctx context.Context, userID, sessionToken, hmacSig string) (adapters.AdVerification, int64, error) {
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

	if !verifyLVToken(l.cfg.CallbackSecret, userID, sessionToken, sess.CoinAmount, hmacSig) {
		return adapters.AdVerification{Valid: false, Reason: "invalid signature"}, 0, store.ErrLVInvalidHMAC
	}

	elapsed := time.Since(sess.CreatedAt)
	if elapsed < time.Duration(l.cfg.MinDwellSecs)*time.Second {
		return adapters.AdVerification{Valid: false, Reason: fmt.Sprintf("dwell time must be at least %d seconds (elapsed %.0fs)", l.cfg.MinDwellSecs, elapsed.Seconds())}, 0, fmt.Errorf("dwell time too short")
	}

	_, err = l.store.CompleteLVSession(ctx, sessionToken)
	if err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}

	return adapters.AdVerification{Valid: true, Network: "linkvertise"}, sess.CoinAmount, nil
}

func (l *LinkvertiseAds) getLVLinkID(packID string) string {
	for _, p := range l.cfg.CoinPacks {
		if p.ID == packID {
			return p.LVLinkID
		}
	}
	return ""
}

func verifyLVToken(secret, userID, token string, coins int64, providedSig string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(userID + "|" + token + "|" + strconv.FormatInt(coins, 10)))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(providedSig))
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}

func (l *LinkvertiseAds) getCountryFromIP(ctx context.Context, ip string) string {
	// Simplified: in production, wire to an actual GeoPort (e.g. ip2location, MaxMind)
	// For now, return empty string (allow all)
	return ""
}
