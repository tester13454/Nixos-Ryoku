# Adblock Detection + Dwell-Timer Exploit Fix — Implementation Plan

Scope decision: **earn-flow gating only** (no site-wide hard block).

## 1. Exploit root cause

The dwell check measured `now - session.created_at` — wall-clock session
age, not ad-view time. An adblock user passes Linkvertise in ~2s, lands on
the challenge page, and either waits out the 30s or re-clicks start (fresh
session, fresh clock, no lasting penalty). Nothing bound the reward to the
Linkvertise round-trip, and `document.referrer` was unchecked, so bypass
services landed identically to real viewers.

## 2. Server-side fixes (real enforcement)

- **`lv_landed_at` (migration `0021`)**: first callback hit carrying a live
  session stamps it, set-once (`MarkLVLanded`). Completion requires BOTH
  `now - created_at >= 30s` AND `now - lv_landed_at >= LandDwellSecs (20s)`.
  Re-clicking start mints a fresh session with NULL `landed_at` → both
  clocks restart. Hammering "get access" can never shorten the wait.
- **Attempt budget**: `pow_attempts` column, `BumpLVPowAttempts` on each
  failed proof, cap `PowAttemptsMax (10)` → session dies. No counter
  grinding.
- **Referrer screen**: empty referrer passes (privacy modes); a present
  referrer outside `{link-target.net, linkvertise.com}` gets the info page
  with NO timer started and NO nonce issued. Heuristic, documented as such.
- **Kept**: single-live-session invalidate, atomic `CompleteLVSession`,
  3/hr + 10/day rate limits, IP-derived payout tier, PoW (default bumped
  20 → 21 bits).
- **Challenge page honesty fix**: the page now receives `complete_after`
  (landed_at + dwell) and waits before POSTing, so legit users don't eat a
  false "verification failed".

## 3. Client adblock detection (3 checkpoints)

New dependency-free module `client/src/interface/adblock.ts`:
- **Probe battery**: required set (ALL must pass) = LV hosts
  (`HEAD no-cors` to link-target.net + linkvertise.com favicons) plus LV's
  ad/captcha dependencies (`googletagmanager.com`, `gstatic.com`,
  `hcaptcha.com`, `inmobi.com`, `cloudflareinsights.com` — the exact hosts
  seen blocked on the live Linkvertise page, each verified
  network-reachable). `*.cloudfront.net` (rotating per-deploy hashes, no
  root endpoint), Stripe/Chargebee appear as static copy, not probes.
  Generic bait fetch + bait DOM are informational only.
- **Verdict rule**: earn flow requires LV-reachable AND all ad-dep hosts
  reachable; the whitelist card names the exact failing hosts.
- **Checkpoint A** (modal mount + 5s interval): tiles hidden until clean
  verdict; whitelist card names `link-target.net` + Recheck button.
- **Checkpoint B** (pre-redirect): re-probe synchronously inside `onSuccess`
  before `window.open` — no human-toggleable window (same tick chain).
  Blocked → tab never opens.
- **Checkpoint C** (challenge page, inline zero-dep JS): referrer pre-check,
  LV probe on load + 2s heartbeat (solver pauses while blocked), submit
  requires clean probe within 10s.
- **Explicitly NOT implemented**: infinite `debugger` loops, right-click /
  F12 disabling, overlay DOM-destruction. These punish legitimate users
  (devtools, accessibility tooling), break nothing for attackers (who run
  real Chromium via automation), and add zero server-side value. Stated
  in code comments so nobody re-adds them thinking they're missing.

## 4. Trust model (read before "improving" this)

- Client reports are advisory. The server trusts only DB timestamps
  (created_at, landed_at), the atomic completion guard, and PoW validity.
- A spoofed "clean" adblock report shortens nothing.
- Residual risk (honest): a real-Chromium bot that waits out both clocks
  and burns the PoW can earn, bounded by rate caps to ≤200 coins/day.
  Every cheap/fast/replayable path is closed.

## 5. Files changed

- `platform/internal/store/migrations/0021_linkvertise_landed.sql` (new)
- `store_linkvertise.go`: new cols in struct+scan, `MarkLVLanded`,
  `BumpLVPowAttempts`, `ErrLVAttemptsSpent`
- `adapters/linkvertise/linkvertise.go`: landed_at + attempt gates in
  `VerifyProof`
- `config/linkvertise.go`: `LandDwellSecs` (20), `PowAttemptsMax` (10),
  `PowBits` 20→21
- `modules/platform.nix`: matching opts + env
- `api/linkvertise.go`: referrer screen, landed stamping,
  `complete_after` in challenge page, heartbeat/referrer JS
- `client/src/interface/adblock.ts` (new), `LinkvertiseEarn.tsx`
  (checkpoints A+B, whitelist UI)
- `store_linkvertise_test.go`: landed set-once, attempt counting,
  single-live-session tests

## 7. Per-site-exception workaround + adaptive difficulty (2026-10-07)

**Attack:** adblocker disabled for OUR site only. Our probes run under our
site's exception, so they pass; the blocker re-engages on Linkvertise's
site. Client probes fundamentally cannot observe another site's filter
rules, so this is closed server-side:

- **Adaptive PoW difficulty** (migration `0022`, `pow_bits` column):
  `MarkLVLanded` → `Challenge` order guarantees the landing timestamp
  exists before pricing. Landing within `FastLandingSecs` (15s) of start —
  the adblock instant-pass signature, since a real funnel takes far
  longer — earns 24-bit proof (~15–60s CPU); normal landings keep 21 bits
  (~1–2s). Bits are stored at issuance; reloading can't downgrade.
  Verified live: instant landing → 24-bit challenge → 16.5s solve → paid.
- **Fast-landing telemetry**: `linkvertise_fast_landing` events carry
  elapsed seconds, so prevalence is measurable and thresholds tunable.
- **LV anti-bypass token (optional fast path)**: dashboard sidebar →
  Anti-Bypass (or Settings → check Anti-Bypassing), copy the token, hand
  it over for `/etc/secrets/` — NOT in chat/commit. Code already verifies
  `?hash` server-to-server when configured; until then the PoW path above
  is the gate. Anti-bypass only works on Target-Links, never Paste-Links.
- **2026-10-07 status**: token installed at
  `/etc/secrets/platform-lv-api-key` (0440 root:platform),
  `myPlatform.linkvertise.apiKeyFile` points at it. Next: one real earn
  flow to prove the hash fast-path end-to-end, then decide on strict
  `requireHash` mode ("no hash, no coins", PoW fallback off).

## 8. Single-strike burn on verification failure (2026-10-07)

**Report:** "if verification fails the user can just reopen the link and
have it work." True — failed sessions stayed live indefinitely.
**Fix:** definitive failures now consume the session with no credit:
- bad PoW counter, premature submit (>5s grace for clock skew), missing
  challenge/landing on a direct POST, and Linkvertise `FALSE` attestations
  all call `burnSession` (atomic completion, no ledger row);
- reopening shows "session is no longer live" and only a fresh start
  (fresh clocks, fresh work) can proceed;
- transport/config errors and owner mismatches never burn (our fault or
  someone else's session — no griefing vector);
- verified live: bad proof → burned → reopen dead → balance 0 → fresh
  start works.

## 6. Verification performed

- Early GET → "too early" landing, no timer started
- Direct POST without landing → rejected
- Full flow (35s wait → challenge → solve → wait for complete_after →
  POST) → credited, replay + bad counter rejected, balance unchanged
- `go build`, `go vet`, adapter/api/store tests green; `tsc` clean
