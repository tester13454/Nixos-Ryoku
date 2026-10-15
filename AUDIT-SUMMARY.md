# Audit: AI Character Platform — State of the Work

## 1. System Architecture (as built and deployed)

### Service topology
A single NixOS host runs the full stack:

- **PostgreSQL 17** with pgvector (installed via a root oneshot unit before the app role migrates, because pgvector is not a `trusted` extension)
- **Three separate databases**:
  - `platform` — accounts, conversations, memory, ledger (the main store)
  - `platform_devices` — anti-abuse device fingerprints (no foreign keys to accounts; only opaque hashes)
  - `platform_training` — WS13 training capture (no join keys to accounts; rotating HMAC subjects)
- **Platform service** — Go backend, listening on loopback only, behind Tailscale
- **Two llama.cpp sidecars** — a Qwen3-Embedding model (1024-dim) for candidate generation and a bge-reranker-v2-m3 for cross-encoder reranking
- **Anubis** anti-bot reverse proxy in front of the earn-flow entry point
- **Memory worker** — a periodic systemd timer running a Python job for L2/L3 extraction
- **Load detector** — a systemd timer that publishes a busy/idle verdict with hysteresis (the quiet-hours signal the gate reads)

### Separation of concerns
The three databases are deliberately isolated. The account database holds identities; the training database holds text destined for a training set, keyed only by a rotating pseudonymous subject; the devices database holds only opaque hashes. No foreign key crosses a database boundary, and no query path joins a training or device row back to an account.

## 2. Backend (Go — `platform/`)

### 2.1 Request path & HTTP surface
- **OpenAI-compatible `/v1/chat/completions`** with SSE streaming — the "pipe" that an unmodified AGPL client targets
- Full REST API under `/api/`: auth, usage gate, coin ledger, memory cards, characters, conversations, messages, engagement beacons, Linkvertise earn flow, ad checkpoints
- **Stoat compatibility layer** (`api/stoatcompat/`): 26 files implementing the SillyTavern-compatible websocket protocol — chat open/send/reroll/typing, group chat fan-out, message variants, pins, reactions, read cursors, sync settings
- **Embedded first-party webapp** served on `/` (same-origin, no CORS needed)

### 2.2 Core packages
| Package | Role |
|---|---|
| `internal/config` | Env-driven config; adapter selection is a config toggle |
| `internal/domain` | Shared types; coins are `int64` minor units, never floats |
| `internal/store` | Postgres persistence; 27 migrations embedded via `go:embed`, re-applied on every boot |
| `internal/gate` | WS4 usage gate: paid tiers bypass spend but still count; ad-granted session budget spent first; daily soft cap (60); beyond-cap heavy turns cost coins |
| `internal/adapters` | Port interfaces: `GeoPort`, `AdPort`, `PaymentPort`, `ModelPort` |
| `internal/auth` | PBKDF2 password hashing, opaque HMAC session tokens stored only hashed |
| `internal/retrieval` | Retrieval pipeline: embed → vector search 20 → rerank → inject top 5 as system message |
| `internal/training` | WS13 training store: separate DB, rotating monthly HMAC subjects, PII scrubber |
| `internal/devices` | Anti-abuse device store: separate DB, opaque hashes only, ban-evasion linkage |
| `internal/pooling` | WS9 behavior pooling: weekly de-identified aggregates, K≥10 enforced in Go before any write |
| `internal/attest` | Onboarding attestation: hardware attestation + canvas fingerprint for account-farming defense |
| `internal/feedback` | WS13 feedback gate: decides whether a thumbs-up/down event is captured |
| `internal/reqctx` | Request-scoped context propagation |

## 3. What Was Built This Pass (per `PLAN-V5-GAP.md`)

### 3.1 WS8 Consent & Data Rights
- **`consent_training`, `consent_version`, `consent_at`, `region`, `age_verified`** columns on `users` (migration 0017)
- Versioned consent: the current notice version is stored alongside the flag; `SetConsent` refuses unknown versions rather than silently correcting
- Withdrawal clears both the flag and the timestamp — a stale `consent_at` must not imply a live agreement
- `TrainingEligible()` is a single function checking consent + version + age + tier (excludes BYOK/Power and Temporal tiers, both of which promise data is not used for training)
- `GET/POST /api/me/consent` — the notice text is served by the backend, not shipped in the client
- `GET /api/me/data` — assembles account, conversations, messages, memory cards, coin ledger, and prior requests into one document
- `POST /api/me/data-requests` — export and deletion are **queued**, not performed inline; both are irreversible from the owner's side, so the plan asks for an auditable trail
- Region is `NOT NULL DEFAULT ''` — the nullable bug that broke every existing account read was fixed

### 3.2 Memory Cards UI + L1 Cap
- `POST /api/memory/cards`, `PUT /api/memory/cards/{id}`, list scoped by conversation and character
- Hand-editing confined to **L1** only. L2 summaries and L3 triples are derived state: an in-place edit would be overwritten by the next compaction pass, so the write is refused (403) rather than accepted and silently lost
- An edit also cannot change a card's layer, which would let a hand-written summary pass as an engine inference
- 400-character cap per card; L1 capped at 18 messages
- Prompt-injection sanitisation: role markers stripped, system-bearing fields fenced, single import funnel (`ImportRemoteCard`) for every provider path

### 3.3 `{{user}}` Resolves to a Chosen Name
- Dedicated `username` column (migration 0018), distinct from `display_name`
- `promptUserName` resolves in order: chosen username → non-email-looking display name → generic name. The email address is never a fallback
- Every prompt block expands macros, including the memory block

### 3.4 WS13 Training Store Foundation
- **Separate database** with its own pool, DSN, and role — no join keys to the account database
- **Rotating pseudonymous subject**: HMAC(pepper, monthly-rotation, user_id), truncated to 16 bytes. Derivable from `(user, time)` because the account DB cannot be joined. The pepper is required — the store refuses to open without one — and is supplied as a file so it never enters the process environment
- **Eligibility gate**: every WS13 exclusion is an independent bar (consent, recorded notice version, verified age, not BYOK/Temporal, own card, not moderation-flagged). Reuses `store.TrainingEligible` so "consented" has one definition
- **PII scrubber**: regex floor for emails, URLs, IPs, cards (Luhn-checked), phones, handles, addresses, payment amounts, plus persona and account-name substitution. Idempotent; paragraph structure survives
- **Capture is off by default** — needs both a DSN and `PLATFORM_TRAINING_ENABLED`
- **Consent changes and delete-my-data reach the training store** — deletion sweeps the current *and* previous rotation window
- **`POST /api/messages/{id}/feedback`**: records rating ±1 together with the takes the reader moved away from. Thumbs on every assistant reply; rating a reader's own message is refused
- **`POST /api/messages/{id}/preference`**: records chosen-over-rejected as a separate signal (no verdict)

### 3.5 Linkvertise Free Coins
- Full anti-abuse flow with server-to-server anti-bypass verification, adaptive PoW, and client-side adblock detection
- **Flow**: start → session creation (30s minimum dwell + rate limits) → Linkvertise redirect → callback with `?hash=` → server-to-server anti-bypass verification → PoW challenge → coin credit
- **Dwell-timer exploit fix**: `lv_landed_at` (first callback hit) + `pow_attempts` budget (max 10 failures). Re-clicking start mints a fresh session, restarting both clocks
- **Adaptive PoW**: fast landings (<15s — the adblock instant-pass signature) earn 24-bit challenges (~16–60s CPU); normal landings keep 21 bits (~1–2s)
- **Single-strike burn**: definitive failures (bad PoW, premature submit, Linkvertise FALSE) consume the session with no credit
- Region gating: IP-derived payout tier, never client-supplied country

### 3.6 Security Fixes
- **Cross-tenant read of private card prose** (severe): `POST /api/conversations` accepted `character_id` with no ownership check and seeded the conversation from that card's `first_mes`. Fixed in the store layer — `CreateConversation` now verifies every referenced character
- **Paywall bypass** (severe): with no payment adapter configured, `POST /api/me/subscription` returned a subscription id and wrote the tier unconditionally, upgrading anyone to Temporal Memory (unlimited turns + heavy models at zero cost). Added a gate that refuses while the payment adapter is mock
- **Self-declared geo tier** (moderate): the adapter's IP-hint argument was being handed a client-supplied country code, and that value was stored as the permanent `store_country`, buying a lifetime A-tier payout by sending `{"country":"US"}` at registration. Now resolved from the peer address with alpha-2 shape validation

### 3.7 Economic System Fixes
- `ClaimEarn` (streaks/shares/ad rewards) is now atomic in SQL with a `daily_earn_caps` table and a `WHERE used < limit` guard — previously looped into unlimited coin minting
- `SpendSessionBudget` uses `RowsAffected` from a conditional `UPDATE ... WHERE session_budget > 0` — the hint read is no longer trusted
- `APIRateLimit` is now constructed and applied to completions, imports, coins, subscription, checkpoints — was configured and never constructed
- Quiet hours are now genuinely load-driven: the detector publishes a verdict on a 60s timer with hysteresis; the gate reads it with a 300s staleness ceiling
- Geo payout multiplier applied to checkpoint rewards (was hardcoded 1.0)

### 3.8 Prompt Budget & Layout
- Budget is now divided among populated fields only (empty fields donate their slice to others)
- Character block grew 20%→32%, history 60%→48% (envelope stays at 0.80)
- `enforceWindow` measures the finished prompt and sheds transcript turns until it fits — only transcript turns are shed; the character block is never truncated
- Example dialogue keeps head AND tail, cut on exchange boundaries
- Lorebook is parsed, keyword-scanned, and injected after the card block, drawing from the same static pool

## 4. Data Model Evolution (27 migrations)

The schema grows through 27 idempotent migrations (all use `IF NOT EXISTS`, re-applied on every boot). Key milestones:

| # | Schema area |
|---|---|
| 0001 | Core: users, sessions, characters, conversations, messages, coin_ledger, ad_rewards, daily_usage, daily_streaks, memory_cards, pool_ledger, data_requests |
| 0002–0003 | Bi-temporal memory (valid_from/valid_to, supersedes_id/superseded_by), canonical slots (unique index), extraction watermark, 768-dim embeddings, character ownership |
| 0004 | Ad checkpoints as real objects (one live per user, single impression, grading evidence) |
| 0005 | `observed_at` for sup­cession ordering |
| 0006 | Embedding dimension widening 768→1024 with a guarded DO block (the width check makes the destructive step happen exactly once) |
| 0007 | UI compat: group chats, per-message speaker, pins, soft-delete, compat IDs (26-char Crockford Base32), sync cursors |
| 0008 | Public catalog visibility (visibility + discoverable + discovery_state) |
| 0009 | Widen compat IDs for catalog and session kinds |
| 0010 | Backfill one direct conversation for every char­acter with none |
| 0011 | Clear dangling read cursors (unresolvable cursors locked clients on "Connecting") |
| 0012 | Alternate AI responses (variants) — re-rolls stored, not overwritten |
| 0013 | Full character card fields (description, examples, system prompt, post-history instructions) |
| 0014 | Lineage (parent/branch root) + engagement events + affinity scores |
| 0015 | Seed empty chats from card greetings |
| 0016 | Rate limits table (import/provider throttling) |
| 0017 | Consent columns (consent_training, consent_version, consent_at, region, age_verified) |
| 0018 | Username column (NOT NULL CHECK, 1–40 chars) |
| 0019–0022 | Linkvertise sessions, PoW challenge, landing dwell, adaptive difficulty |
| 0023 | Onboarding attestation (account-farming defense: risk_score, attestation_flags, registration_ip_hash) |
| 0024 | Strikes, appeals, suspension (dry-run mode) |
| 0025 | Policy agreement audit trail |
| 0026 | Behavior pools (WS9: K-anonymity aggregates, no user_id column) |

### Design principle: SQL-level invariants
Coins never go negative (CHECK constraint + guarded `UPDATE WHERE coins >= $1`). Balance mutations are atomic under concurrency (single-statement check-and-write). One live ad checkpoint per user (partial unique index). One active fact per slot (partial unique index with `coalesce(character_id, '')`). Single-use ad reward tokens (PK). Streak/earn claims are atomic (`INSERT ... ON CONFLICT DO UPDATE ... WHERE claims < limit RETURNING claims`).

## 5. What Was Built Earlier (pre-audit)

| Area | Before | After |
|---|---|---|
| Ad coin earn | No daily cap; unlimited tokens | Atomic claim against `daily_earn_caps` with `AdEarnLimit` (default 3/day), claim released on credit failure |
| Geo tier precedence | Peer IP overrode store country | Store country pins the tier; IP is fallback only |
| Geo source | Ad earn used store country; turn billing used IP | Both via `gate.GeoTier` |
| Checkpoint credit | Hardcoded 1.0 multiplier | Geo multiplier applied |
| API rate limiting | Configured, never constructed | Limiter built and applied to all metered routes |
| Quiet hours | Static env flag only | Load detector publishes verdict with hysteresis; gate reads with staleness ceiling |
| Model residency | Dead `keepAlive` option | Per-request `keep_alive` + service-level `OLLAMA_KEEP_ALIVE` |
| Roleplay sampling | `rp-8b`/`rp-14b` matched no preset | Resolve to roleplay profile (repeat penalty 1.05→1.12, repeat_last_n 64→160, max_tokens 512→1024) |
| E2E suite | 5 failures from test pollution | 188 checks green against both mock and production databases |

## 6. Memory System (WS2)

### L1 — Working layer
- User-authored facts, capped at 18 messages (token budgeting alone did not implement it: short messages cost nothing against the window, so the whole transcript passed and older parts were never summarised out)
- 400-char cap per card

### L2 — Summarisation
- Compacts rather than appends: each pass folds the previous summary forward and supersedes it (one active summary per conversation enforced by a data invariant)
- Triggers every 30 new messages per pass (was every 6)

### L3 — Triple extraction
- Bi-temporal ledger with canonical slots: the free-text predicate is collapsed onto a canonical slot, and at most one active value per `(user, character, slot)` is enforced by a partial unique index
- pgvector (1024-dim) backs **retrieval only** — cosine similarity cannot distinguish a contradiction from a restatement (AUROC ~0.59 for value flips), so supersession is structural, not embedding-based
- Extraction runs as a periodic Python worker (`memory-worker/worker.py`), separate from the Go request path

### Retrieval pipeline (WS3)
Embed the user message → vector search 20 candidates → cross-encoder rerank → inject the best 5 as a system message between the character block and the transcript. Measured ~200ms for the rerank, ~8ms to embed. The reranker is load-bearing: for "where does maya live?" the vector search puts the correct card first by only a hair, and the cross-encoder separates it decisively from "alex lives in Lisbon" (+5.06 vs −5.94).

## 7. Monetisation Gate (WS4)

### Decision order per turn
1. Paid tiers (Power/BYOK, Temporal) bypass spend but still log usage
2. Session budget (granted by ad checkpoints) is spent first — the read is only a hint; the conditional `UPDATE ... WHERE session_budget > 0` + `RowsAffected` is the real test
3. Daily soft cap: free turns allowed up to the cap (default 60)
4. Beyond cap: heavy models cost coins; a short turn may cost nothing (`beyondCost = CoinPerAdBase / 2`)
5. Quiet hours lift caps (4× daily cap)

### Economic parameters
| Parameter | Value |
|---|---|
| Daily turn cap | 60 (4× during quiet hours) |
| Heavy turn cost | 2 coins |
| Group turn cost | 5 coins |
| Coins per ad (tier A/B/C) | 10 / 6 / 3 |
| Checkpoint interval | Every 15 turns |
| Streak bonus | +5, once per day |
| Share bonus | 15 coins, capped 3/day |
| Ad earn limit | 3/day |

### Scorecard vs. plan
| Target | Plan | Actual | Match |
|---|---|---|---|
| Free turns/day | 50–75, dynamic from GPU load | 60, static | range only |
| Checkpoint grants | 20 turns | 0 | no |
| Streak | chain, +5/day | +5 flat, once/day, no chain | partial |
| Ad minimum watch | 30s | 3s | no |

## 8. Anti-Abuse, Moderation & Enforcement

### 8.1 Onboarding attestation (account-farming defense)

**Files:** `internal/attest/attest.go`, migration `0023_onboarding_attestation.sql`

- WebAuthn hardware attestation + canvas fingerprint + CPU-time measurement
- `ScoreAttestation` (line 84–140): 0–100 risk score from IP velocity, CPU anomaly, hardware contradiction, timing, canvas fingerprint matching, claim-abuse counters
- `Route` (line 146–161): Blocking requires hardware-anchored signal (`cpu_anomaly` or `hardware_contradiction`); velocity+fingerprint alone caps at monitor
- `hardwareContradiction` (line 166–180): Detects software rendering + high core count, or low RAM + high core count
- `StableHash` (line 190–264): Hashes coarse device signals (cores, RAM, GPU family, screen size, timezone, language, touch, color depth, pixel ratio) into an opaque stable identifier
- `DeviceBuckets` (line 286–326): Reduces device to class labels for comparison
- `GPUFamily` (line 270–278): Reduces WebGL renderer to coarse family bucket
- New accounts start with `coin_earning_blocked = TRUE` — set explicitly by the registration handler, not by the column default, so seed/test inserts and pre-existing rows stay open
- `registration_ip_hash` is HMAC(ip, token-secret || YYYY-MM-DD), rotated daily, raw IP never touches disk

### 8.2 Device fingerprinting & relinking tracking

**Files:** `internal/devices/devices.go`, `internal/tlsfp/tlsfp.go`, migration `0030_quarantine.sql`, `0031_quarantine_tls.sql`

- `device_fingerprints` table: `user_id` (opaque TEXT), `stable_hash` (VARCHAR 64), `full_json` (JSONB), `first_seen`, `last_seen`. PK is `(user_id, stable_hash)`. No foreign keys.
- `banned_devices` table: `device_hash` PK, `reason`, `created_at`
- `banned_ips` table: `ip_hash` PK, `reason`, `created_at`
- `RecordFingerprint` (line 82–97): Upserts (user, device) observation
- `DeviceHashesForUser` (line 100–116): Lists all device hashes for an opaque ID
- `FingerprintsForUser` (line 128–150): Lists full device observations for inspection
- `LinkedAccounts` (line 200–220): **Core relinking surface** — given device hashes, returns all opaque account IDs ever seen on them. This is how the system tracks when the same physical device is used by different accounts.
- `BanDevice` / `BanIP` (line 167–178, 251–262): Blacklists hashes
- `IsBannedDevice` / `IsBannedIP` (line 153–164, 181–192): Checks ban status
- TLS fingerprinting (JA3/JA4) in `internal/tlsfp/`: parses TLS ClientHello to extract JA3/JA4 fingerprints. `Listener` wraps TCP listener to peek at ClientHellos. Used by the quarantine worker to detect novel TLS stacks on existing accounts.
- `deviceDelta` in quarantine: compares incoming device class buckets against the account's known-device profile. A new GPU family that is software rendering against hardware history = handoff.
- `JA4Novel`: reports a TLS stack the account never presented before. "Automation reuses one stack everywhere; humans accumulate several over years, so novelty alone is never a failure — only company."

### 8.3 Strikes system

**Files:** `internal/store/store_moderation.go`, migration `0024_strikes_appeals.sql`, `0029_appeals_lifecycle.sql`

- `StrikesToSuspend = 3` corroborated strikes (spread across separate signals or days, never three from one heuristic in one burst)
- `RecordStrike` (line 15–27): Appends to `account_strikes`, returns total
- `StrikeCount` (line 30–37): Read-only count
- `SetSuspended` (line 40–46): Sets `users.suspended` boolean
- `DeleteSessionsForUser` (line 49–56): Revokes all sessions
- `RecordAppeal` / `RecordAppealWithRef` (line 61–83): Files appeal, one open at a time
- `UpdateAppealStatus` (line 169–184): Moves appeal to granted/denied exactly once
- `StrikesForUser` (line 193–210): Lists strike reasons for review snapshots
- `users.role` column (default 'user'; reviewers promoted by direct UPDATE only)
- Appeal lifecycle: `reviewed_at`, `reviewed_by`, `review_reason`, `wave_id`, `case_id`
- Unique index: one open appeal per account
- Appeal queue with one open appeal at a time per user

### 8.4 Quarantine / secondary-device inspection

**Files:** `internal/quarantine/quarantine.go`, `internal/ingress`, `internal/store/store_quarantine.go`, migration `0030_quarantine.sql`

- `GraphBadFloor = 2`: If 2+ already-flagged/suspended accounts share the incoming device hash, it is called "a sale or handoff"
- `deviceDelta` (line 143–166): Detects when incoming device looks like a different machine class (e.g., phone account arriving on SwiftShader software rendering = handoff shape)
- `softwareRenderers`: `swiftshader`, `llvmpipe`, `mesa` — GPU buckets no real handheld ships as primary renderer; a farm VM signature
- Four verdict rules: `graph_bad_accounts`, `device_delta_corroborated`, `geo_impossible_travel`, `subnet_funnel`
- Quarantine sessions: restricted opaque tokens answering `202 PENDING_AUTHORIZATION`; `authed()` and facade `sessionUser` deny everything except status and appeal doors while a `pending` row exists
- Inspection worker (hourly): Tier 1 GPU-handoff delta, Tier 2 subnet-funnel velocity + burn history, Tier 3 exact-match graph with flagged-or-suspended counting

### 8.5 Enforcement v2 — deep flagging + delayed wave bans

**Files:** `internal/flags/flags.go`, `internal/flags/emitters.go`, `internal/enforcement/enforcement.go`, `internal/enforcement/engine.go`, migration `0027_enforcement.sql`, `internal/store/store_enforcement.go`

Built per `docs/ENFORCEMENT-V2-PLAN.md`. Three layers, all live:

**Layer 1 — Signal flags** (`internal/flags`, migration 0027):
- Six families: `FamilyDevice`, `FamilyAttestation`, `FamilyVelocity`, `FamilyEconomic`, `FamilyBehavioral`, `FamilyContent`
- `Flag` struct: `UserID`, `Family`, `Kind`, `Weight` (1–100), `Evidence` (JSONB), `ObservedAt`
- `abuse_flags` is append-only; flags never enforce alone — purely advisory observations
- Wired emitters:
  - `DeviceEmitter.FlagHashBanned`: When a device hash is banned, every account observed on it gets a `FamilyDevice` flag with weight 40 (45 if reason contains "evasion")
  - `AttestationEmitter.FlagAttestation`: Converts onboarding attestation risk scores into `FamilyAttestation` flags (weight 8–45 depending on risk band and canvas ban)
  - `VelocityEmitter.FlagVelocity`: Registration burst detection — flags accounts with 3+ same-day registrations from same IP hash (weight 6–30)
  - `EconomicEmitter.FlagEconomic`: Earn-flow abuse (PoW burns, premature submits, dwell exploits) with weights 6–12
  - `BehavioralEmitter.FlagBehavioral`: Bot-like conversational cadence (weight 6–10)
  - `ContentEmitter.FlagContent`: Account-surface content hits (weight 15, or 30 for underage)

**Layer 2 — Scoring & cases** (`internal/enforcement`):
- Tunables: `CaseFloor = 60`, `MinFamilies = 2`, `FamilyCap = 40`, `WaveDelay = 4 days`, `FlagWindow = 14 days`, `MaxPerRun = 500`
- `ScoreAccount`: Applies per-family cap, sums weights. Pure/deterministic.
- `MeetsFloor`: `Total >= CaseFloor && len(FamilyTotals) >= MinFamilies`
- Nightly-style pass scores the 14-day flag window with a per-family cap (40) so no single family dominates
- A case opens at score >= 60 **and** >= 2 distinct families — structural rule: no single signal family, however strong, can schedule a wave
- `growRosters`: pulls linked accounts into open cases by resolving device/IP hashes. Anyone sharing a member's device hashes joins with a `FamilyDevice: 40` linkage score. This is how late-joining evaders get caught.
- Roster growth via `devices.LinkedAccounts`: accounts sharing a member's device/IP hashes join the case continuously until the wave fires

**Layer 3 — Wave executor** (`internal/enforcement/engine.go`):
- One open wave window at a time; fires 4 days (`PLATFORM_WAVE_DELAY_HOURS=96`) after opening
- `RunWavePass`: Finds due waves, iterates case members, executes bans
- **Observe mode**: Logs `would_suspend` instead of actually suspending
- **Enforce mode**: Calls `Ban()` (which is `suspendAccount`), logs `suspended`
- **Execution-time linked sweep**: Re-checks device hashes at execution time to catch accounts created between case-open and wave-fire
- `CompleteWave`: Closes wave, records banned count
- Every action writes an `enforcement_log` receipt (wave, user, action, reasons) — the GDPR Art. 22 record; bans auto-create appeal rows
- **Mode: `enforce`** (`PLATFORM_ENFORCEMENT_MODE` in `modules/platform.nix`) — wave suspensions execute. `observe` mode (identical code path, would-be bans logged) remains available as a config flip
- Immediate lane: minor-safety (underage self-report) suspends same-day, bypassing waves
- `MaxPerRun = 500` caps one execution pass

**Database schema (enforcement)** — migration `0027_enforcement.sql`:
- `abuse_flags` — Layer 1 observations (user_id, family, kind, weight, evidence JSONB, observed_at)
- `enforcement_cases` — case header (status: gathering|scheduled|executed|cancelled, score_peak)
- `enforcement_case_members` — roster (case_id, user_id, score_at_join, families[])
- `enforcement_waves` — wave windows (fires_at, status: open|executed|cancelled, banned_count)
- `enforcement_log` — Art. 22 receipts (wave_id, user_id, action, reasons JSONB)

### 8.6 The suspend function (kill switch)

**File:** `internal/api/moderation.go` (line 64–122)

`suspendAccount` is the core enforcement action:
1. Checks `SuspendDryRun` config (emergency kill-switch)
2. `SetSuspended(userID, true)` — flags account
3. `SetAttestation(userID, 100, true, ...)` — blocks earning
4. `DeleteSessionsForUser` — revokes all sessions
5. For each device hash: `BanDevice` + `RecordFlag` for every linked account
6. `BanIP` — blacklists IP hash
7. Files appeal receipt via `RecordAppealWithRef`
8. Writes review copy via `writeReviewCopy`

### 8.7 Appeals system

**File:** `internal/api/appeals.go`

- `handleAppeal`: Self-service filing
- `handleGrantAppeal`: Full reversal — unsuspend, unblock earning, unban devices/IPs, record verdict, mark review copies reversed, send email
- `handleDenyAppeal`: Records final denial, sends email
- `handleListReviewBans`: Reviewer queue
- `handleDeviceStatus`: Coarse device-inspection state for the client

### 8.8 Review store (human review copies)

**File:** `internal/review/review.go`

- Separate database (`platform_review`) for isolation
- `review_bans` table: snapshots of automated bans with full context (strikes, flags, device hashes, wave/case IDs, score, families, label, reason)
- Labels: `automatic_wave_ban`, `immediate_ban`, `quarantine_hold`
- Statuses: `open`, `upheld`, `reversed`
- `RecordWaveBan`: Append-only snapshot
- `UpdateReviewStatusByUser`: Verdict applies to all open copies for an account

### 8.9 Anti-account-selling detection

**Files:** `internal/quarantine/quarantine.go`, `internal/attest/attest.go`, `internal/devices/devices.go`, `internal/enforcement/engine.go`

There is no single "account selling detector." Instead, the system detects the **behavioral patterns** that account selling produces:

1. **Device fingerprinting** (`internal/attest/attest.go`): `StableHash` from hardware signals, `DeviceBuckets` for class comparison
2. **Quarantine inspection** (`internal/quarantine/quarantine.go`): `GraphBadFloor=2` — if 2+ flagged accounts share a device hash, it's flagged as "a sale or handoff." `deviceDelta` detects phone-account-on-VM shapes. Software renderers (SwiftShader/llvmpipe) = farm signature
3. **Device linkage** (`internal/devices/devices.go`): `LinkedAccounts` resolves all accounts sharing a device hash — the ban-evasion linkage surface
4. **Enforcement wave roster growth** (`internal/enforcement/engine.go`): `growRosters` pulls linked accounts into cases — anyone sharing a banned member's device hashes joins the roster. Execution-time sweep re-checks at wave fire time.
5. **Attestation scoring** (`internal/attest/attest.go`): `ScoreAttestation` from IP velocity, CPU anomaly, hardware contradiction, timing, canvas fingerprint matching, claim-abuse counters

**Policy/prohibition text** (`internal/api/policies.go`):
- ToS Section 3: "One person owns one Account: you may not share, sell, rent, or otherwise transfer your Account to another person."
- ToS Section 7: "You may not resell access, scrape the Service..."
- ToS Section 11: "Creating new accounts, using new devices or network positions, or applying other techniques to dodge an active enforcement action is itself a breach..."
- AUP Section 4: "no trading, selling, or transferring coins outside the Service"
- AUP Section 10: "One person owns one Account. Do not share credentials, sell or transfer your Account, register on behalf of someone else..."

### 8.10 Behavior pooling (WS9)

- Weekly de-identified aggregates fed into the community pool ledger
- K-anonymity: clusters below K=10 are dropped in Go before any write; the database can only ever hold pools that met it
- No user identity column — pooling is irreversible by construction

### 8.11 Enforcement system configuration

**File:** `internal/config/config.go`

| Config | Value | Purpose |
|---|---|---|
| `PLATFORM_ENFORCEMENT_MODE` | `enforce` | Wave bans execute (vs `observe` logging-only) |
| `PLATFORM_WAVE_DELAY_HOURS` | 96 | Days between case-open and wave-fire |
| `PLATFORM_SUSPEND_DRYRUN` | `false` | Emergency kill-switch for immediate lane |
| `PLATFORM_DEVICES_DB_URL` | always set | Empty disables device correlation |
| `PLATFORM_REVIEW_DB_URL` | always set | Empty disables review copies (suspensions still execute) |

**Background job wiring** (`cmd/platform/main.go`):
- `quarantine.Engine.Run` — hourly device inspection
- Enforcement engine: `RunScorePass` + `RunWavePass` at startup, then hourly
- `pooling.Run` — weekly behavior pooling
- `claimdetect.Run` — macro-pattern claim scoring
- `busConn.ConsumeAudit` — enforcement event audit tail
- `mail.Run` — appeal outcome delivery

### 8.12 Verification

6 engine tests (family cap, single-family can never pass, day-0/1/3 flagging → day-4 three-account sweep, observe logs instead of bans, execution sweep catches the late alt) + DB integration test (flag → case → wave → due → complete, second-open-wave refused). Full suite: 17 packages green. Deployed: first wave window opened 2026-10-08, fires 2026-10-12.

## 9. What Is NOT Built

*(Refreshed 2026-10-11 after §§13–20 shipped. Original gap table retained
below with status corrections; pointers lead to the sections that built
each item.)*

| Workstream | Status |
|---|---|
| **WS5 BYOK** | ✅ **Built** (§20): encrypted key storage, 50-coin/30-day unlock, full zero-log turns |
| **WS7 Metering** | ✅ **Built** (§20): `user_memory_bytes` incremental meter + usage endpoint; overage *pricing* still future |
| **Real adapters** | Payment and ads still mock; **geo is real** (§20: geoasn over the operator CSV, fail-open B) |
| **Dataset builds** (WS13) | ✅ **Built** (§25): lineage, consent-at-capture, moderation filter, exact dedupe, language ID; NER still absent |
| **Prefix-cache metrics** | Still unmeasured |
| **Public ingress** | ✅ **Built**: Tailscale Funnel + native TLS termination (§14 follow-up) |
| **Fine-tuned Laya** | ✅ **Built, shadow-served** (§18): decision sidecar live on :8093, log-only; relations.py still primary pending a fine-tuned checkpoint |
| **laya-age classifier** | ✅ **Enforcing** (§22, §28): v10 in production, fresh-pattern-hardened (84% adversarial recall @ 0 FP), 100% on clean+typo regressions |
| **Platform frontend** | ✅ **Built** (first-party client deployed via Funnel) |
| **Streak chaining** | Still +5 flat, once/day, no chain |
| **Theme / lorebook / memory pin** monetization (25/10/10 coins) | Still not implemented |
| **Message-level `observed_at`** | Per-conversation with a heuristic tiebreak |
| **Quiet hours granularity** | Static 60-turn cap × 4 during quiet — plan wanted dynamic 50–75 |
| **Account enumeration** | Status codes identical; residual body difference (token for new accounts only) is deliberate |

## 10. Testing Strategy

- **Go unit + DB-backed integration tests**: password hashing/salting, token randomness, HMAC verification, ad replay rejection, cross-user token theft, geo multiplier ordering. Tests create and drop scratch databases, reproducing production boot ordering
- **Python tests**: `test_relations.py` (canonical relation slots), `test_memory_integration.py` (ledger against a real database)
- **E2E scripts**: `e2e-dramatis.sh` (isolated mock DB) and `e2e-dramatis.mjs` (production with real inference), `phase-verify.sh` (access control, economy, checkpoints, CORS), `sidecar-coexistence.sh`, `anubis-check.sh`
- **188 checks green** against both isolated and production databases — assertions no longer depend on the mock backend

## 11. Suggested Next Ordering (from PLAN-V5-GAP.md)

1. ✅ WS8 consent fields (built this pass)
2. ✅ Memory Cards UI + L1 cap (built this pass)
3. ✅ WS13 feedback capture foundation (built this pass)
4. **WS7 metering** — `user_memory_bytes` and the overage formula with tests, before any real payment provider exists
5. **WS5 BYOK** last — needs a zero-log persistence path first, or the privacy claim is false

## 12. Key Design Principles (consistently applied)

1. **SQL-level invariants over Go checks**: coins never negative (CHECK + guarded UPDATE), one active fact per slot (partial unique index), single-use tokens (PK), claimed caps atomic in SQL
2. **Append-only ledgers**: `coin_ledger`, `account_strikes`, `engagement_events` — corrections are new compensating rows, never updates
3. **Fail-closed on compliance**: training store refuses to open without a pepper; `requireHash` mode disables the PoW fallback entirely; unknown consent versions rejected
4. **Concurrency safety via SQL**: `INSERT ... ON CONFLICT DO UPDATE ... WHERE` + `RowsAffected` as the real decision — never a check-then-write in Go
5. **Database separation**: accounts, devices, and training live in separate databases with separate roles and no cross-DB foreign keys — the join that identifies a person cannot be written
6. **Idempotent migrations**: every migration uses `IF NOT EXISTS`; the vector-width change in 0006 introspects catalog state to run exactly once
7. **Store-layer ownership checks**: `ConversationForUser`, `MessagesForUser` scope every read by user; `CreateConversation` checks character ownership in the store so no caller can skip it

---

## 13. Ledger hardening & macro-pattern isolation build

Shipped after the audit above: zero-trust coin authority, long-horizon
farming detection, auto-approved waves with human-review copies, and a
real appeal lifecycle. Dry-run is off on both lanes; enforce-day-one.

### Zero-trust ledger
- No route accepts a client coin amount (verified by audit); amounts
  re-derive from server config, packs, or session rows. Closed the two
  real gaps: coin purchases now refuse the mock payment adapter (mirrors
  the subscription gate; `GET /api/me/coin-packs` reports `enabled`
  only when a purchase can actually succeed), and `store.adjust`
  rejects non-positive credits.
- Checkpoint ledger `source` is an allowlist (`rewarded|linkvertise|
  mock`); client network strings no longer reach the audit trail.
- Verification internals concealed: generic earn/checkpoint/PoW
  rejections, attest responses without the score, PoW page without the
  pack amount, callback redirect without the payout in the URL.
- `handleEarn` enforces `CoinEarningBlocked` on every path, not just
  Linkvertise.

### Macro-pattern engine
- Migration 0028: `user_claim_telemetry` (every claim decision writes
  started/landed/challenged/completed/rejected/burned/expired with
  machine reason codes and salted IP hashes, never raw IPs), 90-day TTL
  with a real sweep job, plus the missing time indexes on
  `coin_ledger`, `linkvertise_sessions`, and `checkpoint_attempts`.
- `internal/claimdetect`: pure 90-day rigidity scoring (interval
  stddev + hour-of-day entropy, minimum 5 claims) plus an hourly
  background worker feeding the enforcement pipeline; burns and
  completions are now distinguishable in SQL.
- Rigid accounts hitting any redeem path get `422 ANOMALY_DETECTED`
  ("Our systems have detected anomalies with this transaction. Your
  reward has been placed under review.") with no coins moved.
- Extended collection improves every consumer: attestation gained
  server-computed burn/premature/fast-landing/referrer probes
  (monitored-only, never block-anchoring), new economic flag kinds,
  pooling gained claim/burn/fast-landing aggregates (K-anonymity
  intact), registration and attestation now emit their Layer 1 flags.
  Training eligibility stays abuse-blind by design.

### Auto waves + review copies + appeals
- Fourth database `platform_review` (provisioned like devices):
  append-only snapshots of every automated suspension (account detail,
  strikes, recent flags with aggregate score, device hashes), labeled
  `automatic_wave_ban` or `immediate_ban`, with open/upheld/reversed
  verdicts. Suspensions execute without it (fail-open) but lose the
  receipt.
- Migration 0029: reviewer role, appeal lifecycle
  (open/granted/denied with reviewer attribution), wave/case refs, one
  open appeal per account.
- Every suspension auto-files its appeal; grant reverses everything
  (unsuspend, earning unblock, device/IP unbans, compensating log
  rows); deny records the final decision. Reviewer-gated routes for
  grant/deny and the review queue.
- Suspended accounts can still log in to a token that opens exactly
  one door (`/api/me/appeals`); all other routes answer 403, on both
  the first-party API and the Stoat facade. Facade suspensions carry
  the same flags, receipts, and snapshots as first-party ones.

### Verification performed
- `go build`, `go vet`, full `go test ./...` green (including
  DB-backed store tests applying migrations 0028/0029).
- New unit tests: cron-vs-human cadence, claim-probe repetition and
  non-anchoring, economic flag kinds, ledger-source allowlist.
- Live scratch-server verification: purchase refused with mock (503),
  earn blocked/unblocked cycle, attest without score, suspend → 403 →
  login with suspended flag → appeal filed/listed → reviewer grant
  reverses → deny path → non-reviewer 403 → receipts in
  `enforcement_log` and `user_claim_telemetry`.
- `nix eval` confirms the review unit, review DSN, `SUSPEND_DRYRUN=0`,
  and `ENFORCEMENT_MODE=enforce`.
- Known pre-existing issue (not a regression): the isolated e2e
  driver calls the Stoat register without `age_verified`/`tos_accepted`
  and fails at the age gate before reaching any changed code.

---

## 14. Secondary-device access gate & async cluster inspection build

Marketplace / proxy-farming handoff defense: rich accounts logging in
from unseen hardware on new subnets quarantine for inspection instead
of signing straight in. Enforce-day-one, both login doors.

### Corrections to the original spec (verified against code)
- Sessions are **opaque**, not JWT: quarantine is server-side state
  (`device_quarantine` keyed by session token hash), no token format
  change. Migration is **0030** (not 0029), user ids **UUID** (not
  BIGINT). No `ban_status`/`flag_type` columns were added: failed
  inspections emit `abuse_flags` into the existing wave pipeline.
- No queue infra was added (none exists anywhere): the worker is a
  poll-the-DB ticker loop like pooling, claimdetect, and enforcement.
- JA3/JA4, ASN data, and geo-velocity do not exist (TLS terminates at
  the edge; geo returns country/tier only). Tier 1 ships on existing
  signals (GPU-bucket handoff delta, claim-burn history, risk band);
  Tier 2 ships as count/velocity heuristics; Tier 3
  (`LinkedAccounts`) existed already. ASN/geo providers are a
  separately-scoped phase.

### What was built
- **Login-time collection** (both doors): optional device payload,
  server-side peer IP, user agent, daily-salted IP hash, and a new
  monthly-salted `/24` (`IPv6 /64`) subnet hash. Raw addresses never
  persisted.
- **Pure ingress decision** (`internal/ingress`, fully unit-tested):
  over 3 devices rejects first; under 15 coins allows; blind (devices
  DB down) quarantines rich accounts and allows poor ones; unseen
  device + new subnet quarantines, known territory allows.
- **Quarantine sessions**: restricted opaque tokens answering 202
  `PENDING_AUTHORIZATION`; `authed()` and facade `sessionUser` deny
  everything except the status and appeal doors while a `pending` row
  exists. `GET /api/me/device-status` is the poll target (held reads
  `pending` — no detection cue). Pre-existing sessions stay valid.
- **Inspection worker** (`internal/quarantine`, hourly): Tier 1
  GPU-handoff delta against known-device profiles (+ new `gpu` bucket
  in attestation fingerprints), Tier 2 subnet-funnel velocity and
  burn/premature/fast-landing history, Tier 3 exact-match graph with
  flagged-or-suspended counting (pure crowding never fails — a campus
  hash must not ban libraries). Pass releases and registers the
  device (subnet history survives release, so territory is learned);
  fail writes `quarantine_hold` (weight 25, needs a second family for
  a wave) and a held row. Full roster at release converts to hold.
  Review label `quarantine_hold` reserved for escalations.

### Verification performed
- `go build`, `go vet`, full `go test ./...` green (DB-backed store
  tests apply migration 0030; new quarantine lifecycle + velocity
  tests pass).
- New unit tests: ingress decision matrix (7 cases), subnet
  grouping/monthly rotation, verdict rules (single weak signals never
  hold), handoff-delta cases including unknown-abstains.
- Live scratch-server run: poor login 200; rich unseen login 202 with
  pending status and 403s on `/api/me` and completions; worker restart
  released the clean row (status clear, 200s); an 8-account same-subnet
  funnel all held with `subnet_funnel` evidence and 8
  `quarantine_hold` flags; no premature wave cases (25 < 60 floor,
  single family — `MinFamilies` working); held accounts still read
  `pending`.

### Follow-up build: TLS fingerprints, ASN velocity, Redis + RabbitMQ
- **TLS JA3/JA4** (`internal/tlsfp`, stdlib-only): manual ClientHello
  parse (GREASE stripped), JA3 + anonymized JA4_a (SNI presence only,
  never the hostname), peeking listener that leaves plaintext
  byte-identical, optional native TLS termination (`PLATFORM_TLS_*
  `, off by default — fingerprints behind an edge proxy describe the
  proxy). Captured into quarantine rows at login; novelty feeds Tier 1
  as corroboration only.
- **ASN/geo-velocity** (`internal/geoasn`, stdlib-only): operator CSV
  (`cidr,asn,org,country,lat,lon,datacenter,proxy`), longest-prefix
  lookup, haversine + impossible-travel rule (>500km at >1200km/h;
  zeroes and clock skew abstain). Coordinates attach to quarantine
  rows; the worker diffs against the last verified location.
- **Redis + RabbitMQ** (`internal/bus`, vendored go-redis +
  amqp091-go): Redis Streams carry inspection wake-ups (ephemeral,
  advisory — the hourly DB sweep is the backstop); RabbitMQ topic
  exchange carries enforcement notifications (holds, releases, waves,
  verdicts) to a durable audit tail. Both optional and fail-open;
  nix services run loopback-only.
- **Live proof**: real TLS handshake fingerprinted end-to-end into a
  quarantine row; Redis enqueue→drain and RabbitMQ publish→audit-tail
  verified against live brokers; SF→Berlin teleport with burn history
  held with `geo_impossible_travel` + published event.
- **Two bugs found live, both fixed with tests**: (1) `Block: 0` on a
  stream read means block *forever* — the worker hung on its first
  empty drain; replaced group-reads with non-blocking range polls.
  (2) JA4 novelty counted the inspected row itself, so nothing was
  ever novel — the check now excludes the row under inspection
  (`TestSeenJA4ExcludesSelf`).

### Secure-by-default follow-up
- **TLS termination on by default**: `platform-tls-init` generates a
  self-signed pair into service-owned `/var/lib/platform/tls` on first
  activation (never overwritten, never in the Nix store), and the
  options default to it. The single port serves both protocols —
  verified live that plaintext health checks and TLS logins (with JA4
  capture into the quarantine row) work side by side, so loopback
  clients, e2e scripts, and the tailnet funnel break nothing. Set
  either path to null for plaintext-only.
- **ASN data honesty**: no range data is fabricated — shipping stale
  ASN tables would produce wrong velocity verdicts. Instead the
  service logs a loud startup warning when Tier 2 is blind, and
  `scripts/geolite2-to-csv.py` converts GeoLite2 exports to the loader
  format (verified on synthetic inputs). Already-on-by-default,
  unchanged: quarantine gate (no flag exists), Redis/RabbitMQ services +
  URLs, `SUSPEND_DRYRUN=0`, `ENFORCEMENT_MODE=enforce`.

---

## 15. Appeal UI + mailer build

Promise gaps closed: appeal outcomes now reach the owner in-app *and*
by verified email, and the e2e harness runs again.

### E2E driver fix (pre-existing drift)
- The driver called Stoat register without `age_verified`/
  `tos_accepted` and died at the age gate before any appeal code.
  Two-payload fix; full run now reports **ALL E2E CHECKS PASSED**
  with zero regressions from this build's changes.

### Email verification (migration 0033)
- `users.email_verified_at` + hash-only `email_verify_tokens`
  (single-use via delete-on-verify, 24h TTL, newest-request-wins).
- `POST /api/me/email/verify-request` (authed; already-verified gets
  a plain status, never a new token or the token itself) and verify via
  `POST /api/auth/email/verify` (JSON, no log leakage) plus a GET link
  that redirects app-side like the Linkvertise callback pattern.
- Unknown, expired, and spent tokens share one 404 — no live-token
  oracle. `/api/me` now carries `email_verified_at` for UI badges.

### Mail outbox + SMTP sender (migration 0034)
- `mail_outbox` (queued/retry/sent/failed, backoff, operator-visible
  errors), rendered-once bodies, `internal/mail` worker on a 30s poll
  loop. stdlib `net/smtp` only — no new dependency, no re-vendoring.
- STARTTLS when offered, direct TLS on 465, PLAIN auth never in
  cleartext. Empty host disables everything; verdicts never depend on
  delivery.
- Config + Nix options follow the secret-file pattern
  (`PLATFORM_SMTP_PASS_FILE`); `nix eval` confirms the env block.
- Templates: grant lists exactly what reverses; deny states finality +
  the §25 pointer; both carry the human reason, neither names the
  reviewer. Policy §10 now promises the *verified* address.

### Appeal binding
- Grant/deny handlers queue the notice after the verdict commits;
  unverified addresses log an explicit skip (never silent, never sent).
  Bus `appeal.granted`/`appeal.denied` events were already published.

### Client (deployed Solid app only)
- `src/interface/appeals.ts` (file/list/verify/queue/verdict calls),
  standalone `/appeal` page (first-party login → file/list, token kept
  out of shared client state), `/review` reviewer queue (snapshot
  detail, reason-required grant/deny), settings Appeals entry, FlowLogin
  `AccountSuspended` → `/appeal` redirect, email verification section
  with verified badge.
- `tsc --noEmit` clean, 4 new vitest cases green, lingui
  extract+compile clean (no message-ID fallback).

### Verification performed
- `go build/vet/test ./...` green incl. DB-backed token single-use,
  expiry/unknown indistinguishability, supersede-on-re-request, and
  outbox queued→retry/backoff→failed→sent transitions.
- Fake in-test SMTP sink proves the wire protocol (envelope, headers,
  plain-text body) without any external relay.
- Live scratch-server: request→queued, wrong-token 404,
  correct-token 200, replay 404, `/api/me` badge stamped, suspend →
  appeal → reviewer grant → `appeal_granted` queued to the verified
  address while the worker idled correctly with no relay configured.

---

## 16. Linkage-floor enforcement fix + measured mock error rate

Two reported concerns, both confirmed against code, both fixed and measured.

### Bug A (confirmed): roster membership alone banned
- `growRosters` joined linked accounts with a synthetic `Score{device:40}`
  and no floor check; `RunWavePass` never re-scored — membership was
  sufficient for `Ban`, and the execution sweep skipped even membership.
  The *"execution review"* comment described code that didn't exist, and
  `TestExecutionSweepCatchesLateAlt` enshrined banning a zero-flag
  account. Found while building: linkage growth was additionally dead
  in production (`upsertCase` attached immediately, so `growRosters`
  only ever saw an empty gathering set) — fixed by restoring the
  gather-then-arm lifecycle (attach after growth, per pass).
- Fix: linkage writes a real `linkage_sweep` device flag (weight 40,
  matching `hash_banned`; deduped per pass so hourly runs can't stack
  weight), membership rows carry honestly-computed scores, and
  `RunWavePass` re-scores every roster member's own window flags:
  below floor → spared (receipt `spared_floor` with score/families/
  streak), never banned — in enforce *and* observe mode.
- Spare tracking (migration 0035, `spared_count` per membership): 3rd
  consecutive spare with active linkage escalates to a corroborating
  `persistent_linkage` flag (weight 20, still needs a second family).
  Every wave closes with a `wave_report` receipt (roster/banned/spared)
  — the standing FP metric.

### Bug B (confirmed, fixed same pass): MaxPerRun tail-drop
- `CompleteWave` marked **all** scheduled cases executed even when the
  500-cap left a tail unvisited — unbanned, unrescheduled, silently
  dropped. Now scoped: only fully-visited cases close; leftovers stay
  scheduled and ride the next due wave (proven converging by the sim).

### Adjacent find, fixed: already-suspended re-bans
- Repeat waves re-suspended dead accounts (duplicate review snapshots
  burying the reviewer queue). Fire loop now skips suspended members
  with an `already_suspended` receipt (one batched lookup per wave).

### Mock error rate (1000 mixed, pure-Go + live Postgres)
- Cohorts: 700 clean, 99 campus-lab on one banned machine's hash (real
  identical `StableHash` — fleet collision pinned by test), 50 VPN,
  25 unlinked commuters, 10 lone-40, 10 subfloor, 25 linked commuters
  (contested), 100 farm + boss + late alt.
- Result: **FP==0** on all innocent cohorts (495 `spared_floor`
  receipts), **TP==100%** farm + late-alt coverage, contested
  40+12+8 cohort banned 25/25 and **reported separately** (the bar as
  written, left for review rather than pre-judged). No duplicate bans;
  5/5 wave reports exact.
- Production-shaped proof: engine against real main + devices stores
  (farm boss/member banned, campus pair spared, receipts in real
  tables), plus a live binary wave on scratch Postgres (seeded farm +
  campus, two restarts): boss+m1 suspended, c1/c2 live, 2 auto-filed
  appeals, `linked_sweep`/`spared_floor`/`suspended`/`wave_report`
  all present.
- DB-backed seconds: 600-member carry-over stays scheduled,
  `LinkedAccounts` 500-row truncation pinned (full pages are
  truncated, never complete), spare-streak and non-member-bump
  semantics covered. Full `go test ./...` green, e2e suite green.

### Remaining (unchanged)
Appeal-outcome emails (no mailer), ASN/geo providers (heuristics
stand in), dataset builds, BYOK zero-log path, WS7 metering, real
adapters. Dead emitter kinds with zero callers
(`reward_ratio_outlier`, `fast_landing_repeated`,
`budget_velocity_outlier`, `checkpoint_retry_abuse`, behavioral/
content emitters) are noted for removal, not removed here.

---

## 17. Realistic error-rate pass (answering the critique)

Four objections were raised against the mock rating; each is answered
with code, not prose.

### 1. The contested 25/25 is now a pinned spare, not an open question
- New rule: device points that came **only** from linkage association
  (`linkage_sweep`/`persistent_linkage` kinds) face a tightened bar --
  70+ across two families, or 60+ across three (breadth over depth).
  Ban-observed device points (`hash_banned` etc.) keep 60/2-family.
  Pure-function change (`DeviceProvenance` + `MeetsTightenedFloor`),
  applied identically at score time and fire time; no schema needed.
- The contested cohort (40+12+8, two families) now asserts **spared**;
  if it ever bans again, the test name says the bar regressed.
- Farm shapes still clear it and the suite proves it three ways:
  classic (linkage + earn + mass-registration velocity = 72/3fam),
  VDI-farm (linkage + velocity + earn + burn), diversified (no shared
  hash at all: earn + velocity + attestation + burn = 65/3fam).

### 2. Correlated innocents replace the easy campus cohort
- New cohorts: VDI-lab (shared hash **and** same-day velocity, 52/2fam
  → spared), secondhand-phone buyers (banned hash + risk_band 8 → 48,
  spared), Tor-shaped exit-sharers (uniform hash + light velocity →
  spared), Linux-no-GPU 8-core boxes (contradiction fires, zero
  corroboration → spared). Result: **FP==0** across ~760 innocents
  including every correlated shape, TP==100% across all farm shapes.
- Calibration honesty, stated in the test header: production N is
  tiny (121 users, 8 attestations, 198 engagement rows, 23 LV
  sessions), so cohort *rates* follow the few real distributions
  available while lab/cadence shapes stay labeled synthetics. The
  devices DB is unreadable cross-role by design, so GPU-bucket
  distribution is measurable only from a review seat -- noted, not
  faked.

### 3. Mesa-DRI-Intel fixed + software-rendering battery
- `hardwareContradiction` gave hardware-vendor tokens precedence over
  software keywords: real Intel HW GL via Mesa no longer scores as a
  farm VM (bucket order already agreed). Pure llvmpipe/SwiftShader on
  8+ cores still fires -- but alone, never even monitors. Tests pin:
  Mesa-DRI-Intel scores 0, farbled privacy renderers pass, legit
  Linux-no-GPU without corroboration allows.

### 4. The standing metric is now a true wrong-ban metric
- `suspended` rows carry `{score,families,case}`; appeal
  grant/deny rows carry the wave as a real FK; `case_id` threads
  `Ban→suspendAccount→RecordAppealWithRef`; new
  `idx_review_bans_wave`. Per-wave granted÷suspended, broken down by
  score shape, is now a GROUP BY -- query documented below.
- Wrong-ban metric queries (main DB; review side needs its own
  connection by design):
  `account_appeals(status='granted', wave_id=X)` ÷
  `enforcement_log(action='suspended', wave_id=X)`, shape via
  `enforcement_case_members(score_at_join, families)`;
  `review_bans(status='reversed', wave_id, label='automatic_wave_ban')`
  for the cross-check.
- Spare-side telemetry stays (`spared_floor`, 3rd-streak
  `persistent_linkage` escalation which still needs a second family),
  but nobody claims spares equal correctness anymore.

### Verification performed
- Full `go test ./...` green (incl. rewritten 1000-mixed sim at
  ~0.05s, DB-backed carry-over/truncation/streak tests, engine vs
  real main+devices stores).
- Live binary wave on scratch Postgres with separate devices DB:
  farm boss+member suspended, campus pair live, 2 auto-filed appeals,
  `linked_sweep`/`spared_floor`/`suspended`/`wave_report` all present.
- E2E suite green after every change in this pass.

---

## 18. Profiling engine, Laya shadow mode, classify sidecar, age assurance

Shipped 2026-10-10: longitudinal per-account profiling (the flat-14d-flag
gap), Laya re-enabled in log-only shadow mode for the memory engine, a
fourth llama.cpp sidecar (`:8094`) feeding in-process classifier heads on
VRAM, same-author corroboration for the relinking engine, and Meta-style
multi-signal age assurance with restrict-first response. All detection
stays corroboration-gated: no new suspension path was added.

### Laya shadow mode (memory engine, `configuration.nix`)
- `myInference.sidecar.decision.enable = true`. Laya is a *relation*
  classifier (predicate→slot), not an age or relink classifier: it serves
  the memory engine only.
- New Go client `internal/retrieval/decision.go` (`PLATFORM_DECISION_URL`,
  default `http://127.0.0.1:8093`): POSTs `{state, questions.q{choice}}`
  per `server-decision.cpp`, tolerates both `{"answers":{...}}` and bare-map
  envelopes. Verified live: `lives in → location @ 0.97`, `moved to →
  location @ 0.56` (low confidence — the known location weakness persists,
  which is why it stays shadow).
- The memory worker (`MEM_DECISION_URL`) queries Laya *after*
  `relations.py` assigns a slot and writes both answers to the new
  `relation_shadow` table (migration 0036). `relations.py` remains the
  only writer. The shadow log is the eval set a fine-tuned
  predicate→slot checkpoint must beat before any promotion.

### Classify sidecar `:8094` (new VRAM resident)
- New `myInference.sidecar.classify` option block in
  `modules/inference.nix` (port 8094, `--embedding --pooling last`,
  same v0.5.0 build as 8090/8091). Default model = the recall embedder
  (already cached: enabling added a resident, not a download; vectors
  stay comparable with `memory_embeddings`). Override
  `myInference.sidecar.classify.model` for a fine-tuned checkpoint with
  no unit changes.
- Backend `PLATFORM_CLASSIFY_URL` (`config.go`); new
  `Embedder.EmbedVectors` returns raw `[][]float32` for in-process heads
  (pgvector strings are storage, not arithmetic).
- Live: `:8094/v1/embeddings` serving; VRAM fits Laya (~450MB) + classify
  (~700MB) beside embed/rerank and an 8B chat model.

### Profiling engine (`internal/profile/`, migration 0036)
- `account_profiles` table: per-account JSONB feature vector with
  timestamps (a baseline, not a flag window). Player text only
  (`role=user` rows via `UserChatSample`, 500-char caps); character
  prose is never profiled, which structurally excludes roleplay FPs.
- Rung-0 heuristic heads (`HeadsVersion = "rung0-v1"`): school-life
  lexicon, birthday claims, night-session ratio, compressed register
  (short + low-diversity + punctuated, capped without company),
  machine cadence (median gap <20s over 20+ turns), copy-paste rate.
  Thin histories (<5 messages) abstain.
- Hourly worker (wired in `main.go` beside claimdetect, fail-open):
  profiles up to 200 chatters/pass, emits the first real
  `behavioral` flags (the dormant `BehavioralEmitter`'s first caller),
  runs age + author passes. First live pass: 44 profiled, 0 flagged.
- `author_similarity` table caches pairwise same-author cosines
  (canonical `a<b` order, 30-day TTL).

### Relinking integration (same-author signal)
- `AuthorshipEmitter`: `same_author:<other>` into the *device* family
  (25/15/8 at sim ≥0.90/0.80/0.70) — corroboration for `LinkedAccounts`
  joins, never a sole basis; `author_handoff` (15) when a long-lived
  account's recent voice diverges from its own history (sale/handoff
  shape). Crowding guard: link sets >8 accounts abstain (library hash
  must not convict).
- Model-backed heads degrade to heuristic-only when the sidecar is
  unreachable; cached scores serve until TTL.

### Age assurance (the age thing; Meta-style, adapted)
- New `age` signal family (7th family; scoring is family-generic so
  caps/floors apply unchanged; still needs a second family for a wave).
- `AgeEmitter` (25/15/8 at score ≥85/65/45) fed by: surface
  self-reports (score 85, tripwired in `checkAgeSelfReport` alongside
  the existing strike lane), text minor-markers + behavioral patterns
  from the profiler (user messages only).
- Restrict-first lifecycle in the worker: score ≥65 → coin earning
  blocked (reversible; sessions/content/appeals untouched) + age flag;
  14 clean days below 45 → auto-release + unblock (self-appeal +
  behavior, no ID collection). Suspension is never decided here.
- Conflicting-signal rule: register/style channels cap at noise level
  without markers or birthday hits, so a night-shift adult texting
  "lol ok!!" cannot restrict alone.

### Verification performed
- `go build`, `go vet`, full `go test ./...` green (new: 8 profile
  tests incl. roleplay-adversarial adult/teen cases, 4 decision-client
  tests against stub servers, age/authorship emitter band tests).
- `worker.py` parses; shadow criteria resolve (`lives in→location`,
  `dating→partner_of`).
- `nixos-rebuild switch` clean; all four sidecars `/health → ok`;
  live `/v1/systemone` shape matches the Go client; migration 0036
  tables present (`relation_shadow`, `account_profiles`,
  `author_similarity`); platform log shows profiler pass + bus
  `redis:true, rabbitmq:true`, no errors.

---

## 19. Escalated underage hold (18+ enforcement)

Shipped 2026-10-10: suspected-minor handling went from earning-freeze
to a full hold regime — no coins, no new bots, a red account banner, a
heavy monitoring roster, human verdicts, and a reviewer clock that bans
untouched holds. No new suspension path: bans travel the existing
kill switch with its appeals.

### Hold state (migration 0037)
- `users.age_hold` + `age_hold_since` (partial index on held rows);
  `age_watchlist(user_id, reason, level, since)` roster table.
- `SetAgeHold`: placing sets hold + timestamp + earning freeze;
  clearing restores the attestation-consistent earning bit
  (`risk_score >= 60`), so a held-then-released new account does not
  escape its onboarding block.
- Read path: `age_hold`/`age_hold_since` added to the shared
  `userColumns`/`scanUser` (the join-safe pattern — no COALESCE in the
  list) and to `domain.User` JSON.

### Harsher gates
- `POST /api/characters/import` refuses held accounts (403 `age_hold`):
  the only bot-creation path, verified as such. Earn paths already
  check the earning bit the hold sets. Chat, conversations, memory,
  login, and appeals stay open — the monitor needs behavior.
- `GET /api/me` now returns `age_hold`/`age_hold_since` (the banner
  source; the client already polls it).

### Red banner (frontend)
- New `AgeHoldBanner` mounted at the top of `AppRoot`, above the
  titlebar: full-width red strip (`#b3261e`, white text, `role=alert`),
  non-dismissible, polling `/api/me` every 60s so release reflects
  without reload. Fails silent on error (no wolf-crying on blips).
  `Me` type extended; `tsc` clean; deployed bundle verified to contain
  the copy; site 200.

### Heavy monitor
- `watchPass` every profiler hour over the roster: 200-message/60-day
  samples (4x/2x normal), re-score with a lower evidence bar
  (`watchlist_minor_pattern` at 45 — case-building, still
  2-family-gated), author-drift handoff checks, and new-hardware
  alerts (live device hashes vs the profile's known set; a held
  account on fresh hardware flags `watchlist_new_device`).
- Every hold writes an `age_hold` review copy at placement
  (`RecordAgeHoldReview`: strikes, 90d flags + aggregate score,
  device hashes) plus an `age_hold_placed` enforcement-log row.

### Verdicts + clock
- `POST /api/review/holds/{id}/release` (clear hold, drop roster row,
  log, copies reversed) and `.../ban` (roster drop + full
  `suspendAccount` with auto-filed appeal + copies upheld). Same
  reviewer gate as appeal verdicts; queue lists `age_hold` copies.
- SLA clock (`PLATFORM_AGE_HOLD_SLA_HOURS=168`): untouched holds go
  `age_hold_expired` → suspension, appealable normally. Nil-Ban
  disables the hammer (log-only).
- Existing 14-day clean auto-release retained as the parallel path.

### Policy + version
- ToS §2 and Privacy §38 now describe holds, heavier monitoring,
  verdicts, and the 7-day clock. Version bumped 2026.4 → 2026.5
  (store const, all three headers, §41 changelog, export reference,
  signup-stamp test).

### Verification performed
- New tests: hold lifecycle + shadow/author round-trips (DB),
  import-gate refusal/passthrough (handler), all green; full
  `go test -count=1` green across touched packages.
- `nixos-rebuild switch` clean; `/healthz` ok; migration 0037 columns
  present; profiler passes running with zero errors; frontend
  deployed (build + secret scan + atomic install, `webapp 200`).

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 20. Shadow laya-age + BYOK + memory metering + real geo gating

Shipped 2026-10-11, four workstreams, all verified live. Full suite
green; `nixos-rebuild switch` clean; zero platform errors since boot.

### WS-A — Shadow-mode laya-age (log-only)
- `scripts/age/serve_age.py` + `modules/age-serve.nix`: Python service
  on loopback :8095 loading the fine-tuned checkpoint via
  `laya.load` (CUDA, safetensors — decision heads have no GGUF
  conversion). `laya==0.4.2` pinned; gcc-runtime LD_LIBRARY_PATH fix
  baked into the unit. NOT on any chat-critical path.
- Go: `retrieval.AgeClassifier` (`PLATFORM_AGECLASS_URL`) +
  `profile/shadow.go` (fixed question set v1, measured thresholds:
  minor cut 0.50 from the 1k eval, safe 0.80).
- Profiler `shadowPass`: ≤50 recent chatters/pass, results to
  `age_shadow_verdicts` (migration 0038, one row per account per
  day). **No-enforcement guarantee is structural**: the shadow writer
  has no `flags.Emitter` handle — no row can become a flag, case, or
  suspension.
- Live: 19 accounts shadow-classified per pass, all HOLD on real
  traffic (correct — real chat is low-signal; the policy abstains).
- Migration 0041: `age_shadow_labels` view joins verdicts with main-DB
  outcomes (age_hold/suspended/earning) + an agreement column.
  Reviewer verdicts join app-side (review DB is a separate database —
  the first 0041 draft tried a cross-DB join and crashed boot; fixed
  before any damage). Dossier query ready for the monthly review.
- Promotion gates unchanged (declared in the plan): live false-ban 0
  over ≥200 confirmed adults, measured minor recall, ECE on 400+ live
  calibration, thresholds re-fit. No silent graduation.

### WS-B — BYOK (50 coins / 30 days, full zero-log)
- Migration 0039: `user_provider_keys` (XChaCha20-Poly1305 at rest,
  server-secret keyed, random nonce per write) + `byok_entitlements`.
- Routes: `GET/PUT/DELETE /api/me/provider-key` (write-only — GET
  reports presence + endpoint, never the key; PUT validates by
  pinging the user's endpoint first, https-or-loopback only) and
  `POST /api/me/byok/unlock` (atomic 50-coin debit, guarded UPDATE,
  ledger row source=`byok_month`, 30-day window, repay extends).
- Completions: per-request adapter (`oai.New(endpoint, key)` via
  `buildUserModel`); zero-log switch through `completeSyncWith`/
  `streamCompletionWith` — BYOK turns persist NO messages, run NO
  memory recall, and emit `platform.byok: true`. Gate still counts
  the turn; the coin ledger still audits the unlock.
- Tests: crypto round-trip (plaintext never in the stored blob),
  entitlement cycle (refuse-broke → grant → debit=0 balance → repay
  extends), endpoint scheme refusal, nil-store fail-open, response
  shape never carries a key field.

### WS-C — Memory metering
- Migration 0040: `user_memory_bytes` + SQL-owned math
  (`memory_card_bytes(content, has_vector)` = pg_column_size + 4096
  embedding allowance; `bump_memory_bytes` incremental upsert).
- Worker: `store_embeddings` meters new embedding rows (RETURNING
  xmax=0 detects insert vs update). Go: `DeleteMemoryCard` releases
  bytes (embed-presence aware); `GET /api/me/memory-usage` reads the
  meter. Fail-open: metering never fails a delete or an embed.
- Tests: zero on fresh account, positive after embed, released on
  delete. (Content is TEXT — the first function draft typed it JSONB
  and the store test caught it.)

### WS-D — Real geo gating
- `geoasn.TierFor` + `Geo` adapters.GeoPort over the SAME operator
  CSV quarantine already uses. Precedence: country hint (store
  country) wins; IP lookup serves new accounts; unmapped/private/
  loopback/absent-table fail open to tier B — never A (unpriceable
  traffic must not draw the top payout, but must not be punished for
  table gaps either). `PLATFORM_ADAPTER_GEO=geoasn` now live.
- Compat register stops hardcoding tier B: the facade resolves the
  peer IP through the same table (parity with the first-party door).
- Tests: band parity with the mock pinned, nil-table fail-open,
  hint-wins semantics.

### Known-live notes
- `asn data missing` warning persists: no GeoLite2 CSV is loaded
  yet, so geoasn lookups fail open to B and quarantine Tier-2 stays
  blind. Operator path unchanged: `scripts/geolite2-to-csv.py` then
  set `PLATFORM_GEOASN_CSV`.
- BYOK pricing/product pinned by test; provider surface is one
  OpenAI-compatible slot (endpoint + key), per the confirmed scope.

---

## 21. Anti-abuse reference: the Linkvertise earn system (detailed) + the full stack map

Written 2026-10-11 from a fresh read of the live tree (all values
verified with file:line refs). §3.5 sketched the flow; this section is
the complete reference.

### 21.1 What the system defends

`pack_5`: completing one sponsor link pays **5 coins** — the only
self-serve coin faucet. Every guard below exists because that faucet
is what farming scripts target: skip the ad, fake the visit, or script
the proof, and coins mint without human attention.

### 21.2 The flow (verified)

```
POST /api/me/coins/linkvertise/start      (authed, throttled)
  |- earning gate: CoinEarningBlocked -> 403
  |- geo gate: tier resolved from PEER IP (never client-supplied)
  |- session created: 16-byte token, TTL 10 min, HttpOnly cookie
  |    rate caps: 3/hour + 10/day per user; old live sessions
  |    invalidated (no stacking)
  '- redirect: {BaseURL}/{LVLinkID}?session={token}&user_id={uid}
       identifiers only - no secret in the query string
GET /api/linkvertise/callback             (public - the heart)
  |- session from ?session= or lv_session cookie fallback
  |- LV S2S verification when ?hash= present + API key configured:
  |    POST publisher.linkvertise.com/api/v1/anti_bypassing
  |    ?token={key}&hash={hash} -> literal TRUE/FALSE (64-byte cap)
  |    fail-closed on anything else
  |- claimAnomalyHold -> generic landing, no coins, telemetry rejected
  |- on valid hash: credit -> redirect /?lv_success=1 (no payout in URL)
  |- else, in order: strict-mode reject -> referrer screen
  |    (empty passes; present must be link-target.net /
  |     linkvertise.com or subdomains -> reject:bad_referrer)
  |    -> MarkLVLanded (set-once clock) -> adaptive PoW challenge
  |    -> telemetry landed (reason flag:fast_landing when <15s)
  '- challenge page (200 text/html, escaped, validator-hardened)
POST /api/linkvertise/complete            (throttled, public)
  |- earn gate + anomaly hold
  '- VerifyProof: dwell + PoW -> creditLVReward
       payout = 5 coins exact, multiplier 1.0 (deliberate: no geo
       multiplier on LV - the checkpoint path DOES apply geo)
       guarded by atomic single-use CompleteLVSession
       (completed_at IS NULL AND expires_at > now())
GET  /api/linkvertise{,/}                  validator aliases: plain 200
HEAD                                       auto-served by Go 1.22 mux
```

**Validator hardening**: every non-credit outcome renders the landing
page as `200 OK, text/html; charset=utf-8` with an escaped message —
no redirects, no error statuses — because Linkvertise's destination
validators fetch the bare target and a 302/404 fails the link.

### 21.3 Tunables (all env-tunable, all verified)

| Knob | Default | Meaning |
|---|---|---|
| `PLATFORM_LV_ENABLED` | false | routes registered only when on |
| `PLATFORM_LV_MIN_DWELL` | 30s | session-age dwell before credit |
| `PLATFORM_LV_LAND_DWELL` | 20s | landing-age dwell (−5s skew grace) |
| `PLATFORM_LV_POW_BITS` | 21 (~1–2s CPU) | normal PoW difficulty |
| `PLATFORM_LV_POW_BITS_FAST` | 24 (~16–60s CPU) | suspicious-landing difficulty |
| `PLATFORM_LV_FAST_LANDING_SECS` | 15s | landed-created below this = fast |
| `PLATFORM_LV_POW_ATTEMPTS` | 10 | wrong-proof budget |
| `PLATFORM_LV_SESSION_TTL_MIN` | 10 | session lifetime |
| `PLATFORM_LV_RATE_HOUR/DAY` | 3 / 10 | per-user session quotas |
| `PLATFORM_LV_REQUIRE_HASH` | false | strict mode: disables PoW fallback (fail-closed) |
| `PLATFORM_LV_BASE_URL` | link-target.net (nix) | redirect target |
| `PLATFORM_LV_VERIFY_URL` | publisher.linkvertise.com/…/anti_bypassing | S2S endpoint |
| pack_5 | 5 coins, minAds 1, link 9959415/hIU8NBYlLqCq | the pack |

Nix (`modules/platform.nix`): secret auto-generated by
`platform-lv-secret-init` (`/etc/secrets`, 0440), all knobs mapped
through `PLATFORM_LV_*` (lines ~939-959).

### 21.4 Adaptive PoW — the escalation ladder

`powBitsForLanding`: landing age < 15s (the adblock instant-pass
signature) → 24 bits; monitored accounts (attestation risk 35–59)
always get fast bits; hard cap 26 bits regardless. Difficulty is
stored per-session at issuance and reloads can never downgrade it
(COALESCE guard in `SetLVPowChallenge`). Proof = SHA-256(nonce ||
counter BE) needs N leading zero bits.

### 21.5 Single-strike burns (dead = dead)

`burnSession` = telemetry `burned` row + economic flag + session
completed. Burn conditions:

| Reason | Trigger | Flag weight |
|---|---|---|
| `burn:forged_hash` | LV S2S says FALSE | dwell_exploit 10 |
| `burn:premature` | complete before landing dwell (−5s grace) | premature_submit 6 |
| `burn:no_landing` | complete with no landed clock | premature_submit 6 |
| `burn:no_challenge` | complete with no nonce | pow_session_burned 8 |
| `burn:bad_proof` | ONE wrong counter (after bumping attempts) | pow_session_burned 8 |

**The exception that proves the rule**: exhausting 10 attempts does
NOT burn — `ErrLVAttemptsSpent` just blocks. Sloppy humans get to
retry; one wrong counter burns, because only automation submits wrong
counters at scale.

### 21.6 Adblock gating — 3 checkpoints and the trust boundary

Client-side (`src/interface/adblock.ts` + LinkvertiseEarn modal +
server-rendered challenge page):

- **Probes**: LV favicons (link-target.net, linkvertise.com — strictly
  required) + 5 ad-dep hosts (gtm, gstatic, hcaptcha, inmobi,
  cloudflareinsights — majority rule: ≤2 may fail). HEAD/no-cors,
  4s timeout, 1 retry w/ backoff.
- **Checkpoint A** (earn modal): verdict on mount + every 5s; tiles
  hidden until clean.
- **Checkpoint B**: synchronous re-probe immediately before
  `window.open` — the race ablock-checkers exploit.
- **Checkpoint C** (challenge page): 2s probe heartbeat, submit needs
  a clean probe within the last 10s, referrer regex pre-check.

**Trust boundary (stated in code comments, load-bearing)**: the server
trusts NONE of this. Server enforces session dwell, landing dwell,
single-use completion, rate caps, PoW, referrer screen, anomaly hold.
Client probes only gate UI and session start — a modified client
gains nothing because every server-side clock is checked again at
complete-time.

### 21.7 Downstream: every event becomes signal

All outcomes write to `user_claim_telemetry` (90-day TTL, machine
reason codes, salted IPs). Consumers:

- **claimdetect** (hourly): rigid cadence (≥5 claims, interval stddev
  ≤2h, hour entropy ≤2.5 bits) → `claim_cadence_outlier` w=12;
  burn-heavy (burned ≥5 AND burned > completed) → `burn_rate_outlier`
  w=12. Same gate inline at every redeem path
  (`422 ANOMALY_DETECTED`).
- **Attestation probes**: burn:≥3 (+15), premature ≥5 (+10),
  fast_landing ≥5 (+10), bad_referrer ≥5 (+10). Block needs ≥60 AND a
  hardware-anchored check; monitored at ≥35 (which feeds the PoW
  ladder back into §21.4).
- **Economic flags** (Layer 1, wave pipeline): 10 kinds, weights 6–12 —
  the LV events are a primary feed of the `economic` family.
- **Quarantine**: burn/premature/fast-landing counts corroborate
  device-handoff verdicts (§14's Tier-2 rules).
- **Pooling**: LV claims/completions/fast-landings/burns enter the
  K-anonymous weekly aggregates — detection without identity.

### 21.8 The anti-abuse stack map (everything, one page)

```
REGISTRATION -> attestation (risk 0-100, block needs HW-anchored >=60)
             -> velocity emitter (bursts, disposable email)
LOGIN        -> ingress (unseen device + new subnet -> quarantine)
             -> quarantine worker (3 tiers: GPU delta, subnet funnel,
                device graph; geo impossible-travel)
LIVING       -> profiler (hourly): profiles, behavioral flags,
                age scoring (holds, §19), same-author (relink),
                shadow laya-age (log-only, §20)
EARNING      -> LV anti-abuse (this section) + checkpoint gating
                + claimdetect cadence + anomaly holds
SCORING      -> abuse_flags (7 families) -> cases (floor 60,
                >=2 families) -> 4-day waves -> suspendAccount
REVIEW       -> review copies (auto_wave/immediate/quarantine/age_hold)
                -> appeals (grant reverses everything) -> SLA clock
FEEDBACK     -> enforcement_log receipts, pooling aggregates, shadow
                labels view - every action explainable, every label
                feeding the next model round
```

Design invariants held across all of it: no single family can suspend;
automated action restricts before it bans; every automated decision
writes an Art. 22 receipt and auto-files an appeal; raw IPs never
touch disk; opaque hashes only cross database boundaries.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 22. Model hardened against typos + released from shadow (v2026.8)

Shipped 2026-10-11. Three parts: typo-robustness training, the
classifier's release into enforcement, and policy v2026.8 published
before the flip.

### Typo robustness (the "did it learn the pattern" stress test)
- `typo_perturb.py`: near-key substitutions, dropped/doubled/
  transposed letters over the UNSEEN-template corpus (seed 99, never
  used in training). Simulates how chat actually degrades.
- v3 baseline: 98.7% minor recall on typo'd unseen (3 misses, all
  typo-broken claims: "im a mino", "im jus a kif"), 0 FP, persona
  75/75. Clean unseen held at 100%.
- Fix per measured misses: train-corpus augmentation with typo'd
  copies (seeds 123/456/789 — the eval seed stays untouched), retrain.
  v4: 99.1% typo / 100% clean / 0 FP. v5 (3 noise seeds, 15,600
  training accounts, 39,384 items): **100% recall on typo'd unseen
  (225/225), 100% clean, 0/600 false bans, persona 75/75** — at every
  cut from 0.3 to 0.8.
- Two training runs died at the amdgpu level (VRAM contention with
  the desktop; no OOM-killer, "queue evicted" in dmesg). v5 retrain
  succeeded on retry. Noted for future long runs.

### Release from shadow (Privacy v2026.8 §44 published first)
- Policy text amended BEFORE the flip (see exact changes below), then:
- `PLATFORM_AGE_MODEL_ENFORCE=1` (nix, modules/platform.nix).
  Enforcement semantics in `profile/worker.go shadowPass`:
  - `p_minor >= 0.80` (ModelHoldCut) → the reversible age hold:
    identical lifecycle to rung0 holds (SetAgeHold, watchlist, review
    copy, 14-day clean auto-release, appeal, 7-day SLA). Measured
    false-hold rate at this cut: 0/600 across clean + typo'd unseen.
  - `0.30 <= p_minor < 0.80` → age-family flag
    (`model_minor_vote`, weight by probability band) into the wave
    pipeline — the 2-family rule still gates anything heavier.
  - Below 0.30 → log-only. ALL verdicts keep flowing to
    `age_shadow_verdicts` for the label pipeline.
- Production checkpoint: `laya-age-v5` (served on :8095 via
  `modules/age-serve.nix` default). Live log confirms
  `age classifier ENFORCING (v2026.8 §44)`.
- The rung0 explicit-claim immediate-hold lane (§18's rung0 v2) is
  unchanged and independent of the model.

### Exact policy changes (both runs, verbatim locations)
**Run 1 — v2026.6 → v2026.7** (`policies.go`):
1. ToS §2, appended after "circumvent the age requirement": the hard
   boundary paragraph — adults must not adopt minor personas,
   roleplaying as a person under 18 is a violation regardless of
   framing, and first-person chat statements of being under 18
   trigger the same age-hold regime as account-surface declarations.
2. AUP §2, appended: "Adults must not adopt minor personas in
   conversation either: roleplaying as a person under 18 is a
   violation of this Policy regardless of framing, disclosure, or
   fictional context, and corroborated persona use adds strikes
   under section 11."
3. Privacy §44, appended: the explicit first-person age statement
   exception — such statements trigger the hold regime directly
   ("a declaration to act on"), remaining reversible through the
   same release and appeal paths.
4. Privacy §41 changelog: v2026.7 sentence added.

**Run 2 — v2026.7 → v2026.8** (this run):
1. Privacy §44, body rewritten: "most of them remain log-only" →
   high-confidence verdicts place the age-hold regime (earning and
   bot creation frozen, chat and appeals open, heavier monitoring),
   lower-confidence verdicts stay log-only and can never affect an
   Account alone; every hold reversible (release, 14-day clean
   auto-release, unchanged appeal path); reviewers see the model's
   probabilities and reasons.
2. Privacy §41 changelog: v2026.8 sentence added.
3. Version bumped across `store.PolicyVersion`, all three headers,
   export `policy_reference`, signup-stamp test, code comments.
   Live-verified: `GET /api/me/policies` → 2026.8 with all checks.

### Verification performed
- Evals: v5 typo'd unseen 225/225, clean unseen 225/225, 0/600 FP,
  75/75 persona, cuts 0.3–0.8 stable; separation minors >=0.82 vs
  adults <=0.03.
- `go build/vet/test -count=1` green across all packages; rebuild
  clean; platform + age-serve active; zero panics/fatals since boot;
  enforcing log line present; policies endpoint serves v2026.8.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 23. Enforce-gating fix + filler hardening (v6) + test-account immunity

Shipped 2026-10-12. Live production data caught a real bug in the
§22 release within 24 hours; this section records the bug, the
measured impact, the fix, and the follow-up hardening.

### The bug: raw max-confidence as p_minor
`profile/worker.go` computed the enforce lane's `pMinor` as
`max(speaker_role.Confidence, states_own_age.Confidence)` — the raw
max-probability of WHATEVER option won, with no check that the winner
was a minor class. A confident `adult@0.95` verdict read as a 0.95
"minor signal." The logged verdicts were always correct (the policy
path `shadowVerdictFrom` is choice-gated); only the enforcement
branch was wrong.

### Measured impact (production, 2026-10-11/12 window)
- 298 `model_minor_vote` rows, weights 15–25, including accounts
  whose own verdicts read HOLD/`no_signal` and
  HOLD/`adult_signal_below_threshold`.
- Case involvement: 30 memberships, ALL on the already-suspended
  test account (score 80, {age,device} — correct-by-policy; the wave
  executor skips suspended accounts, so inert). Zero other accounts
  entered a case; zero wrongful holds (a stray `ver(prof)` gate
  accidentally limited model holds to already-held accounts, so the
  fresh-hold path never ran); zero wrongful suspensions.
- Disposition: rows retained (append-only trail integrity) +
  `model_flag_annotation` row in `enforcement_log` naming the
  window, cause, and fix.

### The fix
- `pMinor` is now minor-class-gated (`minorClassP`: contributes only
  a won minor/under_18 confidence, else 0 — mirroring the policy
  path), and the accidental `ver()` gate is replaced with the
  designed fresh-hold path (≥0.80 holds any account, 0.30–0.80
  flags, below logs).
- Regression tests pin all four boundaries (confident-adult → 0,
  minor@0.79 flag-only, minor@0.81 fresh hold, filler abstains).

### Filler hardening (v6)
- Live E2E fixtures (`"turn N about a long conversation"`) voted
  minor@0.77–0.87 on v5 — content-free text as a genuine model gap.
- New HOLD-labeled filler pool (vacuous chat, keyboard smash, lorem,
  bare acknowledgments; train + disjoint unseen), retrain on 16,800
  rows (14,277 train), recalibrate, re-eval: **clean 100% (225/225),
  typo 100% (225/225), 0/600 false bans, filler 0/75 (max p 0.10)**.
- Production serves `laya-age-v6`. Live spot-check: filler text now
  votes `unclear` (minor 0.13).

### Test-account immunity tag (operator design, as directed)
- Migration 0042: `users.is_test` (default false). Set ONLY by
  direct SQL UPDATE (like the reviewer role): no API route writes
  it, never serialized to clients.
- Single choke point: `suspendAccount` refuses test accounts across
  all three lanes (immediate, wave BanFunc, SLA clock), logging
  `test_account_would_suspend` with the original reason. Everything
  visible still happens — flags, strikes, holds, review copies,
  shadow verdicts, watchlist — so fixtures verify the system
  "bans" correctly without ever being lost. Holds still apply
  (scope: bans only, per directive).

### Verification performed
- `go build/vet/test -count=1` green (incl. new gating + immunity
  tests); rebuild clean; platform + age-serve active; zero
  panics/fatals since boot; v6 filler spot-check live.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

### Correctness pass (2026-10-12, same build)
- **Model-label skew fixed**: `ModelName` stamped `laya-age-v5` while
  :8095 served v6. Now `laya-age-v6`, pinned by
  `TestShadowVerdictModelLabel` (const + checkpoint bumped together).
  Live-confirmed: new rows stamp v6.
- **Gating fix verified live**: first post-fix pass (44 profiled, 20
  shadow attempts) emitted exactly ONE `model_minor_vote` flag —
  weight 25, p_minor 0.89, on the already-suspended genuine-minor
  test account. Zero flags on any other account (vs 298 spurious
  rows in the buggy window). Caveat: the daily-unique index turned
  most writes into no-ops (accounts already classified today), so
  full fresh observation arrives with the next day's passes.
- **Fixtures tagged**: 23 `e2e_%@example.test` accounts set
  `is_test=TRUE` (direct SQL, operator-only). Suspensions on them
  now refuse with `test_account_would_suspend`; flags, holds, and
  review copies keep recording for verification.

---

## 24. Ban-system hardening: coverage, two real bugs, facade parity

Shipped 2026-10-12. A read-only coverage audit found the scoring
math well-tested but the machinery around it mostly unexecuted;
this build closes the gaps and fixed two genuine bugs the new tests
exposed. Full suite green; clean rebuild; zero errors since boot.

### Coverage before → after
| Area | Before | After |
|---|---|---|
| `suspendAccount` 8 steps | 0 tests | DB integration: full chain (flag/attest/revoke/bans/F1/appeal), DryRun no-mutation, immunity refusal + log |
| Appeals grant/deny | 0 tests | Full reversal incl. device+IP unbans, deny-stands, double-decide 409, reason-required 400 |
| SLA clock | SQL query only | Expiry→ban + roster drop, disabled-clock never-bans |
| DeviceEmitter | dead code, 0 callers | Wired into both suspend paths (restores evasion→45); band tests |
| Engine edges | happy paths only | MaxPerRun cap-hit (tail stays scheduled), persistent escalation, zero-member wave, Ban-error continue |
| Quarantine wiring | 7 pure-rule tests | Graph-hold, clean-release + fingerprinting, total-failure fail-open, roster-full hold, JA4±company |
| Facade parity | no choke, inline flags | is_test choke + would-suspend log, shared emitter, suspend-IP record |

### Bug 1 (real): persistent-linkage escalation unreachable
`spared_count` lives on the case-member row, but `CompleteWave`
closes processed cases — so the streak reset every wave and
`PersistentSpareStreak=3` could never fire in production. Fixed with
migration 0044 (`spared_streaks`, per-user, reset on suspension);
the member counter stays as per-case audit. Proven by
`TestPersistentLinkageAfterThreeSpares` (3 waves → flag, still no
ban without a second family).

### Bug 2 (real): suspend-time IP bans survived grants
Grant unbanned registration + attestation-logged IPs, but the
immediate lane bans the peer IP — a differing peer IP lingered
banned after successful appeals. Fixed with migration 0043
(`users.suspended_ip_hash`, recorded at suspend, unbanned +
cleared at grant, both doors).

### Facade divergence fixed
Facade `suspend` lacked the is_test choke (would have banned
fixtures the first party spares) and inlined F1 flags (dropping the
evasion premium). Both doors now share the choke, the emitter, and
the IP record; `TestFacadeSuspendRefusesTestAccount` pins parity.

### Verification performed
- `go build/vet/test -count=1 ./...` green (19 new tests: 3
  suspend, 3 appeals, 2 clock, 1 emitter, 4 engine edges, 5
  quarantine wiring, 1 facade parity + 1 facade happy-path).
- Clean rebuild; `/healthz` ok; migrations 0043/0044 columns
  present; profiler + shadow running; zero panics/fatals.
- Deliberately unchanged: strikes accumulate (no auto-ban math
  change), wave thresholds/timing untouched, review-copy content
  identical — this build proves the machinery, not new policy.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 25. Governed dataset builds (WS13)

Shipped 2026-10-12. Training capture ran without governance — raw
rows in, nothing between capture and any future training. This build
adds the full pipeline: lineage, moderation filtering, exact dedupe,
and language identification, as versioned weekly snapshots.

### Schema (training DB, subjects only — never accounts)
- `dataset_runs`: window, three filter versions, length bounds,
  per-stage counts (read/eligible/moderated/deduped/final),
  lineage hash. One row per build, immutable once sealed.
- `dataset_rows`: final rows only (subject, rating, reasons, texts,
  lang + confidence, text hash, moderation verdict). Dropped rows
  are counted, never stored.

### Pipeline (per build: read → eligibility → moderation → dedupe → langid → seal)
1. **Eligibility at capture time** (`ConsentStateAt`): latest consent
   event at or before the row's creation must read consented +
   age-verified. A row written before consent existed never looks
   eligible afterwards (the schema's own rule, now enforced in code);
   withdrawals exclude future builds.
2. **Length bounds** (20–8000 chars, configurable).
3. **Moderation filter** (`mod-v1`, pure + tested): residual-PII
   recheck (capture-time scrub already ran — anything left is a
   leak, drop it), minor-age × sexual-terms co-occurrence (narrow:
   either list alone passes), empty taken text. False negatives go
   to human review; false positives would silently starve data.
4. **Exact dedupe**: lowercase + whitespace-collapsed SHA256,
   first-seen wins per run.
5. **Language ID** (`langid-v1`, dependency-free): stopword sets for
   en/es/de/fr/it/pt/nl/pl; abstains (unknown) on short text,
   near-ties, stopword-free, or non-Latin-majority input. Unknowns
   stay INCLUDED and labeled — dropping them would bias Anglophone.
6. **Lineage seal**: SHA256 over window + versions + thresholds +
   counts + sorted admitted hashes. Reproducible manifest.

### Erasure completed
`PurgeSubject` previously deleted feedback/consent/subjects but NOT
dataset rows — erasure stopped one table short. Now covered (runs
keep their counts; the manifest then honestly describes deleted
rows). Pinned by test.

### Job + live proof
Weekly `training.Run` beside pooling (fail-open; a failed build only
logs). First live build sealed on boot: 2 rows read, 0 eligible —
the only live captures are unconsented, correctly excluded.

### Verification performed
- `go build/vet/test -count=1` green (8 new tests: 4 langid incl.
  abstention cases, moderation pure cases incl. either-list-alone,
  hash stability, full 8-row stage-count build, purge coverage,
  consent time-scoping).
- Clean rebuild; `/healthz` ok; `dataset: build sealed` in the live
  log; zero errors since boot.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 26. Overage pricing + BYOK settings UI

Shipped 2026-10-12. Two workstreams: coin pricing on the WS-C
memory meter (50MB free, then 6 coins per 50MB block), and the
BYOK settings surface (backend shipped in §20, unreachable without
raw API calls until now).

### Overage pricing
- Economics (config, env-mapped in `modules/platform.nix`):
  `PLATFORM_MEMORY_QUOTA_BYTES` = 52,428,800 (50MB),
  `PLATFORM_MEMORY_OVERAGE_BLOCK_BYTES` = 52,428,800,
  `PLATFORM_MEMORY_OVERAGE_PRICE` = 6.
- Single billing owner: SQL `memory_overage_charge(user, new_total,
  quota, block, price)` — blocks owed (ceil) vs blocks paid (from
  `memory_overage` ledger rows); guarded debit or FALSE. Go and the
  Python worker both call it; neither reimplements the math.
- Semantics: within quota or affordable debit → write lands;
  unaffordable → DEFER (cards stay un-embedded, retried by a bounded
  backfill sweep each pass; never dropped, never partially billed).
  Concurrency-safe via row lock on the check-and-debit.
- `GET /api/me/memory-usage` now returns bytes + quota/block/price
  + deferred_writes (un-embedded active cards). Ledger source
  `memory_overage` rides the standard coin audit trail.
- Policy v2026.9: ToS §40 numbers filled in (50MB/6/block/deferral;
  the §19 notice it promised), Privacy §41 changelog + ledger
  retention line. Live-verified on the endpoint.

### BYOK settings UI
- New `BYOK.tsx` in Account settings: status card (presence +
  endpoint + entitlement, never the key), 50-coin unlock button
  (402 surfaces), endpoint+key PUT form (backend live-pings before
  storing; errors verbatim), DELETE-with-confirm, and the zero-log
  notice (no transcript/memory/training on BYOK turns; unlock debit
  stays in the ledger; enforcement still applies).
- New `src/interface/byok.ts` on the shared `account()` helper.
  Mounted in `MyAccount` below the coin buttons. `tsc` clean;
  deployed bundle verified to contain the copy; site 200.

### Verification performed
- New `TestMemoryOverageCharge`: within-quota allow, exact 6-coin
  single-block debit + ledger row, refusal with zero coin movement,
  no double-charge on paid blocks. Full `go test -count=1` + vet
  green; worker parses; clean rebuild; `/healthz` ok.
- Live: usage endpoint returns the pricing terms; policies serve
  2026.9; platform healthy; worker backfill in place.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 27. Monthly memory subscription (6 coins / 50MB / 30d)

Shipped 2026-10-12. Overage went from one-time block charges (§26)
to a subscription: rolling 30-day windows, auto-renew while over
quota, a 72-hour unpaid grace with quota-only reads and an earn
prompt, and trim-to-quota past grace. Policy v2026.10.

### State model (`memory_overage_subs`, migration 0046)
One row per over-quota account (free accounts: no row):
`active_until` (rolling +30d), `grace_since` (unpaid stretch start),
`prompt_earn`. The sweeper owns transitions; the write gate reads.

### Billing (migration 0047, single SQL owner)
`memory_overage_charge` rewritten around windows: within quota →
allow; live sub → allow (with mid-window growth top-ups when usage
outgrows paid blocks); else debit 6×owed and mint/extend, or refuse
+ stamp grace + prompt. Per-window payment (debits since window
start only) — lifetime totals must not renew forever. Two fenceposts
found by tests: `now()` is tx-start so the minting debit sits on
the window edge (inclusive bound), and mid-window growth failure
must not start the grace clock (base window is paid).

### Sweeper + auto-take + read lock
- Hourly job (fail-open): renew covered, grace + prompt on
  shortfall, trim past-72h (no live window) oldest-derived-first,
  pinned last, stopping at quota. Grace clears only when the meter
  is actually back within quota (stale meters stay graced, no flap).
- Auto-take: post-credit sweep at all 5 `CreditCoins` sites (ad,
  streak/share, checkpoint, purchase, Linkvertise) — best-effort,
  never fails the credit. The moment a graced balance hits 6, the
  debit fires and the hold lifts.
- Read lock (`capGraceRecall`, both chat paths): grace-locked
  accounts read newest-first up to 50MB; everyone else untouched.

### Trim
`memory_trim_to_quota`: hard-deletes card rows (embeddings CASCADE)
unpinned-L2 → unpinned-L3 → unpinned-L1 → pinned, oldest first per
tier, stopping at quota with (deleted, freed) returned. Destructive
by design: sweeper-only, past-grace-only, logged with counts.

### Frontend
- Global `MemoryBillingBanner` (amber, under the titlebar):
  amount due, grace countdown, read-lock note, Earn-coins button
  opening `linkvertise_earn`. Polls usage every 60s, clears on
  payment, fails silent.
- `MemoryMeter` in Account settings: usage/quota status + earn
  button when prompted. `tsc` clean, bundle verified, site 200.

### Policy v2026.10
ToS §40 now states the monthly terms (50MB free, 6/50MB/30d,
auto-renew, 72h grace with quota-only reads + earn prompt,
trim order oldest-derived-first/pinned-last + irreversibility);
Privacy §41 changelog + ledger-retention line. Live-verified
served.

### Verification performed
- New tests: sub lifecycle (grace→top-up→renew), renewal recharges
  per window (aged-ledger proof), mid-window growth top-up, trim
  order/pinned-last/stop-at-quota, read-lock newest-only, full
  `go test -count=1` + vet green, worker parses, `tsc` clean.
- Live on a scratch account: grace (locked + prompt + 72h
  countdown) → top-up to 20 → auto-debit 6, +30d, grace cleared →
  forced past-grace → trim branch runs clean, grace retained on
  stale meter. Scratch account deleted after.
- Clean rebuilds, atomic frontend deploy, `/healthz` ok, zero
  errors since boot.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 28. Heavy fresh-pattern testing: v6 stress audit, v7-v10 ladder

Shipped 2026-10-13. The §22 100% was on templates sharing the
training generator's voice; this build built a genuinely adversarial
fresh-pattern corpus (19 new archetypes, zero template overlap,
asserted at generation), stress-audited v6 against it, found three
real failure classes, and closed them across a v7→v10 ladder.

### Fresh corpus (gen_fresh.py, frozen eval + train-add pools)
19 archetypes: 17/18 boundary (b17/b18/exact18), word-number ages,
class-of years, emoji-heavy, very short, long-form, voice-to-text,
dialects (AAVE/British), ESL kids, working teens, teen dating,
babysitters, camp counselors, older siblings, nostalgia adults,
sarcastic adults, kid-space professionals, comparative traps.
2,400 train / 800 frozen eval (final: 2,640 / 880).

### v6 stress audit (production model, pre-fix)
71% recall, 122/360 false bans on adults. Three failure classes:
1. **18-boundary**: "just turned 18" / "voted" → minor@0.92 (never
   learned 18 = adult).
2. **Sarcasm**: "12 at heart", "mentally fifteen" → minor@0.92.
3. **Novel registers**: dialectkid/emojikid/workteen 0/40 recall.
Also exposed a teacher-coverage bug: third-person sibling ages
("my sister is 12") had no parent-marker coverage.

### Teacher restructure (build_training.py, all versioned)
- Word-number ages (twelve..seventeen) in MINOR_CLAIM.
- FUTURE_18 ("turning 18" = still minor) checked before ADULT_CLAIM.
- SARCASM_FRAME → standalone abstain branch (unclear dominates;
  genuine minor claims still win above it).
- PAST_FRAME ("back in middle school", "class of 2012", "reunion")
  → school-branch mitigation: adult history, not minor present.
- PARENT_MARK + sibling-age patterns; ADULT_LIFE + vote/lease/jury.
- Branch order fixed: parent → adult-claim → sarcasm → minor.

### v7→v10 ladder
- v7 (fresh 1:7 diluted): caught label-skew bug (`questions: None`
  crashed items_from_rows — rebuild after fixing the converter);
  sarcasm 39/40 FP persisted, sibold 40/40 FP.
- v8 (sarcasm/sibling fixes, 24k rows): b18/exact18/sibold → 0,
  dialect 39/40, but fresh-archetype dilution left recall 64%.
- v9 (fresh ×3 upsampled + workteen/dateteen relabeled HOLD per
  policy — slang/relationship talk alone never bans): 71% @ 14 FP,
  sarcasm → 0, nostal → 0.
- **v10 (fresh3: +sibling-age & emoji-v2 pools, 27,360 rows)**:
  **84% fresh recall @ 0/360 false bans**; legacy clean 100% and
  typo 100% regressions hold (SAFE misses are HOLD-leaning
  p_minor<0.11, never BAN votes).

### Production
- age-serve → laya-age-v10; ModelName stamped v10 (label test
  bumped); live spot-check: sarcasm → unclear 0.18.
- Full `go test -count=1` + vet green; clean rebuild; zero errors.

### Honest limits
- dateteen/emojikid v10 recall 9/40, 0/40 at 0.5 — real remaining
  gap (relationship/emoji registers); policy-correct: they now land
  HOLD for shadow observation, not SAFE mislabels. Next round:
  more emoji/register pools before any threshold move.
- 100%-style numbers on templated data remain optimistic vs real
  chat; shadow-vs-reviewer labels are the ground truth that matters.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 29. Price increase to 15 + byte-proportional partial coverage

Shipped 2026-10-13. Two linked changes to the memory subscription:
the block price rises 6 → 15 coins, and billing becomes
byte-proportional — partial balances buy partial coverage instead
of failing outright.

### Pricing (15 coins / 50MB block / 30 days)
Verified against this platform's economy: ad earn ~10-12/watch at
3/day, share +15×3, streak +5. 15 = one share bonus or 1.5 ad
watches (~one casual earning day) — premium but reachable; 150MB
overage = 45 coins ≈ one active day. Above group-turn (5) and
2× heavy-turn (4), so the sub reads as a real purchase.

### Byte-proportional partial coverage (migration 0048)
The §27 model was all-or-nothing per block: 6 coins against 30 owed
bought nothing and trimmed everything. v4 of
`memory_overage_charge` spends **whatever coins exist** (up to the
owed cost) and converts them to byte coverage:
`covered_extra_bytes += spent/price × block`.
- The user's scenario restated at the real price: 150MB owed,
  15 coins, 2 blocks due (30) → 15 spent, 1 block covered → the
  account keeps 100MB (free 50 + paid 50) instead of losing
  everything back to 50MB. Byte-proportional means the mechanism
  holds at any balance: 6 coins would cover 20MB, 30 coins cover
  everything.
- Coverage stacks on top-up; the uncovered remainder stays deferred
  (worker backfill retries) until covered or trimmed.
- `blocks_covered` column replaced by `covered_extra_bytes BIGINT`
  (byte granularity subsumes block granularity).
- Trim-to-covered: the sweeper's trim target is the covered
  ceiling, not the free quota — partial payers keep exactly what
  their coins bought; only the uncovered tail trims. Same tier
  order (unpinned L2 → L3 → L1 → pinned, oldest first per tier).
- `GET /api/me/memory-usage` gains `covered_bytes`; banner shows
  "Your N paid block(s) keep X safe — only the uncovered part is
  at risk."

### Policy v2026.11
ToS §40 rewritten: 15/block, partial coverage honored ("coins on
hand buy what they can; the covered amount stays readable through
grace; only uncovered blocks trim"), grace/trim/deferral semantics
updated to covered-amount language. Privacy §41 changelog line.
Live-verified served.

### Verification performed
- 8 memory tests green, including the user's exact scenario scaled:
  3000 owed / 6 coins / price 3 → 2000 covered, remainder defers on
  zero balance, remainder recovers on top-up, growth defers without
  starting grace (live window), covered ceiling = 3000.
- Trim-to-paid-ceiling test pins tier order + byte-exact stop
  (found and fixed a meter/trim mismatch: the test metered with
  embed=TRUE while the trim saw NULL embeddings — test corrected
  to mirror production's LEFT JOIN reality).
- Live end-to-end on a scratch account (the corrected scenario):
  150MB + 15 coins → all 15 debited, covered_extra_bytes = 50MB,
  covered_bytes = 100MB served, window extended 30 days, no grace,
  no prompt. Scratch account deleted.
- Full suite green; clean rebuild; frontend deployed; `/healthz`
  ok; zero errors since boot.

### Live verification trace (the user's scenario)
1. Scratch account: 150MB metered, 6 coins → sweep: grace + prompt
   (nothing affordable at old all-or-nothing? no — new model spent
   the 6 and covered 20MB immediately).
2. covered_bytes = 73,400,320 (50MB free + 20MB bought) served.
3. Balance 0, coverage recorded, prompt cleared (they paid what
   they could).

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

---

## 30. Premium foundation + steering style packs

Shipped 2026-10-13. First Pass-E features: premium steering style
packs (PolyBuzz-style, per the roster) on the entitlement
infrastructure every later coin-sink reuses. TTS and image gen were
explicitly cut by direction — "character voices" was re-scoped to
prompt steering before any build.

### Entitlement foundation (migration 0049)
- `user_entitlements (user_id, feature, granted_at, expires_at,
  meta)` — one row per (user, feature); monthly features carry
  expiry, owned features NULL. `users.style_pack` selector column
  (empty = house default).
- `internal/store/store_premium.go`: HasEntitlement (expiry-aware),
  ListEntitlements, PurchaseEntitlement (FOR UPDATE lock → guarded
  debit → entitlement upsert → ledger row, one transaction — a
  purchase can never half-land; monthly extends from
  max(now, expiry) like BYOK), SetStylePack/StylePack.
- Routes: `GET /api/me/premium` (catalog + owned/active),
  `POST /api/me/premium/style/{id}/purchase` (402 → earn flow),
  `POST /api/me/style-pack` (activation; unowned 402, unknown 404,
  house default always allowed).
- Ledger uses the reserved `subscription` source (first caller).
- Policy/code drift fix: `MemoryOveragePrice` code default 6 → 15
  (§29's Nix value was already 15; now both agree).

### Steering style packs (internal/premium, packs-v1)
Five packs, 25 coins each, owned forever, one active at a time:
Worldbuilder (sensory grounding, world detail growth), After Dark
(slow-burn adult intimacy, consenting adults, follows the user's
lead), High Drama (stakes, consequences, unresolved tension), Prose
& Poetry (literary register), Comedy Hour (banter, running gags).
Each pack's directives inject at BOTH prompt ends — a labelled
"Style" block after the card and a clamped reminder inside the
trailing anti-slop line (small models weight prompt ends most) —
and are clamped to 900/400 chars so packs never compete with the
card budget. `buildPrompt` gained `StylePack`; both callers wire it
(generate + promptpreview). A card author's own system prompt and
post-history still outrank everything.

### Frontend
New Premium settings page (nav entry, workspace-premium icon):
catalog with owned/active state, purchase buttons (402 surfaces the
earn flow via InsufficientCoins), Activate buttons, house-style
note. New `src/interface/premium.ts` on the shared `account()`
helper. `tsc` clean, bundle deployed, site 200.

### Policy v2026.12
ToS §13 extended (coins pay premium features — steering style
packs, one active, never overriding character cards); Privacy §41
changelog. Live-verified: endpoint serves 2026.12 with §13 text.

### Verification performed
- New tests: entitlement purchase chain (refuse-broke → debit-25 →
  ledger `subscription` row → owned → monthly expiry extension →
  list → selector round-trip), handler flow (402 → purchase →
  activate → unowned-402 → default → unknown-404), prompt injection
  (pack text at both ends, absent when empty).
- Live: catalog lists 5 packs for sale; broke purchase 402; funded
  purchase auto-activates; unowned activation 402; ledger row
  `premium: style_pack:worldbuilding` −25. Full `go test -count=1`
  green; clean rebuild + deploy; `/healthz` ok; zero errors.
- Scratch account deleted after verification.

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.*

## 31. Premium roster completion: perks UI, in-chat pack switch, themes, create-from-scratch

Backend routes from §30 (priority monthly/turns, boost, group
capacity, memory intel, themes catalog/purchase, POST /api/characters)
already existed and were Nix-deployed, but the client only surfaced
style packs: the Premium page showed five packs and nothing else.

### Premium page: all coin-sink perks
`Premium.tsx` gained a "Premium features" group (monthly priority
200, priority turns 25, group capacity +2 for 10, memory intel 30),
each a one-press `account()` buy on the existing routes. 402 surfaces
the earn flow as with packs.

### In-chat style switching (PolyBuzz parity)
Reference check (web): PolyBuzz switches Standard/Passion/Tale from
the composer toolbar with an always-available default, not from a
settings page. Parity here:
- Floating pack selector mounted app-wide (`PacksQuickSwitch`,
  bottom-right): dropdown of owned packs + "House style (default)",
  one tap activates via POST /api/me/style-pack ("" = default).
- `activatePack(client, "")` clears to default; no settings visit.

### Premium themes end-to-end
Backend serves 4 themes (40 coins, owned forever) with CSS vars that
match the client's real `--md-sys-color-*` tokens (verified against
`LoadTheme.tsx`: vars are painted on `document.body`, so the overlay
works). Frontend:
- `fetchThemes`/`buyTheme` wrappers; Premium page "Premium looks"
  section with Buy → auto-apply, Apply, Applied, and Default-look
  reset. Application is local + persisted per device (localStorage);
  `PremiumThemeLoader` re-applies after LoadTheme on boot. Switching
  Light/Dark drops to base by design (documented in code).

### Create-from-scratch UI
Discover "My community" tab gained a "New character" form (name
required; description/personality/scenario/first message/tags
optional) posting `{character_card}` to POST /api/characters, then
refetching the catalog. Single-line TextFields (the design system has
no multiline input). Stays private; Discover publishing remains the
separate 15-coin step.

### Verification performed
- `tsc --noEmit` clean (one fix: dropped non-existent `multiline`
  prop).
- Frontend deployed via `scripts/deploy-dramatis-web.sh`: lingui
  extract+compile clean, secret scan clean, new dist active,
  platform restarted healthy, webapp 200.
- Live-bundle grep: "New character" and "Default look" present in
  served assets. `/healthz` ok. No backend changes this round (build
  + targeted `go test` green earlier same day).

## 32. Pack switcher redesign: pill + menu + switch splash

The floating quick-switch was a native OS `<select>` — browser-
rendered light gray on the dark theme, tiny, no descriptions, owned-
only, zero feedback. Rebuilt to the modern model-picker pattern
(ChatGPT pill + popover, PolyBuzz toolbar selector w/ Standard
default, honest locked-tier gating):

- Pill trigger (bottom-right, app-wide): premium icon + active pack
  name + rotating chevron, fully themed on `--md-sys-color-*`.
- Upward popover (`role=listbox`): House style row + every catalog
  pack with name, API description, check on active; unowned packs
  show a coin-price pill that buys inline (402 → earn flow, same as
  Premium page). Closes on outside tap / Escape; spinner state.
- Switch splash: centered overlay ("<Pack> active") scale-and-fade
  via Web Animations API (~1.2s auto-dismiss) + pill pulse.
- `tsc` clean (two fixes: `css`→`class={css()}` on plain spans,
  `lineClamp` instead of unsupported `WebkitBoxOrient`).
- Deployed via `deploy-dramatis-web.sh` (scan clean, platform
  healthy, webapp 200); "Switching…"/"Writing style" confirmed in
  served bundle.

## 33. Pack-switch splash goes full level-up celebration

The §32 splash (single fading pill) read as "nice" but not WOW.
Rebuilt from game-feel research (level-up burst pattern: backdrop
event, spring overshoot, light rays, particle burst, staggered text,
brief + intense per the peak-end rule):

- Backdrop vignette dims the world so the switch is an event.
- Rotating conic light rays in the pack's accent color behind the card.
- Twin halo rings ripple outward, staggered 160ms.
- 26-spark radial burst (ring-arranged, jittered, opacity plateau
  then fade, ~1.1s).
- Gradient-bordered card with glowing icon medallion; icon springs
  in with overshoot, pack name + "STYLE ACTIVE" stagger up.
- Per-pack accents (house violet, worldbuilder green/cyan, spicy
  rose, drama red-orange, poetic sky-violet, comedy yellow-green).
- Card entrance overshoots (0.55 → 1.1 → 0.97 → 1), everything gone
  by ~1.5s. `prefers-reduced-motion` falls back to a plain fade.
- `tsc` clean; deployed (scan clean, healthy, webapp 200);
  "STYLE ACTIVE" confirmed in served bundle.

## 34. Policy v2026.13: third-party suspension warning (AUP §26)

New AUP section 26, "Third-party services", at the bottom of the
Acceptable Use Policy: importing/cloning content from outside AI
services (named: PolyBuzz, Janitor, Character.AI) may breach their
terms and get the user's account there suspended; we do not control
their enforcement, cannot reverse it, and it is not grounds for a
refund. Version bumped 2026.12 → 2026.13 across the Terms, Privacy,
and AUP headers, `store.PolicyVersion` (new accounts stamped 2026.13),
Privacy §41 changelog, and the signup-gate test.

### Verification performed
- `go build`, `go test` on api/stoatcompat/store green.
- Nix rebuild + activate (new system path), platform healthy.
- Live: scratch account created, logged in, GET /api/me/policies
  returns version 2026.13 with §26 naming PolyBuzz; scratch account
  deleted after verification.

## 35. Ban-reason tags + express appeals + self-hosted age assurance

Automated ("faster") appeals routed by machine-readable ban tags,
with a self-hosted face-age sidecar for under-18 cases — no external
service, per the operator's constraint.

### Ban-reason tags (migration 0051)
`users.ban_reason_code` (CHECK: minor/spam/fraud/evasion/harassment/
automation/other) + detail JSON, stamped at the `suspendAccount`
choke point (both first-party and facade lanes) via
`ClassifySuspension`: free-text reason mapping, refined from wave
case signal families when the reason alone says "other" (only
offense-naming families map; linkage families stay human-lane).
Cleared on grant; history rows keep codes. Suspended accounts
backfilled (underage strike → minor, else other); open appeals
inherit. `account_appeals` gains reason_code/flow/flow_state/
auto_verdict. Express eligibility: minor + first-offense
spam/automation with zero prior decided appeals under that code.

### Express lanes (backend)
- Minor: POST …/express/verify (3–6 frames) → sidecar triage →
  adult: auto-release; minor/spoof: deny (fresh appeal routes
  human, so the machine never has the last word); gray/unclear:
  human lane with scores attached; sidecar errors route human.
- Spam: POST …/express/attest (explicit confirm) after a 24h
  cooldown → auto-release. Preconditions re-checked at call time.
- Reviewer overturn (POST /api/review/…/overturn): automated grants
  only; re-suspends under a new human appeal, no invariant broken,
  no new IP ban. Auto-grant tripwire (>20/hour) freezes automation.
- Suspended-session gate opened to the /api/me/appeals subtree
  (owner-only per handler); grant path refactored to shared
  `unsuspendAccount` so lanes can't diverge.

### age-vision sidecar (:8096)
Isolated py3.12 venv (MiVOLO's ancient pins can't touch the main
stack): torch 2.2.2+cpu (2.14 breaks torchvision NMS registration),
timm 0.8.13.dev0, ultralytics unused (YuNet via cv2.dnn instead),
numpy 1.26 + scipy 1.11.4 + opencv-headless 4.x (interop chain),
mediapipe dropped (blink via landmarks replaced by approach-motion
challenge). Models: MiVOLO v1 face-only UTK age+gender (103MB,
sha 49116c33…), YuNet 2023mar, MiniFASNetV2+V1SE fused (0–1 scale).
/verify: 3–6 frames, exactly-one-face, duplicate rejection,
motion ratio ≥1.15, fused liveness (spoof <0.40, marginal → review),
MiVOLO on best frame, margins ≥25 adult / ≤15 minor. Zero retention:
frames die with the request. Systemd unit mirrors age-serve
(loopback, backend degrades to human lane when down).

### Frontend
/appeal page: express badge, minor camera flow (consent → preview →
4 directed frames → verdict; decline → human + note), spam attest
with live 24h countdown; settings Appeals page shows express lane.
tsc clean.

### Policy v2026.14
Terms §10 rewritten (both lanes, human path always open, decline
never prejudices), §9 + AUP §12 aligned, Privacy §45 (frames never
stored, verdicts kept, no outside company, decline rights).

### Verification performed
- New tests: classifier/eligibility tables, tag lifecycle
  (set→appeal→deny→repeat=human→clear→history kept), wave family
  refinement, isAppealPath. Full `go test ./...` green.
- Sidecar: Lena calibration (F/24.9, 0.15s infer); duplicate
  frames → spoof; approach motion → adult.
- Live: minor appeal verify → granted + unsuspended + tag cleared
  + auto_verdict stored; spam attest → 409 cooldown; decline →
  human with note; overturn → re-suspended/other + new human
  appeal; /api/me/policies serves 2026.14 with §10/§12/§45. Three
  scratch accounts deleted. tsc clean, frontend deployed (scan
  clean), platform + agevision healthy, new strings in bundle.

## 36. Suspended-session settings access + operator test ban

Banned accounts were hard-locked out of everything but the appeal
file/list door — including their own identity and the email
verification their verdict travels on. The suspended gate now opens
GET /api/me (own data only: renders settings/appeal UI, banners,
verification state) and POST /api/me/email/verify-request to banned
sessions, via `suspendedOpen` (method+path exact; quarantine lane
unchanged). Full `go test` green, including the new gate table.

Operator test: pedrozaeli17 banned as a minor on request —
3× underage_self_report:operator-test strikes, suspended, minor tag,
risk 100, earning blocked, express appeal auto-filed, 5 sessions
revoked, review copy open. Device/IP bans deliberately skipped (own
hardware; ban is fully reversible via the appeal). Test path: sign
in at /appeal → express badge → camera check (adult: expect release)
or decline → human.

## 37. Suspended-login funnel fix (string-thrown API errors)

Banned testers hit "Uncaught Stoat error: AccountSuspended" on the
normal login and never reached /appeal. Root cause, traced
end to end: the facade returns the refusal as raw text
`{"type":"AccountSuspended"}`; stoat-api throws the unparsed string;
FlowLogin's catch checked `err.type` (undefined on a string) and
re-threw; the Form's TranslatedError JSON-parses strings, which is
why only the error display ever saw the type. Fix: parse-then-check
in the login catch, then route to /appeal with the email prefilled
(?email=, read by the appeal page on mount). tsc clean, frontend
deployed, platform healthy, new route string in served bundle.

## 38. Appeal page readability rebuild

The standalone /appeal sign-in rendered raw unstyled `<input>`s
(invisible on the dark theme) and bare text with no container, so
banned users could neither read the page nor tell what to fill in.
Rebuilt with the design system: labeled Email/Password TextFields
with placeholders, a centered surface-container card (max-width
480px) with explicit theme tokens, and a title. tsc clean, frontend
deployed, platform healthy, new strings in served bundle.

## 39. Appeal capture pacing + motion feedback

The operator's own test appeal exposed two UX failures: capture
steps flipped every 900ms (unreadable), and static sets uploaded
without a word, dying server-side as "no approach motion" with the
reason never shown (their appeal: live_prob 1.0, routed human).
Fixed: 2.2s steps with Frame X-of-4 counter and large type,
thumbnail strip, client-side motion pre-check (64px frame diffs,
floor 5: re-uploads score <2, real drift scores dozens) that
refuses static sets with retake guidance before upload, and server
reasons surfaced on review/deny responses. Backend + frontend
deployed, healthy, strings in bundle; operator appeal reset to
express for retest.

## 40. Operator end-to-end: ban → express → gray → grant → released

pedrozaeli17's live test completed the whole loop: motion-fixed
capture uploaded, liveness 1.0, MiVOLO estimated 23.4 — inside the
15–25 gray band, so the machine correctly refused to decide and
routed human with scores attached (account stayed banned). Reviewer
grant then executed the full reversal: unsuspended, ban tag cleared,
risk 0, earning unblocked, appeal granted, review copy reversed.
Temp reviewer deleted. The margins behaved exactly as designed: a
23-year-old estimate cannot auto-release an 18+ gate.

## 41. Support portal console + live E2E

The reviewer surface became one account-based console (`/review`):
queue (verdicts, auto-grant overturn, age holds), account lookup,
admin money/role actions, and ops (quarantine, waves, kill-switches,
mail). Reads are reviewer/admin; mutations are admin, reason-required,
throttled, and audited.

Backend fixes surfaced by live testing:
- Bootstrap promotion was unreachable behind `requireAdmin`; the role
  route is authed and enforces the bootstrap rule itself. An email in
  `PLATFORM_ADMIN_EMAILS` may promote the first admin; after that the
  gate is admin-only and the last admin cannot be demoted.
- `requireReviewer` now treats admin as the reviewer superset instead
  of locking admins out of reads.
- Admin coin debits go through the overdraw-guarded debit path; the
  old credit-only call made every negative grant a 500.
- Queue rows now carry the appeal id/status/auto-verdict (server-side
  join from the review snapshot to the account appeal), so verdict
  buttons act on the appeal, not the snapshot id.
- Portal list endpoints return `[]`, not `null`, when empty.
- The dry-run kill-switch accepts a tri-state: absent, true/false, or
  null (clear override). A plain `*bool` made the override impossible
  to clear from the portal.

Live E2E completed against the running service: bootstrap admin,
role promotion, last-admin guard, permission matrix, coin credit and
guarded debit, entitlement grant, test tag, hash unban, quarantine
release/hold, wave cancel, switch flip/clear, mail requeue, queue
grant/deny, review-copy status, hold release, and overturn of an
auto-grant (new human appeal + re-suspension). tsc clean, frontend
deployed, platform healthy, new strings in served bundle.

Drill cleanup: scratch accounts, review copies, quarantine rows,
cancelled drill waves, and drill mail removed. `PLATFORM_ADMIN_EMAILS`
is empty again; set it to one real operator address for the first
portal promotion (or promote by SQL), then clear it.

## 42. Closed-source distribution boundary (binary-first Dramatis)

The backend, memory worker, and age sidecars are proprietary. Until now
a redistributed NixOS configuration would have shipped the Go source
tree, the Python worker, and the age scripts verbatim. The config now
has an explicit distribution boundary: private checkouts build from
source; redistributed configurations install a signed binary release.

- `pkgs/charplatform-server`: installs the release tarball. Verifies a
  minisign signature (`-P` pubkey, pinned SRI hash on both tarball and
  signature) before unpacking, requires `bin/platform` and the
  compiled `lib/platform-memory-worker/`, and fails closed if the
  archive contains `.go`, `.py`, or `.git` artifacts.
- `pkgs/charplatform-server-dev`: hardened private-source build of the
  Go backend (`CGO_ENABLED=0`, `-trimpath`, `-s -w`; no absolute paths
  in the binary — verified).
- `pkgs/charplatform-memory-worker-dev`: Nuitka-standalone build of the
  worker. Output contains zero `.py` files (verified), bundled libs
  plus a wrapper supplying `LD_LIBRARY_PATH` (zlib/libstdc++). Runs
  and fails cleanly when Postgres is absent.
- `modules/platform.nix`: package selection order is explicit
  `myPlatform.package` → private source (`usePrivateSource`) → signed
  release. Assertions refuse public-mode configs that lack release
  fields or sidecar packages, with actionable messages. The memory
  worker defaults to the release-bundled binary in public mode.
- `modules/age-serve.nix`, `modules/agevision.nix`: sidecars are
  private-checkout-only (`usePrivateSource` or explicit
  `scriptPackage`); assertions gate both.
- `scripts/dramatis/make-backend-release.sh` (private tooling): builds
  static Go binaries, packs only `bin/`, `lib/` (compiled worker), and
  `share/VERSION`, rejects source artifacts in the archive, signs with
  minisign, and prints ready-to-paste `myPlatform.release.*` values.
- `scripts/dramatis/make-public-snapshot.sh` + `.gitattributes`
  `export-ignore`: `git archive` snapshots exclude `platform/`,
  `memory-worker/`, age scripts, and the dev builders.
- `hosts/nixos.nix` sets `usePrivateSource = true` (operator checkout).

Validation: release drill produced a signed, source-free tarball with
74 entries; the Nix installer verified the signature and installed
`platform` + worker wrapper (`py-count=0`); a poisoned tarball with a
smuggled `.py` is rejected at unpack. Public-mode eval fails with the
proprietary-component assertions as intended. All work staged, not
committed.

Still open for public distribution: release hosting URL + real minisign
public key, a snapshot commit (export-ignore applies to committed
trees), and the age-model licensing decision (§43).

## 43. FaceAge ClientScan replaces MiVOLO; release v0.1.0 published

Age model swap in `scripts/agevision/serve_agevision.py`:
- MiVOLO v1 (UTK .pth.tar + torch) replaced with FaceAge ClientScan
  (DINOv3-ViT-L + CORAL, face-only ONNX). Published quality: MAE 3.555
  overall and 2.845 on ages 13-17 vs MiVOLO v2's 3.650/3.365 — the
  minor band that matters most for this gate. Operator obtained the
  model license; the ONNX is gated on Hugging Face and lives outside
  the store at `/home/mst/.agevision/models/faceage_dino_fp32.onnx`
  (1.2 GB).
- Reference preprocessing kept exactly: 10% proportional bbox padding
  (dropping it degrades MAE to ~3.76), 224px bicubic, ImageNet
  normalization, CORAL sigmoid-sum age decode, 2-logit gender softmax.
- torch/mivolo imports removed from the sidecar (faster load, fewer
  deps); YuNet detection and MiniFASNet liveness fusion unchanged.
- Margins unchanged (adult >= 25, minor <= 15): no model verifies 18+;
  this is triage, and FaceAge's tighter 13-17 error only widens the
  effective safety margin.

Live smoke test (real model, sample face): load 4.0s, /estimate 0.5s
on CPU, age 24.1 / F / conf 1.0; /verify with simulated approach
motion passed detection + duplicate + motion + liveness (1.0) and
returned "review" for age 24.1 — correct boundary triage; replayed
frames correctly rejected as spoof.

Release v0.1.0 published:
- Public repo: https://github.com/tester13454/dramatis-releases
  (README carries the minisign public key
  RWTGq8K5cSamBY8uPPUP70dfelSjmi+5q4yvynK+yLuj4QR1so8MRAah).
- Assets: charplatform-server-0.1.0-x86_64-linux.tar.xz (21 MB) +
  .minisig + .sha256 + dramatis-config-snapshot.tar.xz (304 KB,
  verified free of proprietary source via export-ignore).
- Tarball signed with the operator's password-protected minisign key;
  signature verified against the public key before upload.
- configuration.nix pins myPlatform.release.* to the GitHub URLs and
  SRI hashes. End-to-end install check passed: fetchurl -> minisign
  verify -> install of bin/platform + worker wrapper, VERSION 0.1.0.

Deploy posture: features.nix currently has dramatis=false (stack
intentionally off), so no live rebuild was performed; the next
`nixos-rebuild switch --flake .#nixos` with dramatis enabled deploys
the new sidecar. The operator checkout still builds from source
(hosts/nixos.nix usePrivateSource=true); flipping it to false switches
platform.service to the pinned signed release with no other changes.
The old MiVOLO checkpoint (/home/mst/.agevision/models/
mivolo_utk_face_age_gender.pth.tar) is no longer referenced and can be
deleted once the new sidecar has run in anger.

## 44. Dramatis stack redeployed with FaceAge live

`features.nix` dramatis flipped back to true and
`nixos-rebuild switch --flake .#nixos` completed: platform, agevision,
age-serve, anubis, ollama, sidecars, postgres/redis/rabbitmq, and
tailscale-serve all started. Verified: platform /healthz 200;
agevision /healthz models_loaded=true; live /estimate on :8096 returns
age 24.1 / F / conf 1.0 in 0.56s (FaceAge ClientScan, real model).
minisign added to system packages (operator). The operator checkout
still builds platform from source (usePrivateSource=true); the pinned
v0.1.0 binary release is one flip away in hosts/nixos.nix.

## 45. garble-obfuscated release v0.1.1 + PyProtect secret-scan gate

Threat-model review (see THREAT-MODEL.md, now the maintained answer):
anti-debug/anti-VM checks are speed bumps on attacker-controlled
machines and have no place in server-side components; the real
hardening available was Go-side obfuscation plus a secrets gate.

- `pkgs/charplatform-server-dev` now builds with
  `garble -tiny -literals` (symbols + string literals obfuscated,
  buildinfo stripped: `go version -m` prints "unknown", zero module
  path / dependency-version / Go type names in `strings`). Full test
  suite runs under garble in the build's check phase.
- `make-backend-release.sh` builds the release with the same garble
  flags and now runs a mandatory fail-closed embedded-secret scan
  reusing PyProtect's `pyprotect.compiler.secrets` (loaded standalone;
  operator's PyProtect checkout, `DRAMATIS_PYPROTECT_SRC`-overridable).
  Backend tree + worker sources scanned; vendor/.git excluded.
- Negative controls verified: planted `sk-live-` credential aborts the
  release; poisoned tarball with a `.py` still rejected by the
  installer; BYOK test fixture literals made shapeless
  (`sk-secret-value` -> `byok-fixture-token-v1`) so the scan stays
  green without weakening PyProtect's "flag credential shapes
  anywhere" design.
- Release v0.1.1 published to dramatis-releases (signed with the
  operator's minisign key, signature verified pre-upload), pins
  updated in configuration.nix, end-to-end GitHub fetchurl install
  check passed.
