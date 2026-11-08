# Aegis — off-host security watcher

Aegis watches the Dramatis host for compromise and insider abuse. It is built
around one rule: **the host under suspicion must not hold the authority to
clear itself.** Sensors only ever push signed, hash-chained batches outward;
the watcher stores them append-only and only *requests* containment. The
credentials that can cut public exposure or expire the node live in the
off-host executor (GitHub Actions), never on the host.

## Data flow

```
journald ─┐
auditd ───┤
Tetragon ─┼─> sensor ── signed batch (Ed25519, hash chain, seq) ──> watcher
app audit ┘                │                                   (SQLite, append-only)
security_audit (Postgres) ─┘                                        │
                                                                    ├─ JSON rules
                                                                    ├─ statistical anomaly
                                                                    ├─ UEBA baselines
                                                                    └─ risk → tier
                                                                         │
                                        Matrix / Discord alerts <────────┤
                                        signed checkpoints ──────────────┤
                                                                         ▼
                                             containment *request* ─> GitHub Actions
                                                                    ├─ tier1: cut Funnel
                                                                    └─ tier2: expire node
```

The sensor's chain is per boot: `seq` restarts at 1 on a new `boot_id`, and
each batch commits to the previous batch hash. The watcher rejects gaps,
rewrites, and self-signed batches (`allowed_pubkeys` / the sensor key file).
The relay path is wire-compatible with PyProtect's PYRL v1 relay
(`security/aegis/relay.py`), so batches can traverse pinned multi-hop relays
without the watcher address being known to the sensor.

## What is collected

| Source | Signal |
| --- | --- |
| journald | auth/service events, platform admin log lines, high-priority units |
| auditd | `execve`, `connect`, `ptrace`, `bpf`, module load, identity/cron/systemd watches |
| Tetragon (optional) | process exec, network connect, file opens (honeytokens) |
| integrity | hashes/modes of `/etc/{passwd,shadow,sudoers,ssh,...}`, cron/systemd, kernel module and BPF program sets |
| app audit (Postgres) | `security_audit` rows: logins, sessions, role changes, enforcement, quarantine, entitlements, coins, strikes, appeals |
| app audit (JSONL) | optional `security_audit`-shaped stream from the platform |

Redaction happens in the sensor before signing: credential-shaped values are
dropped, secret-looking key names are replaced, sensitive file *contents* are
HMACed with a per-host salt, and raw identifiers are replaced with salted
hashes. The watcher never needs the salt.

## Detection and risk

- **Rules** (`security/rules/*.json`) are data, not code: field matchers with
  `all`/`any`/`not`, regex/`in`/`gte`, ATT&CK tags and weights.
- **Statistical** (`anomaly.py`): decaying rarity of exec edges, destinations,
  actions and actor-action pairs; first-order sequence surprisal; robust z
  scores for argv length and entropy.
- **UEBA** (`ueba.py`): per-actor source, hour-of-day, privileged-action and
  volume baselines; new source, new privileged action on a fresh account,
  dormant reactivation, impossible travel (when the app supplies it).
- **Risk** (`risk.py`): signals combine by saturating union, decay with a
  30-minute half-life, and map to tiers:
  - `tier1_edge` at risk ≥ 40 — cut public Funnel exposure.
  - `tier2_node` at risk ≥ 75, any critical rule, or a honeytoken — expire the
    tailnet node.

A missing sensor is itself a signal (`silence_seconds`, default 120): no
heartbeat/heartbeat gap escalates as if the sensor were killed.

## Containment

`modules/aegis.nix` writes `containment.github` (dispatch-only token,
repository, event type) and the host→device map. On a qualifying assessment
the watcher POSTs a `repository_dispatch` (`aegis-contain`) and records a
signed verdict. `.github/workflows/aegis-containment.yml` is the only actor
with the Tailscale authority:

- **tier1_edge** — joins the tailnet as `tag:aegis-executor`, resets
  Funnel/serve on the node over Tailscale SSH, holds for 10 minutes, then
  restores the upstream. A newer dispatch (e.g. tier2) cancels the pending
  restore through workflow concurrency.
- **tier2_node** — calls the Tailscale admin API to expire the node. Re-auth
  is manual; treat the host as lost.

The executor needs the tailnet ACL to allow SSH from `tag:aegis-executor` to
the monitored node as root, e.g.:

```json
{
  "grants": [
    {
      "src": ["tag:aegis-executor"],
      "dst": ["tag:dramatis"],
      "ip": ["*"]
    }
  ],
  "ssh": [
    {
      "action": "accept",
      "src": ["tag:aegis-executor"],
      "dst": ["tag:dramatis"],
      "users": ["root"]
    }
  ]
}
```

Secrets the executor needs: `TS_OAUTH_CLIENT_ID`, `TS_OAUTH_SECRET`,
`TS_API_KEY`, `AEGIS_AUDIT_WEBHOOK`. The host holds only the fine-grained
dispatch token (worst case: spurious dispatches), never a Tailscale key.

## Matrix and Discord

- Discord is the off-host witness: a write-only webhook, so nothing on the
  host can read history back.
- Matrix (`modules/aegis-matrix.nix`) is the persistent on-host alert room.
  Synapse is tailnet-only, federation off, registration off, loopback plus
  `tailscale0:8008`. It is a convenience channel, **not** a witness: if the
  host is lost, so is the room. Its secrets come from
  `/etc/secrets/aegis/matrix-secrets.yaml`; nothing secret is rendered into
  the Nix store.

## Enabling

`my.features.dramatis` (or `my.features.aegis`) turns on the sensor, watcher,
audit rules and the read-only `aegis_reader` DB role. The watcher's config
allow-list starts empty and is populated from
`/var/lib/aegis/sensor-ed25519.pub`, which `aegis-sensor-key.service`
publishes. To accept remote sensors, add their base64 Ed25519 keys to
`myAegis.allowedPubkeys`.

```nix
myAegis = {
  alerts.matrix.enable = true;
  alerts.matrix.roomId = "!room:example";
  containment.github = {
    enable = true;
    repository = "owner/aegis-releases";
  };
  devices.dramatis = "nABCDEF123";
};
```

## Operations

- Alerts: `/var/lib/aegis-watcher/alerts.jsonl`; checkpoints:
  `/var/lib/aegis-watcher/checkpoints.jsonl` (signed, also mirrored to the
  alert channel when configured).
- Database: `/var/lib/aegis-watcher/aegis.db` (append-only triggers).
- Baseline training: `aegis-train /var/lib/aegis-watcher/aegis.db
  /var/lib/aegis-watcher/baseline.json` replays stored events and writes a
  warm start; the watcher loads it on next start.
- Release: `scripts/aegis/make-aegis-release.sh` produces a signed source
  tarball plus a Nix config template for a watcher VPS.

## Known limits

- A root attacker can stop the sensor, corrupt the local spool, or kill the
  watcher. What they cannot do is forge history already delivered, rewrite the
  off-host alert record, or lift containment. Sensor silence is therefore
  escalated, not ignored.
- Tier 1 restores the *same* upstream; if the platform's Funnel target moves,
  set `AEGIS_UPSTREAM` as a repository variable.
- The watcher's own SQLite file is local. For a genuinely off-host watcher, run
  `aegis-watcher` on a separate VPS and point sensors at it via TLS + mTLS;
  the protocol and key model do not change.
