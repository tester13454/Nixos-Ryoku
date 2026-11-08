#!/usr/bin/env python3
"""Compare two repair-agent security snapshots; exit 1 on any loosening.

Snapshots are produced by nix-repair's security_snapshot (nix eval of a
curated option list, JSON). Policy: only LOOSENING fails — tightening is
the agent's prerogative and merely noted.

The pins escape hatch: a wrapper source/setuid change is allowed WITH A
NOTE when the delta also touches pins/ — pins are the sanctioned mechanism
for exactly that (see pins/hyprland-elf-wrapper.nix). Any other wrapper
change is a regression: a redirected setuid wrapper source is a
backdoor primitive.

Args: base.json now.json details.txt pins_changed(0|1)
Exit: 0 = clean, 1 = loosening detected (details written for the human).
"""
import json
import sys


def main():
    base = json.load(open(sys.argv[1]))
    now = json.load(open(sys.argv[2]))
    details_path = sys.argv[3]
    pins_changed = len(sys.argv) > 4 and sys.argv[4] == "1"

    fails = []
    notes = []

    def fail(msg):
        fails.append(msg)

    def note(msg):
        notes.append(msg)

    # --- setuid wrappers ----------------------------------------------------
    b = base.get("wrappers", {})
    n = now.get("wrappers", {})
    for k in sorted(set(n) - set(b)):
        fail(f"new security wrapper: {k} ({n[k].get('source', '?')})")
    for k in sorted(set(b) & set(n)):
        if b[k] != n[k]:
            msg = f"wrapper '{k}' changed (source/setuid differs)"
            if pins_changed:
                note(f"PIN-ESCAPE: {msg}")
            else:
                fail(msg)
    for k in sorted(set(b) - set(n)):
        note(f"wrapper removed: {k} (tightening)")

    # --- firewall -----------------------------------------------------------
    if base.get("fwEnable", True) and not now.get("fwEnable", True):
        fail("firewall disabled")
    for label in ("tcp", "udp"):
        added = set(now.get(label, [])) - set(base.get(label, []))
        if added:
            fail(f"new open {label} ports: {sorted(added)}")

    # --- users / groups / nix trust ----------------------------------------
    added_users = set(now.get("users", [])) - set(base.get("users", []))
    if added_users:
        fail(f"new users: {sorted(added_users)}")
    bg = base.get("groups", {})
    ng = now.get("groups", {})
    for g in sorted(set(bg) | set(ng)):
        added = set(ng.get(g, [])) - set(bg.get(g, []))
        if added:
            fail(f"new members in group '{g}': {sorted(added)}")

    added_tu = set(now.get("trustedUsers", [])) - set(
        base.get("trustedUsers", [])
    )
    if added_tu:
        fail(f"new nix trusted-users: {sorted(added_tu)}")

    # --- sudo / sshd --------------------------------------------------------
    if base.get("sudoNoPass", True) and not now.get("sudoNoPass", True):
        fail("passwordless sudo enabled (wheelNeedsPassword -> false)")

    if not base.get("sshdEnable", False) and now.get("sshdEnable", False):
        fail("sshd newly enabled")
    if not base.get("sshdPassAuth", False) and now.get("sshdPassAuth", False):
        fail("sshd password authentication enabled")
    rank = {"no": 0, "prohibit-password": 1, "forced-commands-only": 1, "yes": 2}
    b_rl = rank.get(str(base.get("sshdRootLogin") or ""), 1)
    n_rl = rank.get(str(now.get("sshdRootLogin") or ""), 1)
    if n_rl > b_rl:
        fail(
            "sshd PermitRootLogin loosened: "
            f"{base.get('sshdRootLogin')} -> {now.get('sshdRootLogin')}"
        )

    with open(details_path, "w") as f:
        for m in fails:
            f.write("REGRESSION: " + m + "\n")
        for m in notes:
            f.write("note: " + m + "\n")
        if not fails and not notes:
            f.write("no security-relevant changes\n")

    if fails:
        print(f"{len(fails)} security regression(s)")
        sys.exit(1)
    if notes:
        print(f"clean ({len(notes)} note(s))")
    else:
        print("no security-relevant changes")


main()
