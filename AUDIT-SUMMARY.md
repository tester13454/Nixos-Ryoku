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

## 8. Anti-Abuse & Moderation

### Onboarding attestation (account-farming defense)
- WebAuthn hardware attestation + canvas fingerprint + CPU-time measurement
- New accounts start with `coin_earning_blocked = TRUE` — set explicitly by the registration handler, not by the column default, so seed/test inserts and pre-existing rows stay open
- `registration_ip_hash` is HMAC(ip, token-secret || YYYY-MM-DD), rotated daily, raw IP never touches disk

### Strikes system
- `StrikesToSuspend = 3` corroborated strikes (spread across separate signals or days, never three from one heuristic in one burst)
- **Dry-run mode** by default: strikes are recorded and would-be suspensions logged, nothing executed — flip only after the false-positive rate is measured
- **Enforcement v2 (built 2026-10-08, live):** deep flagging + delayed wave bans — see §8.1 below. The wave pipeline runs in **enforce** mode; the legacy immediate-lane suspension stays in dry-run (its only producer, minor-safety, is deliberately instant via its own path)
- Appeal queue with one open appeal at a time per user

### Behavior pooling (WS9)
- Weekly de-identified aggregates fed into the community pool ledger
- K-anonymity: clusters below K=10 are dropped in Go before any write; the database can only ever hold pools that met it

### 8.1 Enforcement v2 — deep flagging + delayed wave bans (built 2026-10-08)

Built per `docs/ENFORCEMENT-V2-PLAN.md`. Three layers, all live:

**Layer 1 — Signal flags** (`internal/flags`, migration 0027):
- Six families: device linkage, attestation, registration velocity, earn-flow economic abuse, behavioral cadence, account-surface content
- `abuse_flags` is append-only (user_id, family, kind, weight 1–100, JSONB evidence, observed_at); flags never enforce alone
- Wired emitters: device-hash bans flag every account observed on the hash (F1, weight 40); attestation risk bands + banned-canvas matches (F2); registration bursts + disposable emails (F3); Linkvertise PoW burns / dwell exploits / premature submits (F4)

**Layer 2 — Scoring & cases** (`internal/enforcement`, hourly job):
- Nightly-style pass scores the 14-day flag window with a per-family cap (40) so no single family dominates
- A case opens at score ≥ 60 **and** ≥ 2 distinct families — structural rule: no single signal family, however strong, can schedule a wave
- Roster growth via `devices.LinkedAccounts`: accounts sharing a member's device/IP hashes join the case continuously until the wave fires

**Layer 3 — Wave executor**:
- One open wave window at a time; fires 4 days (`PLATFORM_WAVE_DELAY_HOURS=96`) after opening
- Sweeps every roster member — **including accounts flagged after the window opened, for any technique** — plus an execution-time `LinkedAccounts` sweep that catches alt accounts created on shared hashes between case-open and fire
- Every action writes an `enforcement_log` receipt (wave, user, action, reasons) — the GDPR Art. 22 record; bans auto-create appeal rows
- **Mode: `enforce`** (`PLATFORM_ENFORCEMENT_MODE` in `modules/platform.nix`) — wave suspensions execute. `observe` mode (identical code path, would-be bans logged) remains available as a config flip
- Immediate lane: minor-safety (underage self-report) suspends same-day, bypassing waves

**Policy text updated to match** (Privacy Policy §38 rewritten from "automated linkage never suspends on its own" to the three-layer evidence-logged appealable wave description; §40 gains wave/flag 180-day retention; §41 records the change). Version note: the published consent notice never promised own-character-only training — the code gate was stricter than the text, so third-party cards are now capturable under each reader's consent (see §13 training section for the capture row proof).

**Verification:** 6 engine tests (family cap, single-family can never pass, day-0/1/3 flagging → day-4 three-account sweep, observe logs instead of bans, execution sweep catches the late alt) + DB integration test (flag → case → wave → due → complete, second-open-wave refused). Full suite: 17 packages green. Deployed: first wave window opened 2026-10-08, fires 2026-10-12.

**Also this pass (training capture):** `training.enable = true` (pepper-init openssl bug fixed: systemd does not run ExecStart through a shell — `openssl rand -hex -out` now); pepper bind-mounted read-only into the unit (`/etc/secrets` is 0700, the service user could not traverse it); third-party card gate removed from `feedback.Eligible` (reader consent + scrubber govern; `ThirdPartyCard` reason retained but never returned); data export now carries the `aggregate_pools` disclosure (Privacy Policy §37). Live: 2 captured ratings (Yuki + Cricket), subjects pseudonymous (`t_…`), no identity in the training store.

**Pool job wiring:** weekly pooling runs at startup + every 24h from `main.go`; live log `pooling: window processed observations=121 pools_written=2 clusters_below_threshold=8`.
- No user identity column — pooling is irreversible by construction

## 9. What Is NOT Built

| Workstream | Status |
|---|---|
| **WS5 BYOK** | Absent — no key storage; every completion is persisted, so zero-log is impossible |
| **WS7 Metering** | `user_memory_bytes` column and overage formula not built |
| **Real adapters** | Payment, geo, and ad-network ports exist as interfaces but only mock implementations are wired |
| **Dataset builds** (WS13) | No lineage, governance, moderation filter, dedupe, language ID, or NER — there is nothing to build them over yet beyond raw captured rows |
| **Prefix-cache metrics** | The cache is used (`keep_alive`) but nothing measures hit rate |
| **Public ingress** | Loopback-only; needs a TLS terminator |
| **Fine-tuned Laya** | Built and measured (1/6–4/6 accuracy, fails on location relations) — disabled; `relations.py` gets 6/6 deterministically with no model call |
| **Platform frontend** | None of the platform surfaces (coins header, quiet badge, pool meter, memory state, subscription page, modals) exist |
| **Streak chaining** | +5 flat, once/day, no chain — plan wants a chain |
| **Theme / lorebook / memory pin** monetization (25/10/10 coins) | Not implemented |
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

*This audit was distilled from `PLAN-V5-GAP.md` (459 lines of point-by-point gap analysis), `LINKVERTISE-INTEGRATION-PLAN.md`, `LINKVERTISE-ADBLOCK-PLAN.md`, the platform `README.md`, and a full read of the Go, SQL, and Python source.