#!/usr/bin/env bash
# spectrum-bypass watchdog — see modules/spectrum-bypass.nix
#
# Env: SB_IFACE (wifi interface), SB_RETRIES, SB_PINNED (optional fallback MAC)
# Mock/test mode: SB_MOCK=1 makes all commands resolve via the sandbox dir in
# SB_MOCK_DIR (fake nmcli/ping/warp-cli). Every action is logged to SB_LOG
# (or stderr) so tests can assert on behaviour.
set -u

IFC="${SB_IFACE:-wlan0}"
RETRIES="${SB_RETRIES:-6}"
PINNED="${SB_PINNED:-}"
PREP="${SB_PREP:-}"
MAINCONF="${SB_IWD_MAINCONF:-/etc/iwd/main.conf}"
PROFDIR="${SB_IWD_PROFILEDIR:-/var/lib/iwd}"
PROBE_HOSTS=(1.1.1.1 9.9.9.9)

DIS_WIN="${SB_DIS_WIN:-300}"
DIS_LIMIT="${SB_DIS_LIMIT:-3}"
DIS_COUNT=0
DIS_FIRST="$(date +%s)"

# Serialize passes (timer + NM-dispatcher reaction can collide): a waiting
# pass is redundant — the running one already heals; skip instead of queue.
# flock may be absent (mock envs); skip serialization gracefully.
if command -v flock >/dev/null 2>&1; then
    LOCK="${SB_LOCK:-/run/spectrum-bypass.lock}"
    exec 9>"$LOCK" 2>/dev/null || true
    flock -w 0 9 || exit 0
fi

sb_log() {
    # Never open /dev/stderr or /dev/stdout by name: inside a systemd unit
    # stdout/stderr are journal sockets, which cannot be reopened by path.
    if [ -n "${SB_LOG:-}" ]; then
        echo "[$(date '+%H:%M:%S')] $*" >>"$SB_LOG"
    else
        echo "[$(date '+%H:%M:%S')] $*" >&2
    fi
}

# One indirection point: every external command goes through cmd().
cmd() {
    if [ "${SB_MOCK:-0}" = "1" ]; then
        local c
        c="${SB_MOCK_DIR}/$(basename "$1")"
        shift
        "$c" "$@"
    else
        "$@"
    fi
}

on_wifi() {
    cmd nmcli -t -f GENERAL.STATE device show "$IFC" 2>/dev/null | grep -qw connected
}

check_wan() {
    local host
    for host in "${PROBE_HOSTS[@]}"; do
        if cmd ping -c 1 -W 2 "$host" >/dev/null 2>&1; then
            return 0
        fi
    done
    return 1
}

set_mac_mode() {
    local mode="$1" name
    # Modify EVERY known wifi profile, not just the active connection:
    # once a pause deauths us there is no active connection at all, and the
    # loop must still be able to re-associate under a new identity.
    local profs
    profs=$(cmd nmcli -t -f NAME,TYPE connection show 2>/dev/null |
        awk -F: '$2 == "802-11-wireless" {print $1}')
    if [ -z "$profs" ]; then
        sb_log "no wifi profiles known on $IFC — cannot set mac mode $mode"
        return 1
    fi
    while IFS= read -r name; do
        sb_log "conn-modify $name cloned-mac=$mode"
        if ! cmd nmcli connection modify "$name" \
            802-11-wireless.cloned-mac-address "$mode"; then
            sb_log "conn-modify failed for $name"
        fi
    done <<<"$profs"
    return 0
}

rotate_wifi() {
    local mode="$1"
    set_mac_mode "$mode" || return 1
    cmd nmcli device disconnect "$IFC" 2>/dev/null || true
    sleep 2
    sb_log "wifi connect $IFC"
    cmd nmcli device connect "$IFC" || return 1
}

ensure_warp() {
    # Nudge WARP when the daemon is up, registered and disconnected. Never
    # registers an account; no-op when the daemon (cloudflare-warp.service,
    # which runs warp-svc) is not running.
    if [ "${SB_MOCK:-0}" != "1" ]; then
        systemctl is-active cloudflare-warp >/dev/null 2>&1 || return 0
    fi
    if ! cmd warp-cli --accept-tos registration show >/dev/null 2>&1; then
        return 0
    fi
    if ! cmd warp-cli --accept-tos status 2>/dev/null | grep -q "Connected"; then
        sb_log "warp-connect"
        cmd warp-cli --accept-tos connect || true
    fi
}

prep() {
    # Flip the iwd per-network identity between fully-random-per-association
    # and an AddressOverride (pinned/spoofed MAC), then reload iwd so a
    # profile rewrite is honored. Idempotent: prepare only rewrites when the
    # setting actually differs. SB_IWD_RESTART=0 avoids a double restart —
    # this handler does it once, after prepare returns.
    local pin="${1:-}"
    [ -n "$PREP" ] || return 0
    if [ -n "$pin" ]; then
        SB_PINNED="$pin" SB_IWD_MAINCONF="$MAINCONF" SB_IWD_PROFILEDIR="$PROFDIR" \
            SB_IWD_RESTART=0 SB_LOG="${SB_LOG:-}" "$PREP" || sb_log "prep(pinned $pin) failed"
    else
        SB_IWD_MAINCONF="$MAINCONF" SB_IWD_PROFILEDIR="$PROFDIR" \
            SB_IWD_RESTART=0 SB_LOG="${SB_LOG:-}" "$PREP" || sb_log "prep(random) failed"
    fi
    cmd systemctl try-restart iwd || true
    cmd sleep 4
}

sb_log "pass-start ifc=$IFC retries=$RETRIES pinned=${PINNED:-none}"
# truthy: unset, "1" or "true" (systemd writes booleans as true/false)
if [ "${SB_WARP:-1}" != "0" ] && [ "${SB_WARP:-1}" != "false" ]; then
    ensure_warp
fi
if on_wifi && check_wan; then
    sb_log "pass-end ok"
    DIS_COUNT=0
    exit 0
fi
sb_log "wan-dead-or-wifi-down — rotating"

now_s="$(date +%s)"
if (( now_s - DIS_FIRST >= DIS_WIN )); then
    DIS_COUNT=0
    DIS_FIRST="$now_s"
fi
if ! on_wifi; then
    DIS_COUNT=$((DIS_COUNT + 1))
    sb_log "disconnect observed count=${DIS_COUNT} limit=${DIS_LIMIT}"
fi
if (( DIS_COUNT < DIS_LIMIT )); then
    sb_log "backoff: holding rotation until ${DIS_LIMIT} disconnects in ${DIS_WIN}s"
    exit 0
fi
sb_log "backoff: rotating after ${DIS_LIMIT} disconnects in ${DIS_WIN}s"

ok=0
n=0
last_mode=""
while [ "$n" -lt "$RETRIES" ]; do
    n=$((n + 1))
    # First half of the budget: fresh random identities (a new station MAC
    # looks like a brand-new device to the gateway). Second half: the pinned
    # MAC, i.e. spoof an always-on device the schedule does not list.
    if [ "$n" -le $((RETRIES / 2)) ] && [ "$RETRIES" -gt 2 ]; then
        mode="random"
    elif [ -n "$PINNED" ]; then
        mode="$PINNED"
    else
        mode="random"
    fi
    # Only rewrite iwd identity + restart iwd when the mode changes.
    if [ "$mode" != "$last_mode" ]; then
        if [ "$last_mode" != "" ]; then
            if [ "$mode" = "random" ]; then prep ""; else prep "$mode"; fi
        elif [ "$mode" != "random" ]; then
            # first rotation is pinned: boot prepare may not have set it
            prep "$mode"
        fi
        last_mode="$mode"
    fi
    if rotate_wifi "$mode" && check_wan; then
        ok=1
        sb_log "pass-end ok after rotate n=$n mode=$mode"
        break
    fi
    sleep $((5 + n * 3))
done
[ "$ok" = "1" ] || sb_log "pass-end still-blocked n=$n"
# "Still blocked this pass" is an expected state for a paused network, not a
# service failure: never exit nonzero, otherwise a start during a NixOS
# switch (or systemd's failed-unit bookkeeping) aborts activation. The timer
# simply re-fires; the state is visible in the journal_line above.
exit 0
