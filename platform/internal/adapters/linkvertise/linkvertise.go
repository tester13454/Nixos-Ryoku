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
	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/flags"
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

// lvEarlyGrace absorbs clock skew between the challenge page's wait and the
// server's landed_at clock. A POST earlier than this is not skew, it is a
// script skipping the page — and it burns the session like any bad proof.
const lvEarlyGrace = 5 * time.Second

// burnSession consumes a session without credit after a definitive
// verification failure: forged hash, bad proof, premature submit. The user
// must start over (new session, new clocks, new work). Already-dead
// sessions stay dead; there is nothing to double-burn.
//
// The burn is recorded in claim telemetry with a machine reason code, so
// burn-heavy scripts are visible to the macro scorer. The code stays
// server-side: callers surface only a generic failure.
func (l *LinkvertiseAds) burnSession(ctx context.Context, userID, sessionToken, reason string) {
	_ = l.store.RecordClaimEvent(ctx, userID, store.ClaimFlowLinkvertise, store.ClaimBurned, reason, "", sessionToken)
	// Layer 1 flag: every burn is scoring input. The wave scorer, not
	// this line, decides what a burn means -- one burn is a user error,
	// a run of them is a script.
	kind, weight := "pow_session_burned", 8
	switch reason {
	case "burn:forged_hash":
		kind, weight = "dwell_exploit", 10
	case "burn:premature", "burn:no_landing":
		kind, weight = "premature_submit", 6
	}
	_ = l.store.RecordFlag(ctx, flags.Flag{
		UserID: userID, Family: flags.FamilyEconomic, Kind: kind, Weight: weight,
		Evidence: map[string]any{"reason": reason, "session_ref": sessionToken},
	})
	_, _ = l.store.CompleteLVSession(ctx, sessionToken)
}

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
		ok, verr := l.verifyAntiBypass(ctx, lvHash)
		if ok {
			// Only a verified strict hash unblocks earning.
			_ = l.store.SetEarningBlocked(ctx, userID, false)
			return l.complete(ctx, userID, sessionToken, sess.CoinAmount)
		}
		if verr == nil {
			// Definitive FALSE: Linkvertise disowned this hash (forgery
			// or stale replay). Burn the session so it cannot be
			// retried into the fallback path below.
			l.burnSession(ctx, userID, sessionToken, "burn:forged_hash")
			return adapters.AdVerification{Valid: false, Reason: "linkvertise verification rejected"}, 0, ErrLVAttestFailed
		}
		// Transport/config errors are NOT definitive (could be our side
		// or theirs): fall through to the PoW path, unless strict mode
		// is on, in which case only LV attestation credits.
		if l.cfg.RequireHash && strings.TrimSpace(l.cfg.APIKey) != "" {
			return adapters.AdVerification{Valid: false, Reason: "linkvertise verification required"}, 0, ErrLVAttestFailed
		}
	}
	if l.cfg.RequireHash && strings.TrimSpace(l.cfg.APIKey) != "" {
		return adapters.AdVerification{Valid: false, Reason: "linkvertise verification required"}, 0, ErrLVNoAttest
	}
	return adapters.AdVerification{Valid: false, Reason: "proof of work required"}, 0, ErrLVNoAttest
}

// Challenge issues (or re-returns) the proof-of-work nonce for a live
// session. Difficulty is adaptive: a callback landing seconds after start
// is the adblock instant-pass signature (a real Linkvertise funnel takes
// far longer), so it earns the expensive challenge; normal landings keep
// base cost. The bits are stored on the session at issuance, so reloading
// cannot downgrade them.
func (l *LinkvertiseAds) Challenge(ctx context.Context, userID, sessionToken string) (nonce string, bits int, err error) {
	if !l.cfg.Enabled {
		return "", 0, ErrLVNotEnabled
	}
	sess, err := l.loadLiveSession(ctx, userID, sessionToken)
	if err != nil {
		return "", 0, err
	}
	bits = powBitsForLanding(l.cfg, sess.CreatedAt, sess.LandedAt)
	// Monitored tier (attestation risk 35-59): always the expensive
	// proof, regardless of landing speed. Watchlisted accounts do the
	// same work as instant-pass attackers.
	if u, uerr := l.store.UserByID(ctx, userID); uerr == nil && u != nil {
		if u.RiskScore >= attest.RiskMonitored && u.RiskScore < attest.RiskBlockCoins && l.cfg.PowBitsFast > bits {
			bits = l.cfg.PowBitsFast
			if bits > 26 {
				bits = 26
			}
		}
	}
	nonce, _, keptBits, err := l.store.SetLVPowChallenge(ctx, sessionToken, bits)
	if err != nil {
		return "", 0, err
	}
	return nonce, keptBits, nil
}

// powBitsForLanding picks the challenge difficulty. No landing timestamp
// yet (shouldn't happen on the challenge path, which stamps first) falls
// back to base cost. Bounds keep a misconfigured deploy from minting an
// impossible (or trivial) challenge.
func powBitsForLanding(cfg *config.LinkvertiseConfig, created time.Time, landed *time.Time) int {
	base := cfg.PowBits
	if base < 1 {
		base = 1
	}
	if landed == nil {
		return base
	}
	fast := cfg.PowBitsFast
	if fast < base {
		fast = base
	}
	if fast > 26 {
		fast = 26
	}
	if landed.Sub(created) < time.Duration(cfg.FastLandingSecs)*time.Second {
		return fast
	}
	return base
}

// VerifyProof validates a solved proof-of-work and, only then, atomically
// completes the session. The PoW binds CPU time on the landing page to this
// exact session: a script that skips the browser must still burn the work,
// one live session at a time, inside the rate limits.
//
// Single-strike rule: a definitive failure (premature submit beyond clock
// skew, wrong counter) burns the session immediately. There is no retrying
// a dead session — reopening the link shows "no longer live" and the user
// must start over with fresh clocks and fresh work. Transport and config
// errors never burn: those are our fault, not the user's.
func (l *LinkvertiseAds) VerifyProof(ctx context.Context, userID, sessionToken string, counter uint64) (adapters.AdVerification, int64, error) {
	if !l.cfg.Enabled {
		return adapters.AdVerification{Valid: false, Reason: ErrLVNotEnabled.Error()}, 0, ErrLVNotEnabled
	}
	// Strict mode: the PoW path does not exist. Only a verified
	// Linkvertise hash (handled in Verify) can credit.
	if l.cfg.RequireHash && strings.TrimSpace(l.cfg.APIKey) != "" {
		return adapters.AdVerification{Valid: false, Reason: "linkvertise verification required"}, 0, ErrLVAttestFailed
	}
	sess, err := l.loadLiveSession(ctx, userID, sessionToken)
	if err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}
	if strings.TrimSpace(sess.PowNonce) == "" {
		// No challenge was ever issued: this POST did not come from the
		// challenge page at all. Burn it like any other bad proof.
		l.burnSession(ctx, userID, sessionToken, "burn:no_challenge")
		return adapters.AdVerification{Valid: false, Reason: "no challenge issued"}, 0, ErrLVBadProof
	}
	if sess.LandedAt == nil {
		l.burnSession(ctx, userID, sessionToken, "burn:no_landing")
		return adapters.AdVerification{Valid: false, Reason: "no landing recorded"}, 0, ErrLVDwellEarly
	}
	if elapsed := time.Since(*sess.LandedAt); elapsed < time.Duration(l.cfg.LandDwellSecs)*time.Second-lvEarlyGrace {
		l.burnSession(ctx, userID, sessionToken, "burn:premature")
		return adapters.AdVerification{Valid: false, Reason: fmt.Sprintf("submitted too early (%.0fs)", elapsed.Seconds())}, 0, ErrLVDwellEarly
	}
	if sess.PowAttempts >= l.cfg.PowAttemptsMax {
		return adapters.AdVerification{Valid: false, Reason: "proof attempts exhausted"}, 0, store.ErrLVAttemptsSpent
	}
	// The difficulty is the one stored at challenge issuance, never the
	// current config: rotating knobs must not retro-fix or retro-break a
	// live challenge, and the stored value is what the page was told.
	bits := sess.PowBits
	if bits <= 0 {
		bits = l.cfg.PowBits
	}
	if !CheckProof(sess.PowNonce, counter, bits) {
		if _, berr := l.store.BumpLVPowAttempts(ctx, sessionToken); berr != nil {
			return adapters.AdVerification{Valid: false, Reason: berr.Error()}, 0, berr
		}
		l.burnSession(ctx, userID, sessionToken, "burn:bad_proof")
		return adapters.AdVerification{Valid: false, Reason: "invalid proof of work"}, 0, ErrLVBadProof
	}
	return l.complete(ctx, userID, sessionToken, sess.CoinAmount)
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
// check above. The win is recorded in claim telemetry so successes and
// burns are distinguishable in SQL (both set completed_at).
func (l *LinkvertiseAds) complete(ctx context.Context, userID, sessionToken string, coins int64) (adapters.AdVerification, int64, error) {
	if _, err := l.store.CompleteLVSession(ctx, sessionToken); err != nil {
		return adapters.AdVerification{Valid: false, Reason: err.Error()}, 0, err
	}
	// A verified Linkvertise completion is the real anti-farm gate:
	// unblock earning for accounts that passed the strict hash check.
	_ = l.store.RecordClaimEvent(ctx, userID, store.ClaimFlowLinkvertise, store.ClaimCompleted, "", "", sessionToken)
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
	switch strings.TrimSpace(string(body)) {
	case "TRUE":
		return true, nil
	case "FALSE":
		return false, nil
	default:
		return false, fmt.Errorf("anti-bypass unexpected response: %q", strings.TrimSpace(string(body)))
	}
}

func (l *LinkvertiseAds) getLVLinkID(packID string) string {
	for _, p := range l.cfg.CoinPacks {
		if p.ID == packID {
			return p.LVLinkID
		}
	}
	return ""
}
