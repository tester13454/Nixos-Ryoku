package linkvertise

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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
	ErrLVNoAttest     = errors.New("missing completion proof")
	ErrLVAttestFailed = errors.New("completion proof rejected")
	ErrLVNoAPIToken   = errors.New("linkvertise API token not configured")
	ErrLVDwellEarly   = errors.New("too early: finish the link first")
	ErrLVBadProof     = errors.New("invalid proof of work")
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
//  3. completion proof: Linkvertise anti-bypass hash when one is configured,
//     otherwise the proof-of-work challenge solved on the landing page
//  4. atomic single-use completion
//
// The LV-hash path is opportunistic: it only engages when an API token is
// configured AND Linkvertise actually appended a hash. Everything else goes
// through the self-contained proof-of-work challenge, which needs no
// cooperation from Linkvertise beyond redirecting the browser back to us.
func (l *LinkvertiseAds) Verify(ctx context.Context, userID, sessionToken, lvHash string) (adapters.AdVerification, int64, error) {
	sess, err := l.loadLiveSession(ctx, userID, sessionToken)
	if err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}

	if strings.TrimSpace(l.cfg.APIKey) != "" && strings.TrimSpace(lvHash) != "" {
		if ok, _ := l.verifyAntiBypass(ctx, lvHash); ok {
			return l.complete(ctx, sessionToken, sess.CoinAmount)
		}
		// A bad or unverifiable Linkvertise hash is not terminal: the
		// session falls through to the proof-of-work challenge below,
		// which needs no cooperation from Linkvertise at all.
	}
	return adapters.AdVerification{Valid: false, Reason: "proof of work required"}, 0, ErrLVNoAttest
}

// Challenge issues (or re-returns) the proof-of-work nonce for a live
// session. The landing page embeds it and solves it in the browser.
func (l *LinkvertiseAds) Challenge(ctx context.Context, userID, sessionToken string) (nonce string, bits int, err error) {
	if !l.cfg.Enabled {
		return "", 0, ErrLVNotEnabled
	}
	if _, err := l.loadLiveSession(ctx, userID, sessionToken); err != nil {
		return "", 0, err
	}
	nonce, _, err = l.store.SetLVPowChallenge(ctx, sessionToken)
	if err != nil {
		return "", 0, err
	}
	return nonce, l.cfg.PowBits, nil
}

// VerifyProof validates a solved proof-of-work and, only then, atomically
// completes the session. The PoW binds CPU time on the landing page to this
// exact session: a script that skips the browser must still burn the work,
// one live session at a time, inside the rate limits.
func (l *LinkvertiseAds) VerifyProof(ctx context.Context, userID, sessionToken string, counter uint64) (adapters.AdVerification, int64, error) {
	if !l.cfg.Enabled {
		return adapters.AdVerification{Valid: false, Reason: ErrLVNotEnabled.Error()}, 0, ErrLVNotEnabled
	}
	sess, err := l.loadLiveSession(ctx, userID, sessionToken)
	if err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}
	if strings.TrimSpace(sess.PowNonce) == "" {
		return adapters.AdVerification{Valid: false, Reason: "no challenge issued"}, 0, ErrLVBadProof
	}
	if sess.LandedAt == nil {
		return adapters.AdVerification{Valid: false, Reason: "no landing recorded"}, 0, ErrLVDwellEarly
	}
	if elapsed := time.Since(*sess.LandedAt); elapsed < time.Duration(l.cfg.LandDwellSecs)*time.Second {
		return adapters.AdVerification{Valid: false, Reason: fmt.Sprintf("landing too recent (%.0fs)", elapsed.Seconds())}, 0, ErrLVDwellEarly
	}
	if sess.PowAttempts >= l.cfg.PowAttemptsMax {
		return adapters.AdVerification{Valid: false, Reason: "proof attempts exhausted"}, 0, store.ErrLVAttemptsSpent
	}
	if !CheckProof(sess.PowNonce, counter, l.cfg.PowBits) {
		if _, berr := l.store.BumpLVPowAttempts(ctx, sessionToken); berr != nil {
			return adapters.AdVerification{Valid: false, Reason: berr.Error()}, 0, berr
		}
		return adapters.AdVerification{Valid: false, Reason: "invalid proof of work"}, 0, ErrLVBadProof
	}
	return l.complete(ctx, sessionToken, sess.CoinAmount)
}

// loadLiveSession applies the gates that need no external proof: existence,
// ownership, expiry, and server-side dwell.
func (l *LinkvertiseAds) loadLiveSession(ctx context.Context, userID, sessionToken string) (*store.LinkvertiseSession, error) {
	if !l.cfg.Enabled {
		return nil, ErrLVNotEnabled
	}
	sess, err := l.store.GetLVSession(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	if sess.UserID != userID {
		return nil, errors.New("session owner mismatch")
	}
	if sess.CompletedAt != nil {
		return nil, store.ErrLVSessionCompleted
	}
	if time.Now().After(sess.ExpiresAt) {
		return nil, store.ErrLVSessionExpired
	}
	elapsed := time.Since(sess.CreatedAt)
	if elapsed < time.Duration(l.cfg.MinDwellSecs)*time.Second {
		return nil, fmt.Errorf("%w (elapsed %.0fs)", ErrLVDwellEarly, elapsed.Seconds())
	}
	return sess, nil
}

// complete performs the atomic single-use transition. Only one caller can
// ever win it; every concurrent replay loses here even if it passed every
// check above.
func (l *LinkvertiseAds) complete(ctx context.Context, sessionToken string, coins int64) (adapters.AdVerification, int64, error) {
	if _, err := l.store.CompleteLVSession(ctx, sessionToken); err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}
	return adapters.AdVerification{Valid: true, Network: "linkvertise"}, coins, nil
}

// CheckProof verifies a hashcash-style proof: SHA-256(nonce || counterBE)
// must carry at least `bits` leading zero bits. Verification is one hash;
// finding a solution costs ~2^bits hashes.
func CheckProof(nonceHex string, counter uint64, bits int) bool {
	nonce, err := hex.DecodeString(strings.TrimSpace(nonceHex))
	if err != nil || len(nonce) == 0 || bits <= 0 || bits > 256 {
		return false
	}
	var ctr [8]byte
	binary.BigEndian.PutUint64(ctr[:], counter)
	sum := sha256.Sum256(append(nonce, ctr[:]...))
	need := bits
	for _, b := range sum {
		for i := 7; i >= 0 && need > 0; i-- {
			if b&(1<<uint(i)) != 0 {
				return false
			}
			need--
		}
		if need <= 0 {
			return true
		}
	}
	return need <= 0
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
