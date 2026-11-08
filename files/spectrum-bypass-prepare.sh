#!/usr/bin/env bash
# spectrum-bypass prepare — set MAC identity semantics for every Wi-Fi
# profile, on both layers that can own the association MAC:
#   * NetworkManager profiles: 802-11-wireless.cloned-mac-address
#     (relevant for wpa_supplicant backends and recorded for portability)
#   * iwd: [General].AddressRandomization=network in main.conf plus
#     per-network [Settings].AlwaysRandomizeAddress=true (fully random per
#     association) or AddressOverride=<pinned> for the spoofed fallback
#     (iwd is authoritative when it is the NM backend).
# Env: SB_PINNED, SB_IWD_MAINCONF, SB_IWD_PROFILEDIR,
#      SB_MOCK/SB_MOCK_DIR/SB_LOG (see watchdog).
set -u

PINNED="${SB_PINNED:-}"
MAINCONF="${SB_IWD_MAINCONF:-/etc/iwd/main.conf}"
PROFDIR="${SB_IWD_PROFILEDIR:-/var/lib/iwd}"

NM="nmcli"
SB_LOG="${SB_LOG:-}"
sb_log() {
    if [ -n "$SB_LOG" ]; then
        echo "[$(date '+%H:%M:%S')] $*" >>"$SB_LOG"
    else
        echo "[$(date '+%H:%M:%S')] $*" >&2
    fi
}
if [ "${SB_MOCK:-0}" = "1" ]; then NM="$SB_MOCK_DIR/nmcli"; fi
SED="${SB_SED:-sed}"

# ---------- iwd main.conf: AddressRandomization=network ----------
if [ -f "$MAINCONF" ]; then
        if grep -q "^AddressRandomization=" "$MAINCONF" 2>/dev/null; then
            if ! grep -q "^AddressRandomization=network" "$MAINCONF"; then
                sb_log "iwd main.conf: replacing AddressRandomization (was $(grep '^AddressRandomization=' "$MAINCONF"))"
                "$SED" -i 's/^AddressRandomization=.*/AddressRandomization=network/' "$MAINCONF"
            else
                sb_log "iwd main.conf: AddressRandomization=network already set"
            fi
        else
            sb_log "iwd main.conf: appending AddressRandomization=network to [General]"
            {
                echo ""
                echo "[General]"
                echo "AddressRandomization=network"
            } >>"$MAINCONF"
        fi
else
    sb_log "iwd main.conf not found at $MAINCONF — skipping iwd config"
fi

# ---------- NetworkManager profiles (cloned-mac-address) ----------
# Never fail activation (a preparer "failure" would abort a switch): log and
# exit 0 unconditionally.
"$NM" -t -f NAME,TYPE connection show 2>/dev/null | while IFS=: read -r name type; do
    [ "$type" = "802-11-wireless" ] || continue
    mode="random"
    [ -n "$PINNED" ] && mode="$PINNED"
    sb_log "prepare $name cloned-mac=$mode"
    if ! "$NM" connection modify "$name" 802-11-wireless.cloned-mac-address "$mode"; then
        sb_log "prepare nmcli failed for $name"
    fi
done

# ---------- iwd per-network profiles ----------
ensure_profile_setting() {
    local prof="$1" key="$2" val="$3"
    if [ ! -f "$prof" ]; then
        sb_log "iwd profile missing: $prof"
        return 0
    fi
    if [ -n "$val" ]; then
        if grep -q "^$key=" "$prof"; then
            "$SED" -i "s/^$key=.*/$key=$val/" "$prof"
        else
            printf '%s=%s\n' "$key" "$val" >>"$prof"
        fi
        sb_log "iwd profile $(basename "$prof"): $key=$val"
    else
        if grep -q "^$key=" "$prof"; then
            "$SED" -i "/^$key=/d" "$prof"
            sb_log "iwd profile $(basename "$prof"): removed $key"
        fi
    fi
}

if [ -d "$PROFDIR" ]; then
    for prof in "$PROFDIR"/*.psk; do
        [ -f "$prof" ] || continue
        if [ -n "$PINNED" ]; then
            ensure_profile_setting "$prof" "AddressOverride" "$PINNED"
            ensure_profile_setting "$prof" "AlwaysRandomizeAddress" ""
        else
            ensure_profile_setting "$prof" "AddressOverride" ""
            ensure_profile_setting "$prof" "AlwaysRandomizeAddress" "true"
        fi
    done
else
    sb_log "iwd profile dir $PROFDIR absent — skipping profile edits"
fi

# iwd reads main.conf only at startup. The prepare UNIT restarts iwd once at
# boot; the watchdog's prep() handler restarts it itself, so it passes
# SB_IWD_RESTART=0 here to avoid double restarts.
if [ "${SB_IWD_RESTART:-1}" != "0" ]; then
    sb_log "main.conf ok — restarting iwd once to pick it up"
    systemctl try-restart iwd || true
    sleep 3
fi

exit 0
