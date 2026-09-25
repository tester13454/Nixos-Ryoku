#!/bin/sh
# ryoku-polkit-watchdog — re-register Ryoku's bar-popdown polkit agent after
# polkitd restarts.
#
# Background: the ryoku-shell daemon IS the session's PolicyKit1 agent, but
# polkitd keeps agent registrations in memory, so every `nixos-rebuild switch`
# (which restarts polkit.service) silently unregisters it and pkexec breaks
# with "No authentication agent found" until the shell restarts. This watcher
# polls polkit.service's start timestamp and restarts ryoku-shell (which
# re-registers on startup: "polkit agent registered") whenever it changes.
#
# Unprivileged by design: BecomeMonitor on the system bus needs root, but
# `systemctl show` reads are allowed, so polling is used (20s cadence).
set -eu

RUNTIME="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
STATE="$RUNTIME/ryoku-polkit-watchdog.state"

stamp() {
    systemctl show polkit.service -p ActiveEnterTimestamp 2>/dev/null | sed 's/^ActiveEnterTimestamp=//'
}

current="$(stamp)"
if [ -z "$current" ]; then
    echo "ryoku-polkit-watchdog: polkit.service timestamp unreadable, retrying" >&2
    sleep 20
    current="$(stamp)"
fi
printf '%s' "$current" > "$STATE"
echo "ryoku-polkit-watchdog: watching polkit.service (start: $current)"

while sleep 20; do
    current="$(stamp)" || continue
    [ -n "$current" ] || continue
    previous="$(cat "$STATE" 2>/dev/null || true)"
    if [ "$current" != "$previous" ]; then
        printf '%s' "$current" > "$STATE"
        echo "ryoku-polkit-watchdog: polkit.service restarted ($previous -> $current); restarting ryoku-shell to re-register agent"
        # Give polkitd a moment to finish activating before re-registering.
        sleep 3
        systemctl --user restart ryoku-shell || echo "ryoku-polkit-watchdog: restart failed, will retry on next tick" >&2
    fi
done
