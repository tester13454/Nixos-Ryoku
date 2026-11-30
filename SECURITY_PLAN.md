# Dramatis Security Remediation Plan

Date: 2026-11-06
Target: https://nixos.unicorn-mixolydian.ts.net/

## Status: Phase 1-5 partially applied in source (uncommitted)

### Applied in source
- peerIP: trust XFF from loopback/Tailscale CGNAT, take last entry; tests added.
- stoatcompat.peerIP: same trusted-proxy logic.
- handleAttest: never clears coin_earning_blocked (monitor-grade).
- Registration: CoinEarningBlocked=true (reverted to strong default).
- LV complete: unblocks earning only on verified strict-hash completion.
- handlePutProviderKey: removed outbound Ping (SSRF oracle).
- completeSyncWith: carries decision for correct platform metadata.
- POST /api/review/accounts/role: route-level requireAdmin removed (bootstrap needs authed); handler enforces.
- HSTS + CSP headers added.
- Memory-card character refs validated (400) via CharacterUsableBy.
- Anubis funnel routing fixed; platform port closed on tailnet when Anubis on.
- Registration now sends verification email and withholds session token.
- authed(): email-verification gate added.
- Stoat account-create returns neutral 200 (no 409 oracle).
- PLATFORM_LV_REQUIRE_HASH default changed to true in NixOS module.

### Remaining
- Rebuild/restart platform and NixOS to activate.
- Add invite/CAPTCHA at registration (optional).
- Tighten CSP (remove unsafe-eval if possible).
- Add integration tests for bootstrap, strict-hash, email gating.
EOF