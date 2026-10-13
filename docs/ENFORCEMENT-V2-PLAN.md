# Plan: Enforcement Pipeline v2 — Deep Flagging + Delayed Wave Bans

*Status: plan for review. Nothing in this document is built yet.*
*Grounded in: `AUDIT-SUMMARY.md` §8/§9, the current `moderation.go` /
`attest` / `devices` code, migrations 0023–0026, and outside research
(Fingerprint's layered-detection write-up, anti-cheat ban-wave practice
from VAC/Vanguard/EFT communities, GDPR Art. 22 automated-decision
constraints).*

---

## 0. What exists today (the starting point)

| Piece | State |
|---|---|
| Strikes + suspension | `account_strikes`, 3-corroborated-strikes rule, `suspendAccount()` revokes sessions + bans device/IP hashes |
| Dry-run | `PLATFORM_SUSPEND_DRYRUN=1` hard-set in `modules/platform.nix`; `suspendAccount` logs and skips |
| Signals | ONE family: age self-report regexes on usernames/display names. Attestation score exists (risk_score, failed checks) but is not a strike source |
| Linkage | `devices.LinkedAccounts(hashes)` exists — returns opaque account ids seen on banned hashes — but is called by nothing |
| Flag storage | None. Strikes are the only record, written only at strike time |
| Waves | Nothing. Enforcement is immediate-at-3-strikes |

## 1. Target design (what the user asked for)

1. **Dry-run OFF** — bans execute.
2. **Fully automatic** — no human in the loop for the mechanical steps;
   corroboration rules + appeal rights are the safeguards instead.
3. **Deep flagging** — many independent signal families, each producing
   *flags* (observations), not immediate strikes.
4. **Delayed wave bans** — flagged accounts are silently observed for an
   observation window (days). When the wave fires, everyone flagged —
   **including accounts flagged after the wave started, even for a
   different technique** — is swept if they meet the wave's criteria.
   *Example from the request:* A flagged day 0; wave scheduled day 4;
   B and C flagged day 1 for the same technique; D flagged day 3 for a
   *different* technique → all four sweep on day 4.

### Why waves work (research summary)

- **Anti-cheat practice (VAC, Vanguard, EFT, R6):** delayed waves deny
  cheat developers a fast feedback loop — they can't A/B test whether a
  new cheat version is detected. Blind windows raise attacker cost; the
  Birmingham Black Hat 2025 research frames anti-cheat success as cost
  imposition, not prevention.
- **Layered detection (Fingerprint):** no single signal is decisive.
  Score = device linkage + velocity + behavioral signals combined;
  multiple weak signals corroborate one strong one.
- **Legal constraint (GDPR Art. 22 / UK GDPR):** a solely-automated
  decision with legal effect requires safeguards. Our mitigations:
  (a) every automated outcome is appealable to a human (§20 of our
  policy already promises this), (b) every decision is logged with its
  reasons, (c) the *majority* of suspensions rest on hard evidence
  (shared banned device hashes), not probabilistic scores alone.
  The Privacy Policy §38 language ("automated linkage never suspends on
  its own") must be amended in the same pass — see §7 of this plan.

## 2. Architecture: three layers

```
Layer 1  SIGNALS   → emit flags (append-only observations, no action)
Layer 2  SCORING   → nightly job scores flagged accounts, opens cases
Layer 3  ENFORCE   → wave executor bans whole case rosters on schedule
```

### Layer 1 — Signal families (the "more in-depth flagging")

Each family is a Go file under a new `internal/flags` package emitting
`Flag{Account, Family, Kind, Weight, Evidence, ObservedAt}`. Flags are
append-only rows — never deleted, only aged out (retention 180d per
policy §38).

| # | Family | Signals | Weight hints |
|---|--------|---------|--------------|
| F1 | **Device linkage** | account shares a device/IP hash with a *banned* account; hash banned *after* account creation (evasion signature); account created on a hash later banned ≥2 times | strong: 40 (direct banned-hash contact), 25 (same cluster, second-hand) |
| F2 | **Attestation** | risk_score bands, failed check families, canvas matches to banned canvas hashes, hw_concurrency anomalies, headless markers | 5–20 per failed family |
| F3 | **Registration velocity** | N accounts per salted-IP-hash per day (salt rotates daily; correlation across days impossible by design — velocity is per-day only), disposable-email domain hits, invite-chain farming | 3–15, saturating |
| F4 | **Economic** | earn-flow abuse: PoW single-strike burns, premature submits, dwell-timer exploits, reward/turn ratio outliers, checkpoint-farming cadence | 5–15 each, rolling 7d window |
| F5 | **Behavioral** | session cadence regularity (bot-like), zero-typo high-rate messaging, identical message skeletons across accounts | 5–10, needs corroboration to matter |
| F6 | **Content** | existing age self-report regexes (kept, but now producing *flags* not instant strikes), AUP hits from moderation | as today |

Rules that keep false positives survivable:
- **No single family can suspend.** The wave executor requires a case
  score built from ≥2 distinct families (hard floor, not a weight).
- F5 (behavioral) alone can never reach the floor even combined with
  another F5-kind flag from a different account pair.
- Every flag carries raw `Evidence` (JSONB) so an appeal reviewer can
  see exactly why.

### Layer 2 — Scoring & cases (nightly job)

New `internal/enforcement` package + job loop (same pattern as
`pooling.Run`):

1. Pull flags in window (rolling 14d).
2. Score each account: `score = Σ weights`, with per-family caps so one
   noisy family can't dominate (cap 50% of floor+margin).
3. Score ≥ **CaseFloor (default 60)** AND ≥2 distinct families → open an
   `enforcement_case` with a roster snapshot.
4. Case grows while new flags arrive: every linked account (via
   `devices.LinkedAccounts` on the case's device hashes) is added to the
   roster with its own score. **Accounts keep joining until the wave
   fires** — this is the D-caught-on-day-3 property.
5. Case states: `gathering → scheduled → executed → (partial: review)`.

### Layer 3 — Wave executor

- One **open wave window** at a time (`enforcement_waves` row):
  `opened_at`, `fires_at = opened_at + WaveDelay (default 4 days)`,
  `case_ids[]`.
- At `fires_at` the executor bans every roster member whose score was
  ≥ floor at any point during the window (score history kept per case).
- **Late joiners:** an account flagged during the window joins the open
  case immediately (any family), so D on day 3 sweeps on day 4.
  Cross-technique is inherent: waves are per-window, not per-technique.
- Wave execution reuses `suspendAccount` (sessions, attestation flag,
  device/IP bans) with one addition: `LinkedAccounts` sweep at execution
  time — anyone sharing a roster member's hashes joins the ban, closing
  the "made a new account the day before the wave" hole.
- **Immediate-lane exception:** age self-report / CSAM-adjacent /
  minor-safety flags bypass waves and suspend same-day (policy §21
  obligation; delaying those is not defensible).

## 3. Config & dry-run

```
PLATFORM_ENFORCEMENT_MODE = observe | enforce     (default enforce; waves auto-approved)
PLATFORM_WAVE_DELAY_HOURS = 96                    (4 days; the one tunable)
PLATFORM_IMMEDIATE_LANE   = underage_self_report  (comma list)
```

`PLATFORM_CASE_FLOOR` / `PLATFORM_MIN_FAMILIES` were removed as env
knobs: the case floor (60) and family floor (2) are code constants in
`internal/enforcement`, because no deployment should be able to
configure a single-signal ban. `PLATFORM_SUSPEND_DRYRUN` remains only
as an emergency kill-switch for the immediate lane.

`modules/platform.nix`: replace the single `PLATFORM_SUSPEND_DRYRUN=1`
with `PLATFORM_ENFORCEMENT_MODE` (env → `cfg.EnforcementMode`).
`observe` = today's dry-run semantics for everything including waves;
`enforce` = real bans. Ship in observe, watch one wave cycle, then flip —
the flip is a one-line config change + rebuild, which is the whole
reason the mode is a config value and not a code edit.

**Per request, the destination is `enforce`** — the plan below schedules
the flip, but the first wave still runs in observe so the scorer can be
sanity-checked against real data before it has ban power.

## 4. Schema (migration 0027)

```sql
CREATE TABLE IF NOT EXISTS abuse_flags (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    family      TEXT NOT NULL,          -- F1..F6
    kind        TEXT NOT NULL,          -- family-specific
    weight      SMALLINT NOT NULL,
    evidence    JSONB NOT NULL DEFAULT '{}',
    observed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ON abuse_flags(user_id, observed_at);

CREATE TABLE IF NOT EXISTS enforcement_cases (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    status      TEXT NOT NULL DEFAULT 'gathering',
    score_peak  INT NOT NULL DEFAULT 0,
    opened_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at   TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS enforcement_case_members (
    case_id     UUID REFERENCES enforcement_cases(id),
    user_id     UUID REFERENCES users(id) ON DELETE CASCADE,
    joined_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    score_at_join INT NOT NULL,
    families    TEXT[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (case_id, user_id)
);

CREATE TABLE IF NOT EXISTS enforcement_waves (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    opened_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    fires_at   TIMESTAMPTZ NOT NULL,
    status     TEXT NOT NULL DEFAULT 'open',   -- open|executed|cancelled
    executed_at TIMESTAMPTZ,
    banned_count INT
);

CREATE TABLE IF NOT EXISTS enforcement_log (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    wave_id UUID, user_id UUID, action TEXT, reasons JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

`enforcement_log` is the Art. 22 receipt: every suspension records the
wave, the families, the flags behind it.

## 5. Build order (each step independently shippable)

| Step | Deliverable | Tests |
|---|---|---|
| 1 | `internal/flags` package: Flag type, emitter interface, F1/F2/F3 emitters (highest-signal first), `abuse_flags` store methods | unit tests per emitter; DB integration test |
| 2 | Scoring job: nightly scoring, family caps, case opening | score math table tests; case-opening integration test |
| 3 | Case membership growth via `devices.LinkedAccounts` | two-account shared-hash test → both join case |
| 4 | Wave schema + executor in `observe` mode (log-only) | wave timing test incl. day-3 joiner → day-4 sweep (observe) |
| 5 | F4/F5/F6 emitters | per-family tests |
| 6 | `enforce` mode + `LinkedAccounts` sweep at execution | integration test: late-created alt account on shared hash sweeps |
| 7 | Flip config to enforce; monitor first real wave | journal queries, appeal-rate watch |
| 8 | Policy §38/§40 text update (automated wave language + wave-flag retention) | — |

Steps 1–4 are the core (~all of the semantics); 5–6 add depth and teeth;
7 is a config flip; 8 is text.

## 6. The user's example, walked through the design

- Day 0: A flagged (F1: device hash later banned, w=40) → scoring job
  opens case W-1 (score 40… below floor alone, but F2 attestation flags
  add 25 → 65 ≥ floor, 2 families ✓), wave window opens, fires day 4.
- Day 1: B, C flagged for the same technique → both join case W-1.
- Day 3: D flagged for a *different* technique (F4 economic, w=45+)
  → D also joins W-1 (cross-technique membership is the point).
- Day 4: executor fires → A, B, C, D + anyone sharing their device/IP
  hashes via `LinkedAccounts` sweep. Late-joiner D is inside because
  membership closed at fire time, not at case-open time.

## 7. Policy / legal alignment

- Privacy Policy §38 currently says "automated linkage never suspends on
  its own". Wave enforcement changes this. Amendment (same pass as
  step 8): linkage-fed *waves* suspend automatically, but every
  automated suspension (a) carries its evidence in `enforcement_log`,
  (b) is appealable, and (c) the appeal route is stated in the
  suspension notice. Retention table §40 gains wave/flag rows (180d).
- Immediate lane stays for minor-safety — that was already instant and
  stays instant.
- Appeals table already exists; wave bans create appeal rows
  automatically (`status='open'`) so the queue is pre-populated.

## 8. What this plan deliberately does NOT do

- No shadowbanning/damage-cloaking (Ricochet-style fake data): opaque
  and hostile to our appeal promise. Observation window is the honest
  version of the same idea.
- No cross-day IP correlation: the daily salt rotation is a privacy
  feature we are not breaking; velocity stays per-day.
- No per-technique waves: one open window, all techniques feed it —
  simpler and matches the requested D-catches-D-property.
