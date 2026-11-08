# Dramatis threat model

Maintained answer to "how secure are we from debuggers, VMs, and
everything else". Update this file whenever a component's distribution
or runtime posture changes, and record the change in AUDIT-SUMMARY.md.

## Attacker classes

| Class | Capability | Example |
| --- | --- | --- |
| A1: release downloader | Runs the public artifacts offline, full control (debugger, VM, patching) | Analyst extracting business logic from the GitHub release |
| A2: network peer | Talks to the public API, sees TLS metadata, can replay/mutate requests | Scripted client farming coin earn endpoints |
| A3: local user on the server | Shell on the box, no root | Another service or account on the host |
| A4: server root | Reads `/etc/secrets`, memory, disks | Compromised operator machine |

## Per-surface analysis

| Surface | Distributed? | Primary attacker class | Controls in place | Residual risk |
| --- | --- | --- | --- | --- |
| `platform` (Go backend) | Yes, signed tarball | A1 | garble `-tiny -literals` (symbols + literals obfuscated), stripped buildinfo (module path, dep versions, toolchain all unreadable), static binary, no embedded secrets (PyProtect scan gate), no absolute paths, source-artifact guard in installer | A1 can still decompile to approximate logic; obfuscation raises cost, never prevents |
| memory worker | Yes, inside release tarball | A1 | Nuitka standalone (no `.py` shipped), source-artifact guard, secret scan on sources | Dedicated Nuitka decompilers exist; equivalent cost class to A1 above |
| age sidecars (age-serve, agevision) | No — server only | A3 | Loopback-only binds, no auth by design (never leaves the box), platform degrades safely when they are down | A3 with shell can read anything the service can; out of scope for code protection |
| Web client (JS) | Yes, to every browser | Everyone | By design: no secrets, all money/enforcement logic server-side; Anubis proof-of-work front | Client logic is fully inspectable — accepted, because it holds no authority |
| API surface | Yes | A2 | Session tokens, auth rate limit, device attestation, HMAC'd callbacks, reason-required audited admin mutations, coin overdraw guard | Replay/abuse of earn endpoints — see deferred triggers |
| Server runtime | n/a | A3/A4 | Secrets in `/etc/secrets` (0400), systemd hardening (NoNewPrivileges, ProtectSystem), least-privilege DB roles, separate review/devices/training databases | A4 = game over by definition; code protection is moot for A4 |

## Why there are no anti-debug / anti-VM checks

Anti-debug and anti-VM detection only has value where the *defender*
chooses the runtime. Every artifact we distribute runs on the
attacker's machine (A1), where any check they trip can be patched out
or bypassed by dumping memory. PyProtect's `anti_analysis` is designed
for client-distributed applications; the platform ships no such
client. Adding these checks to server-side components would add false
positives (e.g. operators legitimately debugging their own deployment)
with no security gain.

Triggers to revisit:
- a desktop/mobile client ships proprietary logic → evaluate PyProtect
  `anti_analysis` + `vm` for that client only;
- we ship protected Python that is NOT already Nuitka-covered →
  consider PyProtect's compiler pipeline (it duplicates our Nuitka
  path today).

## Adopted PyProtect components

- `pyprotect.compiler.secrets`: mandatory fail-closed embedded-secret
  scan in `scripts/dramatis/make-backend-release.sh` (credential-shaped
  literals abort the release; vendor/ and .git excluded). Loaded
  standalone (stdlib-only module) from the operator's PyProtect
  checkout, `DRAMATIS_PYPROTECT_SRC` overridable.

## Rejected for now (with reasons)

- PyProtect transport (X25519/Ed25519 app-layer sessions, relays,
  decoys, honey signals): the platform's documented privacy posture is
  "nothing phones home"; relays/honey contradict it. App-layer crypto
  duplicates protections (TLS + Anubis + attestation) unless A2 abuse
  is observed.
- Replacing our Nuitka worker build with PyProtect's compiler:
  equivalent resistance, pure churn.
- Anti-debug/anti-VM in server components: see section above.

## Deferred triggers

1. Earn/coin endpoint replay or scripted abuse that attestation and
   rate limits do not stop → evaluate PyProtect `crypto` sessions for
   those endpoints.
2. Any proprietary code shipped to machines we do not control beyond
   the current release artifacts → re-run this analysis for that
   artifact.

## Verification commands

- Leak check on any shipped binary:
  `go version -m BIN` must print `unknown`; `strings BIN | grep -cF
  github.com/mst/charplatform` must be 0; dependency/type names must
  not appear.
- Release guards: `make-backend-release.sh` fails on secret-scan
  findings, source artifacts in the tarball, or a bad install layout;
  the Nix installer additionally fails on any `.go`/`.py`/`.git` file
  in the archive and verifies the minisign signature before unpack.

## Host monitoring and containment (Aegis)

Scope: detecting compromise of, and insider abuse on, the Dramatis host, and
responding to it without trusting that host. Full design in `docs/AEGIS.md`.

Threats addressed:

- **T1 — root on the host.** Unauthorized `execve`, module/BPF loads, identity
  and persistence-file edits, outbound connections and Tetragon events are
  collected, signed and chained per boot, then pushed off the host. A root
  attacker can stop collection, but an unexplained silence is an alert and
  previously delivered history cannot be rewritten.
- **T2 — compromised authorized account.** `security_audit` mirrors app-side
  actor actions (login failure/success, quarantine, enforcement, role and
  entitlement changes); UEBA flags new sources, first-time privileged actions,
  dormant-account reactivation and volume anomalies; honeytokens cover
  file-level access.
- **T3 — disabling the watcher.** The sensor's allow-list is Ed25519 and fails
  closed; the watcher refuses self-signed or gap-containing chains; nothing on
  the host holds the Tailscale authority used for containment.

Trust boundary: the host holds only a fine-grained, dispatch-only GitHub token
(worst case: spurious containment requests). Cutting public exposure and
expiring the node require the off-host executor's Tailscale OAuth/API secrets.

Accepted residual risk:

- The host can flood/spam dispatches; the workflow validates tier and device
  and requires the termination event to name a known device.
- Loopback watcher storage shares fate with the host; moving the watcher to a
  VPS is a configuration change (`ingest.bind`, TLS/mTLS, relay) and is the
  recommended next step once a second host exists.
- Kernel audit rules include a broad `connect` watch; it is high volume and may
  need narrowing on busy hosts.
