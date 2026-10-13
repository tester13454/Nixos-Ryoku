package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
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
	// Farming gate: flagged accounts cannot mint sessions at all. The
	// account row is read per request by auth, so a fresh flag applies
	// without waiting for any token to expire.
	if u.CoinEarningBlocked {
		openAIErr(w, http.StatusForbidden, "Suspicious activity was found. Coins can no longer be earned on this account.", "earn_blocked")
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

	// Region gate, resolved server-side from the peer IP through the geo
	// adapter. Never from a client-supplied country: the geo stub that used
	// to live in the adapter always returned "" and made this list inert.
	if allowed := s.cfg.Linkvertise.AllowedCountries; len(allowed) > 0 {
		country := ""
		if gt, err := s.geo.Tier(r.Context(), ip); err == nil {
			country = strings.ToUpper(strings.TrimSpace(gt.Country))
		}
		if country == "" || !slices.Contains(allowed, country) {
			openAIErr(w, http.StatusForbidden, "not available in your region", "geo_blocked")
			return
		}
	}

	redirectURL, sessionToken, err := s.lvAds.IssueToken(r.Context(), u.ID, req.PackID, ip, ua, req.AnubisToken)
	if err != nil {
		s.handleLVError(w, err)
		return
	}

	// Same-site fallback identity: if Linkvertise strips query parameters
	// on the way to our destination URL, the browser still carries this
	// cookie back on the top-level return navigation.
	http.SetCookie(w, &http.Cookie{
		Name:     "lv_session",
		Value:    sessionToken,
		Path:     "/",
		MaxAge:   int(s.cfg.Linkvertise.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})

	s.recordClaim(r.Context(), u.ID, store.ClaimFlowLinkvertise, store.ClaimStarted, "", s.claimIPHash(r), sessionToken)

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
		writeLinkvertiseLanding(w, "Linkvertise rewards are not enabled on this instance.")
		return
	}

	// Session identity comes from the query string when Linkvertise
	// forwards it, and from our own cookie otherwise: the start endpoint
	// sets it, and the browser sends it back on this top-level navigation
	// even if Linkvertise strips every query parameter.
	sessionToken := r.URL.Query().Get("session")
	if sessionToken == "" {
		if c, err := r.Cookie("lv_session"); err == nil {
			sessionToken = strings.TrimSpace(c.Value)
		}
	}
	userID := r.URL.Query().Get("user_id")
	lvHash := r.URL.Query().Get("hash")

	if sessionToken == "" {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": "missing_params"})
		writeLinkvertiseLanding(w, "Linkvertise callback endpoint. Complete a valid Linkvertise flow first: this URL needs a session.")
		return
	}

	// Without a user_id in the query we resolve the owner from the
	// session itself: the token is the credential, and ownership is
	// re-checked server-side before anything moves.
	if userID == "" {
		if sess, err := s.store.GetLVSession(r.Context(), sessionToken); err == nil {
			userID = sess.UserID
		}
	}
	if userID == "" {
		writeLinkvertiseLanding(w, "Linkvertise callback endpoint. Complete a valid Linkvertise flow first: this URL needs a session.")
		return
	}

	// Farming gate on the unauthenticated path too: the session token
	// identifies the account, and a flagged account gets the same answer
	// here as at session creation.
	if blocked, _ := s.lvEarningBlocked(r.Context(), userID); blocked {
		writeLinkvertiseLanding(w, "Suspicious activity was found. Coins can no longer be earned on this account.")
		return
	}

	ver, coins, err := s.lvAds.Verify(r.Context(), userID, sessionToken, lvHash)
	if err == nil && ver.Valid {
		// Macro-pattern hold, checked before any coin moves: a rigid
		// long-horizon cadence denies this claim with a generic page
		// and queues the account for re-linking via the flag below.
		if s.claimAnomalyHold(r.Context(), userID) {
			s.recordClaim(r.Context(), userID, store.ClaimFlowLinkvertise, store.ClaimRejected, "anomaly_hold", s.claimIPHash(r), sessionToken)
			writeLinkvertiseLanding(w, "Our systems have detected anomalies with this transaction. Your reward has been placed under review.")
			return
		}
		if _, _, cerr := s.creditLVReward(r, userID, sessionToken, coins); cerr != nil {
			s.log.Error("lv credit coins", "err", cerr)
			http.Redirect(w, r, "/?error=credit_failed", http.StatusFound)
			return
		}
		// No payout in the URL: the balance is a read-only view the app
		// fetches from /api/me, not a value carried through browser
		// history and server logs.
		http.Redirect(w, r, "/?lv_success=1", http.StatusFound)
		return
	}

	// Anything that is not an immediately-creditable session falls through
	// to the proof-of-work challenge: already-completed, expired, unknown
	// and too-early sessions get an explanatory page. Order matters for
	// live sessions: referrer screen first (bypass traffic gets no timer),
	// then the landing stamp, then the challenge (which prices difficulty
	// off that stamp: instant landings earn the expensive proof).
	// In strict (require-hash) mode there is no challenge to fall through
	// to: without a verified Linkvertise hash, the answer is always no.
	if s.cfg.Linkvertise.RequireHash {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": ver.Reason})
		writeLinkvertiseLanding(w, "Linkvertise callback endpoint: verification failed. Complete the sponsor link in full to earn coins.")
		return
	}
	if !lvReferrerAllowed(r) {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": "bad_referrer"})
		s.recordClaim(r.Context(), userID, store.ClaimFlowLinkvertise, store.ClaimRejected, "reject:bad_referrer", s.claimIPHash(r), sessionToken)
		writeLinkvertiseLanding(w, "Linkvertise callback endpoint: reach this page through the sponsor link in the app. Start a new reward to try again.")
		return
	}
	landed, merr := s.store.MarkLVLanded(r.Context(), sessionToken)
	if merr != nil {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": "land_failed"})
		writeLinkvertiseLanding(w, "Linkvertise callback endpoint: session is no longer live. Start a new reward from the app to try again.")
		return
	}
	nonce, bits, cerr := s.lvAds.Challenge(r.Context(), userID, sessionToken)
	if cerr != nil {
		s.trackLVEvent(r.Context(), userID, "linkvertise_failed", map[string]any{"reason": ver.Reason})
		writeLinkvertiseLanding(w, "Linkvertise callback endpoint: verification failed. Start a new reward from the app to try again.")
		return
	}
	// Landing telemetry: the dwell clock both the challenge price and the
	// fast-landing probe read. Fast landings carry a machine reason the
	// attestation probe counts; normal ones stay unmarked.
	if sess, serr := s.store.GetLVSession(r.Context(), sessionToken); serr == nil {
		landReason := ""
		if landed.Sub(sess.CreatedAt) < time.Duration(s.cfg.Linkvertise.FastLandingSecs)*time.Second {
			landReason = "flag:fast_landing"
			s.trackLVEvent(r.Context(), userID, "linkvertise_fast_landing", map[string]any{
				"elapsed_s": landed.Sub(sess.CreatedAt).Seconds(), "bits": bits,
			})
		}
		s.recordClaim(r.Context(), userID, store.ClaimFlowLinkvertise, store.ClaimLanded, landReason, s.claimIPHash(r), sessionToken)
	}
	// The page may submit only after the landing dwell has passed; the
	// server re-checks this on POST, so waiting here is honesty, not trust.
	completeAfter := landed.Add(time.Duration(s.cfg.Linkvertise.LandDwellSecs) * time.Second).Unix()
	writeLinkvertiseChallenge(w, sessionToken, nonce, bits, completeAfter)
}

type linkvertiseCompleteRequest struct {
	SessionToken string `json:"session_token"`
	Counter      uint64 `json:"counter"`
}

// handleLinkvertiseComplete accepts a solved proof-of-work for a live
// session. Public and unauthenticated by design: the session token plus the
// burned CPU time IS the credential. Throttled like the rest of the API.
func (s *Server) handleLinkvertiseComplete(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Linkvertise.Enabled {
		openAIErr(w, http.StatusNotImplemented, "linkvertise not enabled", "not_implemented")
		return
	}
	var req linkvertiseCompleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	req.SessionToken = strings.TrimSpace(req.SessionToken)
	if req.SessionToken == "" {
		openAIErr(w, http.StatusBadRequest, "session required", "invalid_request_error")
		return
	}
	sess, err := s.store.GetLVSession(r.Context(), req.SessionToken)
	if err != nil {
		openAIErr(w, http.StatusBadRequest, "unknown session", "invalid_request_error")
		return
	}
	if blocked, _ := s.lvEarningBlocked(r.Context(), sess.UserID); blocked {
		openAIErr(w, http.StatusForbidden, "Suspicious activity was found. Coins can no longer be earned on this account.", "earn_blocked")
		return
	}
	if s.claimAnomalyHold(r.Context(), sess.UserID) {
		s.recordClaim(r.Context(), sess.UserID, store.ClaimFlowLinkvertise, store.ClaimRejected, "anomaly_hold", s.claimIPHash(r), req.SessionToken)
		writeAnomalyHold(w)
		return
	}
	ver, coins, err := s.lvAds.VerifyProof(r.Context(), sess.UserID, req.SessionToken, req.Counter)
	if err != nil || !ver.Valid {
		// Generic: sub-reasons name dwell clocks and attempt budgets.
		openAIErr(w, http.StatusBadRequest, "proof rejected", "invalid_request_error")
		return
	}
	_, bal, err := s.creditLVReward(r, sess.UserID, req.SessionToken, coins)
	if err != nil {
		s.log.Error("lv credit coins", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not credit reward", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "completed", "balance": bal, "awarded": coins,
	})
}

// creditLVReward writes the ledger row for exactly the pack amount: what
// the tile promises is what lands. No geo multiplier is applied here — a
// "5 coins" reward that credits 3 is a broken promise, and the earn flow
// already carries its own anti-abuse gates. The atomic single-use
// completion already happened inside the Verify* call that authorized
// this; this only moves the money.
func (s *Server) creditLVReward(r *http.Request, userID, sessionToken string, coins int64) (payout, balance int64, err error) {
	payout = coins
	if payout < 1 {
		payout = 1
	}
	gt := s.gate.GeoTier(r.Context(), &domain.User{ID: userID}, peerIP(r))
	refID := sessionToken
	balance, err = s.store.CreditCoins(r.Context(), userID, payout,
		domain.LedgerAdReward, "linkvertise", gt.Tier, 1.0, &refID)
	if err != nil {
		return 0, 0, err
	}
	// A top-up is a top-up whatever the source: over-quota balances
	// recover the moment they can afford to.
	s.maybeRecoverOverage(r.Context(), userID)
	s.trackLVEvent(r.Context(), userID, "linkvertise_completed", map[string]any{
		"coins": payout, "balance": balance,
	})
	return payout, balance, nil
}

// handleLinkvertiseInfo serves the validator-friendly landing page for the
// parent paths and for HEAD probes. Purely informational: no session lookup,
// no verification, no coin movement.
func (s *Server) handleLinkvertiseInfo(w http.ResponseWriter, r *http.Request) {
	writeLinkvertiseLanding(w, "Linkvertise callback endpoint. Complete a valid Linkvertise flow first: this URL needs session and user_id parameters.")
}

// lvEarningBlocked reports whether an account is flagged out of coin
// earning. Lookup failures fail open (the session gates still apply);
// a positively-flagged account fails closed.
func (s *Server) lvEarningBlocked(ctx context.Context, userID string) (bool, error) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return false, err
	}
	return u.CoinEarningBlocked, nil
}

// Empty referrer passes: privacy modes and direct typists send none, and
// blocking them would punish legitimate users for their browser settings.
// A present referrer must belong to the Linkvertise flow; bypass services
// and forged hits arrive with some other host and get no timer, no nonce,
// no path to coins. Heuristic, not proof — the PoW and the clocks behind it
// are the proof.
// lvReferrerAllowed screens the return navigation before any timer starts.
func lvReferrerAllowed(r *http.Request) bool {
	ref := strings.TrimSpace(r.Referer())
	if ref == "" {
		return true
	}
	u, err := url.Parse(ref)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "link-target.net" ||
		host == "linkvertise.com" ||
		strings.HasSuffix(host, ".linkvertise.com") ||
		strings.HasSuffix(host, ".link-target.net")
}

// writeLinkvertiseLanding renders a minimal valid HTML page with 200 OK.
//
// Destination-URL validators (Linkvertise's "vibes" check included) fetch the
// bare target with no query parameters and expect a normal page back. A bare
// 200 with text/html satisfies that; redirects and API-shaped errors do not.
func writeLinkvertiseLanding(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>Linkvertise rewards</title></head><body><main>` +
		`<h1>Linkvertise rewards</h1><p>` + html.EscapeString(message) + `</p>` +
		`</main></body></html>`))
}

// writeLinkvertiseChallenge renders the proof-of-work page. The embedded
// script grinds SHA-256(nonce || counterBE) until it carries `bits` leading
// zero bits, then POSTs the counter. No external resources, no cookies read
// by script, session token embedded as JSON (Go escapes <>& in Marshal).
//
// Two client-side gates ride along, both advisory — the server re-checks
// every clock itself, so a spoofed report shortens nothing:
//
//  1. referrer pre-check: a present referrer outside the Linkvertise flow
//     stops the solver before it burns a cycle;
//  2. adblock heartbeat: the Linkvertise host is probed on load and every
//     2s; the solver pauses while blocked and submit requires a clean probe
//     within the last 10s, so toggling the blocker mid-flow gains nothing.
func writeLinkvertiseChallenge(w http.ResponseWriter, sessionToken, nonce string, bits int, completeAfterUnix int64) {
	// The page carries only what the solver functionally needs (token,
	// nonce, difficulty, endpoint, earliest-submit time). Pack amounts and
	// dwell configuration stay server-side.
	data, _ := json.Marshal(map[string]any{
		"session_token":  sessionToken,
		"nonce":          nonce,
		"bits":           bits,
		"complete_url":   "/api/linkvertise/complete",
		"complete_after": completeAfterUnix,
		"lv_pair": []string{
			"https://link-target.net/favicon.ico",
			"https://linkvertise.com/favicon.ico",
		},
		"lv_dep": []string{
			"https://hcaptcha.com/",
			"https://googletagmanager.com/",
			"https://gstatic.com/",
			"https://inmobi.com/",
			"https://cloudflareinsights.com/",
		},
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>Claim your coins</title></head><body><main>` +
		`<h1>Almost there</h1>` +
		`<p id="lv-status">Verifying your visit&hellip; keep this tab open.</p>` +
		`<script type="application/json" id="lv-data">` + string(data) + `</script>` +
		`<script>(async()=>{const el=document.getElementById('lv-status');` +
		`try{const d=JSON.parse(document.getElementById('lv-data').textContent);` +
		`const ref=document.referrer||'';` +
		`if(ref&&!/link-target\.net|linkvertise\.com/.test(ref)){el.textContent='Please reach this page through the sponsor link in the app.';return;}` +
		`if(!crypto.subtle){el.textContent='This step needs a modern secure browser. Please reopen the link and try again.';return;}` +
		`let lastClean=0,blocked=false;` +
		`async function probeOne(u){for(let a=0;a<2;a++){try{await Promise.race([fetch(u,{method:'HEAD',mode:'no-cors',cache:'no-store'}),new Promise((_,rj)=>setTimeout(()=>rj(new Error('t')),4000))]);return true;}catch(e){await new Promise(r=>setTimeout(r,600));}}return false;}` +
		`async function probe(){let lv=false;for(const u of d.lv_pair){if(await probeOne(u)){lv=true;break;}}let depFail=0;for(const u of d.lv_dep){if(!(await probeOne(u)))depFail++;}blocked=!lv||depFail>2;if(!blocked)lastClean=Date.now();}` +
		`await probe();` +
		`if(blocked){el.textContent='An adblocker is blocking the sponsor flow. Whitelist link-target.net, linkvertise.com and their ad partners, keep them whitelisted, then reload this page.';return;}` +
		`setInterval(async()=>{await probe();if(blocked){el.textContent='Blocked again — keep link-target.net, linkvertise.com and ad partners whitelisted through the whole process, then reload.';}},2000);` +
		`const nBytes=d.nonce.match(/../g).map(h=>parseInt(h,16));` +
		`let c=0,found=false;const t0=Date.now();` +
		`while(!found){if(blocked){await new Promise(r=>setTimeout(r,2000));continue;}` +
		`for(let b=0;b<20000;b++){c++;` +
		`const buf=new Uint8Array(nBytes.length+8);buf.set(nBytes,0);` +
		`const dv=new DataView(buf.buffer);dv.setUint32(nBytes.length,Math.floor(c/4294967296));dv.setUint32(nBytes.length+4,c>>>0);` +
		`const h=new Uint8Array(await crypto.subtle.digest('SHA-256',buf));` +
		`let ok=true,need=d.bits;for(let i=0;i<h.length&&need>0;i++){for(let k=7;k>=0&&need>0;k--){if(h[i]&(1<<k)){ok=false;break;}need--;}if(!ok)break;}` +
		`if(ok&&need<=0){found=true;break;}}` +
		`el.textContent='Verifying your visit… ('+Math.round((Date.now()-t0)/1000)+'s)';` +
		`await new Promise(r=>setTimeout(r,0));}` +
		`if(Date.now()-lastClean>10000){el.textContent='Connection to the sponsor flow was lost. Whitelist link-target.net, linkvertise.com and ad partners, then reload.';return;}` +
		`const waitMs=Math.max(0,(d.complete_after*1000)-Date.now());` +
		`if(waitMs>0){el.textContent='Almost done… finalizing ('+Math.ceil(waitMs/1000)+'s)';await new Promise(r=>setTimeout(r,waitMs));}` +
		`const r=await fetch(d.complete_url,{method:'POST',headers:{'Content-Type':'application/json'},` +
		`body:JSON.stringify({session_token:d.session_token,counter:c})});` +
		`const j=await r.json();` +
		`if(j.status==='completed'){el.textContent='Done! '+j.awarded+' coins added. You can close this tab and return to the app.';}` +
		`else{el.textContent='Verification failed. Please start a new reward from the app.';}` +
		`}catch(e){el.textContent='Something went wrong. Please start a new reward from the app.';}})();</script>` +
		`</main></body></html>`))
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
