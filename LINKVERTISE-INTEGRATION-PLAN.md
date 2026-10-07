# Linkvertise Free Coins Integration with Anubis Anti-Bot Protection

## REVISION (2026-10-07): client-HMAC design removed — Linkvertise anti-bypass instead

An earlier revision pre-computed an HMAC, embedded it in the redirect URL,
and required it back at the callback. That destroyed the security boundary:
the browser received a valid signature before seeing any ad, so anyone could
wait out the dwell timer and call the callback directly. The HMAC is gone
from the client flow. Proof of ad completion now comes from Linkvertise
itself:

1. `start` returns identifiers only:
   `https://link-target.net/<id>?session=<token>&user_id=<uid>` — no secrets.
2. Anti-bypass must be enabled on the LV **Target-Link**. After the ad flow,
   Linkvertise appends `?hash=<64-char>` (valid ~10s, single-verify) to our
   destination URL.
3. The callback verifies that hash server-to-server:
   `POST https://publisher.linkvertise.com/api/v1/anti_bypassing?token=<auth-token>&hash=<hash>`
   and only accepts a literal `TRUE`. Transport failure, `FALSE`, or a
   missing API token all fail **closed** (no coins).
4. Remaining gates (unchanged): session ownership, expiry, server-side dwell
   (`now - created_at >= 30s`), atomic single-use completion, one live
   session per user (older sessions invalidated on `start`), hourly/daily
   rate limits, IP-derived payout tier, loopback-only proxy header trust.
5. Reviewer note on session caps was stale: the invalidate-on-create block
   is present in `store_linkvertise.go`. Registration self-declared-country
   was already fixed; the callback additionally prices from the live peer IP.

## Overview (original)
Add a "Earn Free Coins" flow using Linkvertise rewarded links with Anubis challenge for anti-headless-browser/bot protection.

## Architecture

```
┌─────────────┐     ┌──────────────┐     ┌─────────────┐     ┌────────────────┐     ┌─────────────┐
│   User      │────▶│  Anubis      │────▶│  Backend    │────▶│  Linkvertise   │────▶│  Callback   │
│  clicks     │     │  Challenge   │     │  creates    │     │  (static link) │     │  /verify    │
│  "Earn"     │     │  (PoW)       │     │  session    │     │  reads marker  │     │  validates  │
└─────────────┘     └──────────────┘     └─────────────┘     └────────────────┘     └─────────────┘
                           │                    │                    │                        │
                           ▼                    ▼                    ▼                        ▼
                    ┌──────────────┐     ┌──────────────┐     ┌────────────────┐     ┌─────────────┐
                    │  Blocks      │     │  Session     │     │  30s minimum   │     │  Credit     │
                    │  headless/   │     │  Store       │     │  time check    │     │  Coins      │
                    │  bots        │     │  (DB + HMAC) │     │  (anti-bypass) │     │  (Ledger)   │
                    └──────────────┘     └──────────────┘     └────────────────┘     └─────────────┘
```

---

## 1. Database Migration

**File:** `internal/store/migrations/0019_linkvertise_sessions.sql`

```sql
CREATE TABLE linkvertise_sessions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    coin_amount     INT NOT NULL,
    coin_pack_id    TEXT NOT NULL,
    lv_link_id      TEXT NOT NULL,
    session_token   TEXT NOT NULL UNIQUE,
    hmac_signature  TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at      TIMESTAMPTZ NOT NULL,
    completed_at    TIMESTAMPTZ,
    ip_address      INET,
    user_agent      TEXT,
    anubis_verified BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE INDEX idx_linkvertise_sessions_user ON linkvertise_sessions(user_id);
CREATE INDEX idx_linkvertise_sessions_token ON linkvertise_sessions(session_token);
CREATE INDEX idx_linkvertise_sessions_expires ON linkvertise_sessions(expires_at);

-- Rate limiting table
CREATE TABLE linkvertise_rate_limits (
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    window_start  TIMESTAMPTZ NOT NULL,
    request_count INT NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, window_start)
);
```

---

## 2. Anubis Integration

### What is Anubis?
Anubis (github.com/TecharoHQ/anubis) is a proof-of-work challenge system that blocks automated scrapers and headless browsers by requiring clients to solve a computational puzzle before accessing protected endpoints.

### Integration Points

1. **Frontend**: Anubis challenge page before redirecting to Linkvertise
2. **Backend**: Verify Anubis token before creating Linkvertise session
3. **Nix**: Deploy Anubis as a sidecar service

### Anubis Configuration (Nix)

```nix
# modules/platform.nix
anubis = {
  enable = lib.mkOption { type = lib.types.bool; default = true; description = "Enable Anubis anti-bot protection"; };
  bindAddress = lib.mkOption { type = lib.types.str; default = "127.0.0.1"; };
  port = lib.mkOption { type = lib.types.int; default = 8092; };
  difficulty = lib.mkOption { type = lib.types.int; default = 18; description = "PoW difficulty (higher = harder)"; };
  validityPeriod = lib.mkOption { type = lib.types.str; default = "10m"; description = "How long a solved challenge is valid"; };
  policy = lib.mkOption { type = lib.types.str; default = "challenge"; description = "Policy: challenge | block | allow"; };
  target = lib.mkOption { type = lib.types.str; default = "/api/me/coins/linkvertise/start"; description = "Path to protect"; };
};
```

### Anubis Service (systemd)

```nix
systemd.services.anubis = lib.mkIf cfg.anubis.enable {
  description = "Anubis anti-bot challenge service";
  after = [ "network.target" ];
  serviceConfig = {
    Type = "simple";
    User = "platform";
    Group = "platform";
    ExecStart = "${pkgs.anubis}/bin/anubis";
    Environment = [
      "BIND_ADDRESS=${cfg.anubis.bindAddress}:${toString cfg.anubis.port}"
      "DIFFICULTY=${toString cfg.anubis.difficulty}"
      "VALIDITY_PERIOD=${cfg.anubis.validityPeriod}"
      "POLICY=${cfg.anubis.policy}"
      "TARGET=https://${config.networking.hostName}.${config.networking.domain}/api/me/coins/linkvertise/start"
      "LOG_LEVEL=info"
    ];
    Restart = "on-failure";
    RestartSec = 5;
  };
};
```

---

## 3. Configuration (Go + Nix)

**File:** `internal/config/linkvertise.go` (new)

```go
package config

import "time"

type LinkvertiseConfig struct {
    Enabled           bool
    APIKey            string
    BaseURL           string        // "https://linkvertise.com"
    CallbackSecret    string        // HMAC secret for callback verification
    MinDwellSecs      int           // 30 seconds
    SessionTTL        time.Duration // 10 minutes
    RateLimitHour     int           // 3 per hour
    RateLimitDay      int           // 10 per day
    AllowedCountries  []string      // ISO alpha-2 codes
    CoinPacks         []LinkvertiseCoinPack
    AnubisEnabled     bool          // Require Anubis challenge before session creation
    AnubisEndpoint    string        // Internal Anubis endpoint for verification
}

type LinkvertiseCoinPack struct {
    ID       string // "pack_100", "pack_550", "pack_1500"
    Coins    int64  // 100, 550, 1500
    LVLinkID string // Placeholder: "lv_pack_100", etc.
    Label    string
    MinAds   int
}

func DefaultLinkvertiseConfig() LinkvertiseConfig {
    return LinkvertiseConfig{
        BaseURL:          "https://linkvertise.com",
        MinDwellSecs:     30,
        SessionTTL:       10 * time.Minute,
        RateLimitHour:    3,
        RateLimitDay:     10,
        AllowedCountries: []string{},
        AnubisEnabled:    true,
        AnubisEndpoint:   "http://127.0.0.1:8092",
        CoinPacks: []LinkvertiseCoinPack{
            {ID: "pack_100", Coins: 100, LVLinkID: "lv_pack_100", Label: "Watch 2 ads for 100 coins", MinAds: 2},
            {ID: "pack_550", Coins: 550, LVLinkID: "lv_pack_550", Label: "Watch 5 ads for 550 coins", MinAds: 5},
            {ID: "pack_1500", Coins: 1500, LVLinkID: "lv_pack_1500", Label: "Watch 10 ads for 1500 coins", MinAds: 10},
        },
    }
}
```

**Nix options** (add to `modules/platform.nix`):

```nix
linkvertise = {
  enable = lib.mkOption { type = lib.types.bool; default = false; description = "Enable Linkvertise free coins"; };
  apiKey = lib.mkOption { type = lib.types.nullOr lib.types.str; default = null; };
  callbackSecret = lib.mkOption { type = lib.types.nullOr lib.types.str; default = null; };
  minDwellSeconds = lib.mkOption { type = lib.types.int; default = 30; };
  rateLimitHour = lib.mkOption { type = lib.types.int; default = 3; };
  rateLimitDay = lib.mkOption { type = lib.types.int; default = 10; };
  allowedCountries = lib.mkOption { type = lib.types.listOf lib.types.str; default = [ ]; };
  anubisEnabled = lib.mkOption { type = lib.types.bool; default = true; description = "Require Anubis challenge before Linkvertise session"; };
  coinPacks = lib.mkOption {
    type = lib.types.listOf (lib.types.attrsOf lib.types.str);
    default = [
      { id = "pack_100"; coins = "100"; lvLinkId = "lv_pack_100"; label = "Watch 2 ads for 100 coins"; minAds = "2"; }
      { id = "pack_550"; coins = "550"; lvLinkId = "lv_pack_550"; label = "Watch 5 ads for 550 coins"; minAds = "5"; }
      { id = "pack_1500"; coins = "1500"; lvLinkId = "lv_pack_1500"; label = "Watch 10 ads for 1500 coins"; minAds = "10"; }
    ];
  };
};
```

---

## 4. Store Layer

**File:** `internal/store/store_linkvertise.go` (new)

Key functions:
- `CreateLVSession(ctx, userID, packID, lvLinkID, ip, ua, anubisToken, cfg)` — validates Anubis token, creates session with HMAC
- `GetLVSession(ctx, token)` — lookup by session token
- `CompleteLVSession(ctx, token)` — atomic completion (single-use)
- `checkLVRateLimit(ctx, userID, cfg)` — hourly/daily limits
- `verifyLVToken(secret, userID, token, coins, sig)` — HMAC verification
- `verifyAnubisToken(endpoint, token)` — HTTP call to Anubis to verify challenge solution

---

## 5. Adapter Layer

**File:** `internal/adapters/linkvertise/linkvertise.go` (new)

```go
type LinkvertiseAds struct {
    cfg  *config.LinkvertiseConfig
    store *store.Store
    httpClient *http.Client
}

func (l *LinkvertiseAds) IssueToken(ctx context.Context, userID, packID, ip, ua, anubisToken string) (string, string, error) {
    // 1. Verify Anubis challenge if enabled
    // 2. Check rate limits
    // 3. Validate pack
    // 4. Create session with HMAC
    // 5. Return redirect URL + session token
}

func (l *LinkvertiseAds) Verify(ctx context.Context, userID, sessionToken, hmacSig string, dwellSecs int) (adapters.AdVerification, int64, error) {
    // 1. Get session
    // 2. Validate ownership
    // 3. Validate HMAC
    // 4. Validate dwell time (>= 30s)
    // 5. Complete session atomically
    // 6. Return coin amount
}
```

---

## 6. API Endpoints

### POST /api/me/coins/linkvertise/start
**Auth required** | **Anubis challenge required**
```json
Request:  { "pack_id": "pack_100", "anubis_token": "..." }
Response: { "redirect_url": "https://linkvertise.com/lv_pack_100?session=xyz&user=123", "session_token": "xyz", "expires_at": "..." }
```

### GET /api/linkvertise/callback
**Public (Linkvertise calls this)**
```
Query params: session=xxx&user_id=yyy&status=completed&dwell_secs=45&hmac=abc123
Action: Verify HMAC, check dwell >= 30s, complete session, credit coins, redirect to /?lv_success=1&coins=100
```

### POST /api/me/coins/linkvertise/verify
**Auth required** (frontend polls this)
```json
Request:  { "session_token": "xyz" }
Response: { "status": "pending|completed|failed|expired", "coins_awarded": 100 }
```

---

## 7. Frontend Flow

```
1. User clicks "Earn Free Coins" in Account settings
       │
       ▼
2. Modal opens: LinkvertiseEarn.tsx shows 3 packs (100/550/1500)
       │
       ▼
3. User selects pack → Frontend calls POST /api/me/coins/linkvertise/start
       │         (includes Anubis token from challenge)
       ▼
4. Anubis middleware validates token → Backend creates session
       │
       ▼
5. Backend returns redirect_url + session_token
       │
       ▼
6. Frontend navigates to redirect_url (Linkvertise page)
       │
       ▼
7. User completes Linkvertise ads (min 30 seconds)
       │
       ▼
8. Linkvertise redirects to GET /api/linkvertise/callback?session=...&status=completed&dwell_secs=45&hmac=...
       │
       ▼
9. Backend verifies → credits coins → redirects to /?lv_success=1&coins=100
       │
       ▼
10. Frontend detects success params → shows success toast/modal
       │
       ▼
11. (Optional) Frontend polls /verify for real-time status
```

---

## 8. Anti-Headless Browser Measures

### Anubis Challenge
- **PoW Difficulty**: 18 (configurable)
- **Validity**: 10 minutes
- **Policy**: "challenge" (show puzzle, don't block outright)
- **Protected Endpoint**: `/api/me/coins/linkvertise/start`

### Additional Checks
1. **User-Agent analysis**: Reject known headless strings
2. **Canvas fingerprinting**: Detect headless Chrome via canvas rendering differences
3. **WebGL fingerprinting**: Detect missing GPU renderer
4. **Behavioral**: Require mouse movement/clicks before challenge
5. **Rate limiting**: 3/hour, 10/day per user + IP-based limits

### Anubis Frontend Integration

```tsx
// In LinkvertiseEarnModal - before calling start API
const [anubisToken, setAnubisToken] = createSignal<string | null>(null);

const solveAnubis = async () => {
  // Anubis injects a challenge; we wait for it to complete
  // Anubis sets a cookie or localStorage token automatically
  // We read it and send with our request
  const token = await waitForAnubisToken(); // polls for anubis token
  setAnubisToken(token);
};
```

---

## 9. Analytics/Tracking Events

Track at each funnel step:
- `linkvertise_started` — user selected pack, Anubis passed
- `linkvertise_redirected` — browser navigated to Linkvertise
- `linkvertise_completed` — callback verified, coins credited
- `linkvertise_failed` — verification failed (dwell, HMAC, expired)
- `linkvertise_rate_limited` — user hit rate limit

---

## 10. Implementation Checklist

| Phase | Task | Files |
|-------|------|-------|
| **DB** | Migration 0019_linkvertise_sessions.sql | `internal/store/migrations/` |
| **Config** | LinkvertiseConfig + AnubisConfig + Nix options | `internal/config/`, `modules/platform.nix` |
| **Store** | Session CRUD, rate limits, HMAC, Anubis verify | `internal/store/store_linkvertise.go` |
| **Adapter** | LinkvertiseAds implementing logic | `internal/adapters/linkvertise/` |
| **API** | handleLinkvertiseStart, Callback, Verify | `internal/api/linkvertise.go` |
| **Routes** | Register 3 endpoints in api.go | `internal/api/api.go` |
| **Anubis** | Nix service + systemd unit | `modules/platform.nix` |
| **Frontend** | Earn modal, redirect, success, verify polling | `packages/client/components/app/interface/coins/` |
| **Types** | TypeScript interfaces | `packages/client/src/interface/linkvertise.ts` |
| **Tests** | Unit tests for session, HMAC, dwell, rate limit | `*_test.go` |
| **E2E** | Integration test with mock Linkvertise + Anubis | `scripts/e2e-dramatis.sh` |

---

## 11. Security Checklist

- [ ] Session token: 128-bit entropy (32-char hex)
- [ ] HMAC-SHA256 on session_token + userID + coins
- [ ] Single-use sessions (atomic UPDATE with state guard)
- [ ] Minimum dwell time: 30 seconds enforced server-side
- [ ] Rate limits: 3/hr, 10/day per user + IP
- [ ] Geo restrictions: ISO country code allowlist
- [ ] Anubis PoW challenge before session creation
- [ ] Anubis token verified server-side
- [ ] Callback validates HMAC before any state change
- [ ] No coins credited without verified callback
- [ ] Ledger entry with source="linkvertise", reason="ad_reward"
- [ ] Expired sessions cleaned up (cron or on access)
- [ ] Static Linkvertise link rejects requests without valid session marker

---

## 12. Placeholder Values (Replace When Live)

| Config | Placeholder |
|--------|-------------|
| Linkvertise API Key | `lv_api_key_placeholder` |
| Callback Secret | `lv_callback_secret_placeholder` (32+ chars) |
| LV Link ID (100) | `lv_pack_100` |
| LV Link ID (550) | `lv_pack_550` |
| LV Link ID (1500) | `lv_pack_1500` |
| Anubis Difficulty | `18` |
| Allowed Countries | `[]` (empty = all) |

---

## 13. Deployment Steps

1. Apply migration: `0019_linkvertise_sessions.sql`
2. Add Nix options for `linkvertise` and `anubis`
3. Build and deploy backend: `sudo nixos-rebuild switch --flake '.#nixos'`
4. Deploy frontend: `scripts/deploy-dramatis-web.sh`
5. Configure Linkvertise dashboard:
   - Create 3 links with destination: `https://yourdomain.com/api/linkvertise/callback`
   - Enable custom parameters: `session`, `user_id`, `dwell_secs`, `hmac`
   - Set postback/callback URL
6. Set secrets in `/etc/secrets/`:
   - `platform-lv-api-key`
   - `platform-lv-callback-secret`
7. Test flow end-to-end
8. Monitor analytics events

---

## 14. Rollback Plan

If issues arise:
1. Disable in Nix: `linkvertise.enable = false; anubis.enable = false;`
2. Rebuild: `sudo nixos-rebuild switch --flake '.#nixos'`
3. Frontend hides "Earn Free Coins" button when `enabled: false` from `/api/me/coin-packs`