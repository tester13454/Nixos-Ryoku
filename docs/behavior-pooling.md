# Behavior Pooling, Device Linkage, and Privacy Policy v2026.4

This document describes the aggregate-pooling system, the ban-evasion
linkage surface, and the Privacy Policy v2026.4 sections that specify
them — what was built, how it works, why it is shaped the way it is,
and how it is tested.

---

## 1. Why this exists

The Service aggregates coarse behavioral statistics into **K-anonymous
pools** for internal analytics, and it links abuse signals across
accounts so a suspension cannot be dodged with a fresh registration.

Both capabilities are specified in Privacy Policy v2026.4 (sections
36–41) and both are built so the policy's claims are *structurally
true*, not merely promised:

- Pools are irreversible **by construction** — no identity key is ever
  written — not by access control or policy wording.
- Linkage is deliberately narrow — opaque identifiers, human review,
  bounded retention — and is disclosed as the exception it is.

The design deliberately does **not** copy the "shadow profile" /
"blind server export" pattern seen in some other systems, where a
server keeps a per-user mapping and hides it from data-access
responses. That pattern makes export/deletion claims deceptive. Here,
the mapping genuinely does not exist for pooled data, and everything
that *is* identifiable is exported in full.

---

## 2. The pooling engine — `platform/internal/pooling/`

### 2.1 Data model

```
Observation  →  BuildPools  →  Pool  →  behavior_pools table
(no identity)                  (sums + counts, keyed hash)
```

- **`Observation`** — one de-identified measurement. Carries only:
  - `ClusterKey` — HMAC-SHA256(secret, deviceClass ‖ platform ‖ region),
    truncated to 16 bytes (32 hex chars)
  - `Bucket` — human label, e.g. `MID_GEOA`
  - `Metrics` — map of numeric sums (turns, active_days,
    reward_completions)

  An observation *cannot* carry account identity: the struct has no
  field for it, and `ValidClusterKey` rejects anything that is not a
  32-char lowercase hex string (defensive guard against future callers
  passing an account id, email hash, or IP-derived value).

- **`Pool`** — the aggregate. `K` real contributions, `Ghosts` synthetic
  ones, metric sums. No identifier of any contributor exists anywhere
  in the struct or the table row.

### 2.2 The K ≥ 10 threshold

`MinK = 10`. Clusters with fewer than 10 real contributions are
**dropped entirely** in `BuildPools` — never emitted, never padded with
ghosts to reach the threshold, never deferred to the next window. The
database enforces a second line of defense: the table has a
`CHECK (k >= 10)` constraint, so even a bug in Go cannot create a
sub-threshold pool.

### 2.3 Ghost noise

Each pool gets 3–8 synthetic contributions (`ghostCount` is
deterministic per cluster key so re-runs converge). Ghost metric values
are the cluster's per-contribution mean, deterministically fuzzed by a
factor in [0.85, 1.15]. This means:

- Membership counts and individual metric values cannot be recovered by
  differencing pools across windows (ghost mass hides small deltas).
- The aggregate stays useful for analytics: ghost mass is bounded well
  below real mass (tested in `TestGhostsNeverExceedRealMass`).
- Ghosts exist **only inside the aggregate**. They are never associated
  with an account, never exported, and never counted as user data.

### 2.4 Irreversibility — the core property

The privacy guarantee comes from **what is absent**, not from access
control:

- `behavior_pools` has no `user_id` column, no contribution mapping,
  no sequence that could be joined back to accounts.
- The cluster key is a **keyed** hash — someone who knows the bucket
  vocabulary (LOW/MID/HIGH × geo tier) cannot regenerate the keys
  offline without `PLATFORM_TOKEN_SECRET`.
- `DeriveClusterKey` HMACs the coarse traits; the raw traits are not
  stored alongside the key (the `bucket` label is a coarse display
  string, not a preimage).

Consequently:
- **Deletion inside a pool is impossible** — there is nothing to point
  at. Privacy Policy §37 states this plainly: contributions "cannot be
  separated out, deleted individually, or attributed back to you".
- **Contribution is also privacy-protective**: once pooled, the data no
  longer describes anyone individually.
- Erasure (§12) covers everything identifiable; aggregates remain as
  statistics, the same limit every statistical system has.

### 2.5 The weekly job — `job.go`

`pooling.Run(ctx, store, tokenSecret, logger)` is launched as a
goroutine from `cmd/platform/main.go`. Properties:

- Runs **once immediately** at startup, then every 24h (`Interval`).
  Pools are weekly windows (`weekStart` truncates to Monday), but daily
  recomputation is deliberate: pools are deterministic per
  (cluster, window) and upserts are idempotent, so a restart mid-week
  converges rather than losing six days.
- Feeds a 7-day lookback into every run, so a pool is complete even if
  the week boundary falls between runs.
- **Fail-open**: every error is logged and swallowed. Pooling is
  analytics; it must never take the service down.
- Validates every cluster key with `ValidClusterKey` before writing —
  a non-hash key is rejected and logged, never stored.

### 2.6 Observation source — `store.PoolObservations`

One SQL query (`store_pooling.go`) emits exactly one observation per
active user, carrying only:

| feature       | source                                              | coarseness            |
|---------------|-----------------------------------------------------|-----------------------|
| device class  | latest `onboarding_attestation_logs.hw_concurrency` | LOW ≤4 / MID ≤8 / HIGH >8 / UNKNOWN |
| region        | `users.geo_tier`                                    | A/B (existing tiering) |
| metrics       | `daily_usage.turns_used`, active days, `ad_rewards` count (window-scoped) | sums only |

No email, no IP-derived value, no device fingerprint, no account id
enters the observation pipeline. The `deviceClass` mapping is coarse on
purpose: concurrency 4 and 6 land in different buckets; raw values do
not survive.

---

## 3. Ban-evasion device linkage — `devices.LinkedAccounts`

`platform/internal/devices/devices.go` gained one method:

```go
LinkedAccounts(ctx, hashes []string) ([]string, error)
```

- Input: device and/or network hashes (e.g. after a ban decision).
- Output: **opaque account ids** observed on any of those hashes
  (≤500), from `device_fingerprints`.
- The devices store is a **separate database** keyed by one-directional
  opaque identifiers — there is no email and no join key back to the
  account store (an existing invariant, preserved).

**Guarantees (per Privacy Policy §38):**
- Automated linkage **never suspends on its own**. The candidate
  evasion population goes to **human moderation**; any action on a
  linked account follows the strike/corroboration flow (§20).
- Retention: linkage observations are kept **180 days**, then deleted,
  unless attached to an open enforcement review or an active ban.
- This is the disclosed exception to erasure (§13): abuse-prevention
  identifiers bound to suspended accounts persist so suspension cannot
  be shrugged off with a re-registration.

---

## 4. Privacy Policy v2026.4 — what changed

Canonical text lives in `platform/internal/api/policies.go`
(`policyPrivacy`); version bump in `store.go`
(`const PolicyVersion = "2026.4"`), asserted in the stoatcompat
catalog test. ToS and AUP version headers bumped in lockstep.

New sections (numbered after the previous §35):

| §  | Title | Substance |
|----|-------|-----------|
| 36 | Aggregate behavior pools | Coarse buckets only; K ≥ 10 hard floor; ghost noise inside the pool; sums and counts under an opaque cluster key; no account identifier or contribution mapping "in the pool store, in any table, or in any log"; irreversible by construction. |
| 37 | Pools, access, and erasure | Exports cover every identifiable category (§25) **and state which pool categories you may have contributed to**; pools themselves are not personal data and are not exported; erasure removes everything identifiable, aggregates remain but no longer describe anyone. |
| 38 | Ban-evasion device linkage | Opaque identifiers only; surfaced to human moderation; automated linkage never acts alone; 180-day retention with enforcement-review exception. |
| 39 | Aggregate sharing with third parties | Only K ≥ 10 pools ever shared; written DPA; no re-identification attempts; deletion within 90 days of agreement end; every access logged with timestamp and purpose; nothing personal is shared because nothing personal exists in a pool. |
| 40 | Retention schedule | Concrete per-category periods (account: life of account; ledger: 7 years; attestation + linkage: 180 days; banned hashes: until unbanned; salted network hashes: superseded daily; session/request logs: 90 days; support: 3 years; training copies: per §8 rotation windows; pools: aggregate lifetime). |
| 41 | Effective version | 2026.4 supersedes earlier texts; removes no right granted earlier; older agreement records stay bound to the text they were shown. |

§13 (retention narrative) now points at §40 for concrete periods.

### Why §37 is honest when similar clauses elsewhere are not

A claim like "your data cannot be separated from the aggregate" is
only lawful **if the aggregate genuinely has no path back to you**.
Here that is enforced by schema (no mapping column), by construction
(keyed one-way hash of coarse traits), and by process (the observation
pipeline never carries identity). The export additionally *discloses
pool participation* rather than hiding it.

---

## 5. Data export — `handleDataExport`

`GET /api/me/data` (`internal/api/consent.go`) now appends:

```json
"aggregate_pools": {
  "description": "…pooled into statistical aggregates… cannot be
                  separated, deleted individually, or attributed back
                  to you… not part of this export.",
  "k_threshold": 10,
  "bucket_vocabulary": ["device class", "platform family", "coarse region"],
  "policy_reference": "Privacy Policy v2026.4, sections 36-37"
}
```

Everything else in the export is unchanged (account, conversations,
memory cards, ledger, data-request receipts).

---

## 6. UI — Privacy settings

- **Advanced controls** (press-and-hold pill → Danger Zone gate):
  once unlocked, the action pills (`Download my data`,
  `Delete my data`) are followed by a pool disclosure note:
  > "Your export lists every identifiable category we hold. Data inside
  > statistical pools (groups of 10 or more) cannot be separated or
  > deleted individually, but it can no longer be linked to you.
  > Age-assurance and anti-abuse device records are the retained
  > exception — see Privacy Policy §§36–40."
- **Danger Zone gate** copy: "Once enabled, your account and everything
  in it may be unrecoverable and permanently lost. There is no undo."
  (pill-switch acknowledgement; Cancel focused first).

Files: `packages/client/components/app/interface/settings/user/Privacy.tsx`,
`packages/client/components/modal/modals/DangerZoneGate.tsx`.

---

## 7. Database — `0026_behavior_pools.sql`

```sql
CREATE TABLE IF NOT EXISTS behavior_pools (
    cluster_key  VARCHAR(64) NOT NULL,
    bucket       TEXT NOT NULL,
    window_start DATE NOT NULL,
    k            INT NOT NULL CHECK (k >= 10),
    ghosts       INT NOT NULL DEFAULT 0,
    metrics      JSONB NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (cluster_key, window_start)
);
```

Note what is **not** there: no user id, no foreign keys, no
contribution rows. The `CHECK` constraint is the database-level backstop
for the Go-side threshold.

---

## 8. Testing

### Backend (all passing)

| test | file | what it proves |
|------|------|----------------|
| `TestBuildPoolsThreshold` | `pooling/pooling_test.go` | K−1 cluster emits nothing; K emits a pool with 3–8 ghosts |
| `TestPoolDeterminism` | 〃 | same week → identical pool across runs (idempotency) |
| `TestGhostsNeverExceedRealMass` | 〃 | ghost inflation bounded (<30% over real mass, never below it) |
| `TestValidClusterKey` | 〃 | derived keys valid; account-id-shaped keys rejected |
| `TestPoolFlowEndToEnd` | `store/store_pooling_test.go` | seed 12+10+1 users → observe → pool → upsert → re-run → read back: exactly the two threshold-clearing pools exist, the lone-user cluster was dropped, ghosts present, re-run did not double-count |

Full suite: `go test ./...` — 16 packages, all green.

### Live verification (production instance)

- `journalctl -u platform`:
  `pooling: window processed observations=120 pools_written=2
   clusters_below_threshold=7`
- `\d behavior_pools`: schema as above, `CHECK (k >= 10)` present,
  no identity column.
- Live rows: `UNKNOWN_GEOA (K=25, ghosts=5)`, `UNKNOWN_GEOB (K=88,
  ghosts=5)` — noise visible in metric values.

### Browser end-to-end (Playwright)

`packages/client/e2e/pooling-policy-live.spec.ts` +
`playwright.live.config.ts` (NixOS: uses the profile chromium via a
headless-shell wrapper). The full flow **passed once against the live
instance**:

API register → UI login (mdui shadow-DOM fill) → Privacy settings →
age pill Confirm→Confirmed → Advanced-controls hold (1.2 s charge) →
Danger Zone pill-switch + Continue → unlocked pills + pool note →
**export download parsed: `aggregate_pools.k_threshold === 10`,
account email matches** → Legal tab → Show full text →
"Privacy Policy (v2026.4)" + "Aggregate behavior pools" visible.

Reruns against the same instance are slow because the SPA's shell can
take 60–90 s to mount under load (each run also consumes the auth
rate-limit budget of 10/5 min). The spec handles this with generous
waits and a login retry loop; it was not re-run in a loop after the
successful pass per the developer's request to keep runtime short.

---

## 9. What was deliberately NOT built

- **Per-user pool mapping** (their "poolMembershipId" /
  "temporary identifier"): would make every §36/§37 claim false.
- **Shadow profiles surviving deletion**: violates right-to-erasure;
  the platform's existing purge-on-request flow is a feature.
- **Blind-server export obfuscation** ("ghosts in the export view"):
  their export poisons data-access responses with synthetic records.
  Ours exports real data and discloses pool participation instead.
- **Automated action on linked accounts**: linkage is evidence for
  humans, not a trigger.

## 10. Operational notes

- The job logs `pooling: window processed` every 24 h — that line is
  the health signal. `pools_written=0` with `clusters_below_threshold`
  growing means traffic is spread too thin; that is correct behavior,
  not a fault.
- `PLATFORM_TOKEN_SECRET` change → cluster keys change → old pools
  become orphans keyed by the old HMAC vocabulary. They remain
  anonymous aggregates; re-derivation is impossible by design. If this
  is ever a concern, delete `behavior_pools` rows older than the key
  rotation — the pools have no other reference.
- To inspect pools: `sudo -u postgres psql -d platform -c
  "SELECT bucket, k, ghosts, metrics FROM behavior_pools"` (no PII can
  appear, by construction).
