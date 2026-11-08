# Guardian — child accounts, limits, and the owner's view

Guardian is the owner-side control plane for accounts on this machine that
are not the owner. It gives you:

- **separate accounts** — each child is a real Linux user with their own
  home (0700), own keyring, own dbus session, own flatpak, own nix
  profile, and their own curated app set (`home/<child>.nix`)
- **seamless switching** — a keybind moves the seat to the other
  account's *live* session: no logout, no greeter, no password, and their
  apps keep running
- **limits** — a daily screen-time budget, an optional curfew, per-app
  budgets, and a domain block list
- **visibility** — screen time and most-used apps per account, in a
  loopback web dashboard and a CLI

The whole thing is **one toggle**: `my.features.guardian = true` in
`hosts/<host>.nix`. Off means nothing is created — no accounts, no
daemon, no policy file, no dashboard.

## Quick start

```bash
sudo ./scripts/guardian-setup.sh kid 2h      # password + hash + home template
# paste the printed block into hosts/<host>.nix under my.guardian.children
cp home/child.nix home/kid.nix                # then edit their app set
sudo nixos-rebuild switch --flake ~/nixos#<host>
```

The child logs in at the SDDM greeter with the password the script
printed. After that, switching is the keybind.

## Switching (the friction part)

`SUPER + SHIFT + S` → `guardian switch` → the seat moves to the other
account's live session.

Why this and not the greeter's "switch user":

- logind's session activation is literally `chvt()` — sub-second, and
  the outgoing session is *paused*, not destroyed. Apps keep running.
- The polkit action behind it (`org.freedesktop.login1.chvt`) is
  `allow_active: yes` — **no password required** for a local session.
- Greeters are where the Wayland user-switching bugs live: Plasma
  6.7.3 shipped a regression where the greeter acknowledged the VT
  release before logind paused the outgoing session's devices, so the
  incoming compositor found the DRM device busy → black screen. Driving
  logind directly avoids that entire class.

**The security property you want comes free:** the owner's session is
locked by the guardian whenever it loses the seat, so the child switching
to it lands on the lock screen and needs the *owner's* password — while
the owner switching to the child's session needs nothing. "The owner can
always take over; the child can never get in."

## Limits: how they are enforced, and where

Everything is enforced by a **root-owned daemon** (`pkgs/guardian`,
`guardian daemon`), never by the child's own user manager. That matters:
a child can edit `~/.config/systemd/user/`, and systemd merges drop-ins
in lexicographic order regardless of directory — so an admin's
`/etc/systemd/user/app-foo.scope.d/50-limits.conf` can be shadowed by a
child's `~/.config/systemd/user/app-foo.scope.d/99-override.conf`. Any
limit that lived in the user manager would be defeatable.

| Limit | Mechanism | Stops |
|---|---|---|
| daily screen time | daemon accounts active time; at the cap it notifies, waits the grace period, then ends the session | the session (work saved first) |
| curfew | daemon ends sessions outside the window | the session |
| per-app budget | daemon SIGTERMs the app's processes when its budget is spent | that app only |
| blocked domains | root-owned browser policies (Firefox `policies.json`, Chromium managed policies) + an nftables set the daemon refreshes | the domain (best effort) |
| session time (backstop) | logind session accounting | — |

**Stops are quiet on purpose.** A limit does not throw an error dialog:
the child gets a notification and a grace period (2 minutes) so their
work is saved, and the session closes cleanly. They can also see their
own remaining allowance any time with `guardian budget` — limits should
never be a surprise.

## Accounting and the dashboard

- Screen time: logind session activity + idle, sampled every 5s, plus the
  Hyprland active-window stream (read from the child's own IPC socket by
  the root daemon) for per-app foreground time. When a compositor socket
  isn't available, it falls back to process lifetimes.
- Storage: `/var/lib/guardian/usage/<user>.json` — the child's own file
  is readable by them, the owner's is group-only (root:guardian). A child
  deleting their own local history is possible, so the owner's copy is
  what the dashboard reads.
- CLI: `guardian report` (screen time, top apps, limits) — `--user`,
  `--days N`, `--json`
- Dashboard: `http://127.0.0.1:8787` — loopback only, served by a
  dedicated `guardian` system user; the owner is in the `guardian` group,
  children are not.

`logind`'s `IdleHint` is *self-service* — a child can declare themselves
not-idle — so it is used for reporting, never as the sole basis for
enforcement.

## What this is not

Being straight about the limits, because a system that pretends otherwise
is worse than one that doesn't:

- **No DRM, no "no unrated content" guarantee.** Linux desktops only
  have Widevine L3 (software CDM; aarch64 has no CDM at all), and
  KMS-level capture with `CAP_SYS_ADMIN` bypasses every portal. We
  filter *domains* and *apps*, not arbitrary page content.
- **No defence against physical access.** A child who can boot a USB
  stick, change the clock, or read the disk is past every local
  control. Treat this as a speed bump for a curious child, and a
  conversation for a determined one.
- **A determined child with a terminal can work around DNS filtering**
  (DoH/DoT/VPN). The browser policies are the strong layer because
  they hold even when DNS is bypassed; the nftables set is the
  belt-and-braces.
- **The child's own home is only as locked as NixOS makes it**: 0700
  home, no wheel, no sudo, no polkit admin, no kvm/input/video groups.
  `/nix/store` stays world-readable (that is why secrets never go into
  a derivation — the release gate enforces that).

## Layout

| Where | What |
|---|---|
| `modules/guardian.nix` | options, child accounts, policy materialisation, services, browser policies |
| `pkgs/guardian/guardian.py` | the daemon + CLI (`daemon`, `switch`, `report`, `serve`, `budget`) |
| `home/child.nix` | the template for a child's home (copy to `home/<name>.nix`) |
| `scripts/guardian-setup.sh` | generates a password/hash and the home template |
| `docs/GUARDIAN.md` | this file |

The policy is declarative: `my.guardian.children.<name>` in
`hosts/<host>.nix` is the single source of truth, materialised root-owned
to `/etc/guardian/policy.json`.
