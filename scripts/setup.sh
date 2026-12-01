#!/usr/bin/env bash
# Guided onboarding for a fresh NixOS machine.
#
#   sudo ./scripts/setup.sh                 # fully interactive, host name defaults to `hostname -s`
#   sudo ./scripts/setup.sh <host>          # name the flake attribute
#   sudo ./scripts/setup.sh --yes           # accept defaults (CI / unattended)
#
# What this does, in order:
#   1. creates hosts/<host>.nix from hosts/_generic.nix (never overwrites an
#      existing host file) and adds any feature/preflight toggles the template
#      gained since it was generated;
#   2. asks for hostname, primary user, home directory and CPU vendor;
#   3. asks for a feature preset, then optionally every individual toggle;
#   4. offers a swapfile so the first build has memory headroom;
#   5. generates hosts/<host>-hardware.nix from this machine's disks;
#   6. runs scripts/provision-secrets.sh and guides you through placeholders;
#   7. builds the toplevel with the machine's own max-jobs/--cores values,
#      then activates it. The build is a separate stage, so a failed/OOM build
#      never leaves a half-activated system.
#
# Every step is idempotent: rerun it with the same host to adjust features or
# resume after filling secrets. Existing files are kept, never deleted.
set -euo pipefail

# ---------------------------------------------------------------------------
# Output helpers
# ---------------------------------------------------------------------------
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  C_RESET=$'\033[0m'
  C_BOLD=$'\033[1m'
  C_DIM=$'\033[2m'
  C_CYAN=$'\033[36m'
  C_GREEN=$'\033[32m'
  C_YELLOW=$'\033[33m'
  C_RED=$'\033[31m'
else
  C_RESET=''
  C_BOLD=''
  C_DIM=''
  C_CYAN=''
  C_GREEN=''
  C_YELLOW=''
  C_RED=''
fi

info() { printf '%s==>%s %s\n' "$C_GREEN" "$C_RESET" "$*"; }
warn() { printf '%swarning:%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2; }
die() { printf '%serror:%s %s\n' "$C_RED" "$C_RESET" "$*" >&2; exit 1; }
section() { printf '\n%s%s==> %s%s\n' "$C_CYAN" "$C_BOLD" "$*" "$C_RESET"; }

# Ask a free-form question. In --yes / non-TTY mode the default is used.
ask() {
  local prompt="$1" default="${2-}" reply=""
  if [ "$ASSUME_YES" -eq 1 ] || [ ! -t 0 ]; then
    printf '%s%s%s %s (default)\n' "$C_DIM" "$prompt" "$C_RESET" "${default:-<empty>}"
    REPLY="$default"
    return 0
  fi
  if [ -n "$default" ]; then
    read -r -p "$prompt [$default]: " reply || true
  else
    read -r -p "$prompt: " reply || true
  fi
  REPLY="${reply:-$default}"
}

# Ask a yes/no question. Returns 0 for yes, 1 for no.
ask_yn() {
  local prompt="$1" default="${2:-n}" reply
  default="${default,,}"
  while :; do
    if [ "$ASSUME_YES" -eq 1 ] || [ ! -t 0 ]; then
      printf '%s%s%s [%s] %s\n' "$C_DIM" "$prompt" "$C_RESET" "$default" \
        "$([ "$default" = y ] && echo yes || echo no)"
      [ "$default" = y ]
      return
    fi
    read -r -p "$prompt [$default] " reply || reply=""
    reply="${reply:-$default}"
    case "${reply,,}" in
      y|yes) return 0 ;;
      n|no) return 1 ;;
      *) echo "Please answer y or n." ;;
    esac
  done
}

usage() {
  cat <<EOF
Guided onboarding for a fresh NixOS machine.

Usage:
  sudo ./scripts/setup.sh [HOST] [options]

Arguments:
  HOST                     flake attribute / host file name (default: hostname -s)

Options:
  --host HOST              same as the positional HOST
  --preset NAME            minimal | desktop | gaming | full | keep
  --customize              review every feature toggle individually
  --yes, -y                accept defaults (no prompts; new hosts use "minimal")
  --jobs N                 Nix max-jobs for the first build (default: 1 — more
                           than one derivation at a time is what OOM-kills it)
  --cores N                compiler threads inside each derivation (default: as
                           many as the RAM holds, up to one per CPU)
  --swap SIZE              swapfile size, e.g. 16G (0 disables)
  --no-swap                do not offer a swapfile
  --skip-build             write the profile, hardware file and secrets only
  --help, -h               show this help

What it prompts for:
  hostname, primary user, home directory, CPU vendor, feature preset,
  optional per-feature review, asset-download flags, and build limits.

Memory safety:
  A fresh Ryoku build compiles Quickshell/Qt and is the memory peak. This
  script offers a swapfile first, then builds one derivation at a time with
  as many compiler threads as the RAM holds (~2 GiB each), builds the
  toplevel without activating it, and only then runs nixos-rebuild switch.
  If the build still dies, retry with:
  sudo ./scripts/setup.sh --host <name> --jobs 1 --cores 2
EOF
}

# ---------------------------------------------------------------------------
# State
# ---------------------------------------------------------------------------
ASSUME_YES=0
CUSTOMIZE=0
SKIP_BUILD=0
NO_SWAP=0
HOST=""
PRESET=""
JOBS=""
CORES=""
SWAP_SIZE=""
NEW_HOST=0
HAS_FEATURES_BLOCK=0
REPO=""
HOST_FILE=""
HW_FILE=""
TARGET_USER=""
TARGET_HOME=""
MACHINE_HOSTNAME=""
USER_NAME=""
HOME_DIR=""
CPU_VENDOR=""
AVAILABLE_FEATURES=()

# One-line labels used by the interactive per-feature review. Every option in
# modules/features.nix must appear here; setup.sh warns about drift and still
# writes any newly discovered toggle to the host profile.
FEATURE_INFO=(
  "nixified|nixified update/rebuild helper"
  "spellChecker|LanguageTool grammar engine + Lexicon desktop assistant"
  "wallpaperEngine|Wallpaper Engine scene support"
  "flatpak|Flatpak and the declarative app installer"
  "appImage|AppImage support"
  "alarmClock|Loud Alarm Clock (Rust + iced)"
  "cloudflareWarp|Cloudflare WARP"
  "gaming|GameMode/GameScope and gaming tooling"
  "steam|Steam"
  "obs|OBS Studio"
  "moonlightSunshine|Sunshine streaming host + Moonlight client"
  "vader3Pro|Flydigi Vader 3 Pro controller fix"
  "bedrock|Minecraft Bedrock launcher"
  "epicGamesLauncher|Epic Games Store launcher"
  "fortniteReady|Easy Anti-Cheat Linux v2 readiness profile"
  "fightplanner|FightPlanner desktop entry (needs the AppImage)"
  "waydroid|Waydroid and its extras"
  "genymotion|Genymotion on the VirtualBox host backend"
  "blissos|BlissOS Android-x86 VM on KVM"
  "winboat|WinBoat: Windows apps in a containerised VM (Docker + KVM)"
  "cobalt|Cobalt media backend container"
  "tiktok|TikTok desktop app"
  "ttOffline|TT-Offline downloader CLI + media toolchain"
  "spectrumBypass|Spectrum pause-schedule evader"
  "aiRouter|9Router local AI gateway"
  "freellmapi|FreeLLMAPI local AI gateway"
  "aiVram|VRAM-aware model management"
  "needleShell|Offline natural-language to CLI"
  "supportAi|Support AI: llama-rpc server + Tailscale Funnel gateway"
  "inference|Local inference without Dramatis"
  "aiRepair|AI-assisted update repair stack"
  "deltaLocal|delta-local browser study assistant"
  "deltaLocalSolver|delta-local SymPy solver service"
  "omphoria|omphoria desktop chat client"
  "strata|Strata HIP inference engine (built from source)"
  "rea|REA reverse-engineering stack"
  "breezeTts|Breeze TTS 2 text-to-speech stack"
  "dramatis|Dramatis web/platform stack (private-source assets)"
  "aegis|Aegis security watcher"
  "guardian|Guardian child accounts and limits"
  "studyos|StudyOS user service"
)

# ---------------------------------------------------------------------------
# File editing helpers
# ---------------------------------------------------------------------------
get_string() {
  local key="$1"
  sed -nE "s|^[[:space:]]*${key}[[:space:]]*=[[:space:]]*\"([^\"]*)\";.*|\1|p" "$HOST_FILE" | tail -n1
}

set_string() {
  local key="$1" val="$2" tmp
  if ! grep -qE "^[[:space:]]*${key}[[:space:]]*=" "$HOST_FILE"; then
    append_attr_line "  $key = \"$val\";"
    return 0
  fi
  tmp="$HOST_FILE.tmp.$$"
  awk -v key="$key" -v val="$val" '
    BEGIN { pat = "^[[:space:]]*" key "[[:space:]]*=" }
    $0 ~ pat {
      line = $0
      if (match(line, /"[^"]*"/)) {
        line = substr(line, 1, RSTART - 1) "\"" val "\"" substr(line, RSTART + RLENGTH)
      }
      print line
      next
    }
    { print }
  ' "$HOST_FILE" > "$tmp"
  cat "$tmp" > "$HOST_FILE"
  rm -f "$tmp"
}

# Insert an attribute line inside the module's final `}`. This keeps
# hand-written host files valid even when a feature was added after they
# were generated.
append_attr_line() {
  local line="$1" tmp
  tmp="$HOST_FILE.tmp.$$"
  awk -v line="$line" '
    { lines[NR] = $0 }
    END {
      last = 0
      for (i = 1; i <= NR; i++)
        if (lines[i] ~ /^[[:space:]]*\}[[:space:]]*;?[[:space:]]*$/) last = i
      if (last == 0) {
        for (i = 1; i <= NR; i++) print lines[i]
        print line
        exit
      }
      for (i = 1; i <= NR; i++) {
        if (i == last) print line
        print lines[i]
      }
    }
  ' "$HOST_FILE" > "$tmp"
  cat "$tmp" > "$HOST_FILE"
  rm -f "$tmp"
}

feature_present() {
  local name="$1"
  if grep -qE "^[[:space:]]*my\.features\.${name}[[:space:]]*=" "$HOST_FILE"; then
    return 0
  fi
  if [ "$HAS_FEATURES_BLOCK" -eq 1 ]; then
    awk -v f="$name" '
      /my\.features[[:space:]]*=[[:space:]]*\{/ { inb = 1; next }
      inb && /^[[:space:]]*};/ { inb = 0 }
      inb && $0 ~ "^[[:space:]]*" f "[[:space:]]*=" { found = 1 }
      END { exit(found ? 0 : 1) }
    ' "$HOST_FILE"
    return
  fi
  return 1
}

get_feature() {
  local name="$1" val=""
  val=$(sed -nE "s@^[[:space:]]*my\.features\.${name}[[:space:]]*=[[:space:]]*(true|false);.*@\1@p" "$HOST_FILE" | tail -n1)
  if [ -z "$val" ] && [ "$HAS_FEATURES_BLOCK" -eq 1 ]; then
    val=$(awk -v f="$name" '
      /my\.features[[:space:]]*=[[:space:]]*\{/ { inb = 1; next }
      inb && /^[[:space:]]*};/ { inb = 0 }
      inb && $0 ~ "^[[:space:]]*" f "[[:space:]]*=[[:space:]]*(true|false);" {
        match($0, /(true|false)/)
        print substr($0, RSTART, RLENGTH)
        exit
      }
    ' "$HOST_FILE")
  fi
  printf '%s' "${val:-false}"
}

set_feature() {
  local name="$1" val="$2"
  if grep -qE "^[[:space:]]*my\.features\.${name}[[:space:]]*=" "$HOST_FILE"; then
    sed -i -E "s@^([[:space:]]*my\.features\.${name}[[:space:]]*=[[:space:]]*)(true|false)@\1${val}@" "$HOST_FILE"
    return 0
  fi
  if [ "$HAS_FEATURES_BLOCK" -eq 1 ] && awk -v f="$name" '
      /my\.features[[:space:]]*=[[:space:]]*\{/ { inb = 1; next }
      inb && /^[[:space:]]*};/ { inb = 0 }
      inb && $0 ~ "^[[:space:]]*" f "[[:space:]]*=" { found = 1 }
      END { exit(found ? 0 : 1) }
    ' "$HOST_FILE"; then
    sed -i -E "s@^([[:space:]]*)(${name}[[:space:]]*=[[:space:]]*)(true|false)@\1\2${val}@" "$HOST_FILE"
    return 0
  fi
  append_attr_line "  my.features.$name = $val;"
}

get_bool() {
  local key="$1" default="${2:-false}" val
  val=$(sed -nE "s@^[[:space:]]*${key}[[:space:]]*=[[:space:]]*(true|false);.*@\1@p" "$HOST_FILE" | tail -n1)
  printf '%s' "${val:-$default}"
}

set_bool() {
  local key="$1" val="$2"
  if grep -qE "^[[:space:]]*${key}[[:space:]]*=" "$HOST_FILE"; then
    sed -i -E "s@^([[:space:]]*${key}[[:space:]]*=[[:space:]]*)(true|false)@\1${val}@" "$HOST_FILE"
  else
    append_attr_line "  $key = $val;"
  fi
}

feature_label() {
  local name="$1" spec
  for spec in "${FEATURE_INFO[@]}"; do
    if [ "${spec%%|*}" = "$name" ]; then
      printf '%s' "${spec#*|}"
      return 0
    fi
  done
  printf 'new feature — see modules/features.nix'
}

# ---------------------------------------------------------------------------
# Profile operations
# ---------------------------------------------------------------------------
ensure_profile_completeness() {
  local f key
  for f in "${AVAILABLE_FEATURES[@]}"; do
    if feature_present "$f"; then
      continue
    fi
    if [ "$f" = "nixified" ]; then
      append_attr_line "  my.features.nixified = true;"
    else
      append_attr_line "  my.features.$f = false;"
    fi
  done
  for key in \
    my.persistentShell.enable \
    my.preflight.languagetoolNgrams \
    my.preflight.agevisionModels \
    my.preflight.waydroidImages \
    my.preflight.breezeTtsModels \
    my.preflight.salukiModel; do
    grep -qE "^[[:space:]]*${key}[[:space:]]*=" "$HOST_FILE" || append_attr_line "  $key = false;"
  done
}

all_features_off() {
  local f
  for f in "${AVAILABLE_FEATURES[@]}"; do
    set_feature "$f" false
  done
  set_feature nixified true
}

enable_features() {
  local f
  for f in "$@"; do
    set_feature "$f" true
  done
}

apply_preset() {
  case "$1" in
    minimal)
      all_features_off
      ;;
    desktop)
      all_features_off
      enable_features \
        nixified spellChecker wallpaperEngine flatpak appImage alarmClock \
        cloudflareWarp aiRouter freellmapi aiVram needleShell
      ;;
    gaming)
      all_features_off
      enable_features \
        nixified spellChecker wallpaperEngine flatpak appImage alarmClock \
        cloudflareWarp aiRouter freellmapi aiVram needleShell \
        gaming steam obs moonlightSunshine vader3Pro bedrock \
        epicGamesLauncher fortniteReady waydroid genymotion blissos \
        cobalt tiktok ttOffline
      ;;
    full)
      # Everything that does not require private/gated source or a multi-hour
      # local compile. The remaining toggles are still available individually.
      all_features_off
      for f in "${AVAILABLE_FEATURES[@]}"; do
        case "$f" in
          dramatis|guardian|strata|breezeTts|rea) continue ;;
        esac
        set_feature "$f" true
      done
      ;;
    keep)
      ;;
    *)
      die "unknown preset '$1' (use minimal, desktop, gaming, full or keep)"
      ;;
  esac
}

print_enabled_features() {
  local f list=()
  for f in "${AVAILABLE_FEATURES[@]}"; do
    if [ "$(get_feature "$f")" = true ]; then
      list+=("$f")
    fi
  done
  if [ "${#list[@]}" -eq 0 ]; then
    echo "none"
  else
    printf '%s\n' "${list[*]}"
  fi
}

prompt_bool() {
  local key="$1" label="$2" default="$3" cur def
  cur=$(get_bool "$key" "$default")
  if [ "$cur" = true ]; then def=y; else def=n; fi
  if ask_yn "  $label" "$def"; then
    set_bool "$key" true
  else
    set_bool "$key" false
  fi
}

# ---------------------------------------------------------------------------
# Detection / provisioning
# ---------------------------------------------------------------------------
detect_cpu_vendor() {
  if grep -qi 'GenuineIntel' /proc/cpuinfo 2>/dev/null; then
    echo intel
  else
    echo amd
  fi
}

read_ram_gb() {
  awk '/MemTotal/ { printf "%d", $2 / 1048576 }' /proc/meminfo 2>/dev/null || echo 8
}

default_swap_size() {
  local avail
  avail=$(df -Pk / 2>/dev/null | awk 'NR == 2 { printf "%d", $4 / 1048576 }')
  if [ -n "$avail" ] && [ "$avail" -ge 40 ]; then
    echo 16G
  elif [ -n "$avail" ] && [ "$avail" -ge 24 ]; then
    echo 8G
  else
    echo 4G
  fi
}

random_hex() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  else
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n'
  fi
}

ensure_swap() {
  local swap_gb size_gb fstype
  # zram is RAM-backed; it must not count as the disk swap that gives the
  # compiler real headroom.
  swap_gb=$(awk 'NR > 1 && $1 !~ /^\/dev\/zram/ { sum += $3 } END { printf "%d", (sum + 0) / 1048576 }' /proc/swaps 2>/dev/null || echo 0)
  if [ "$NO_SWAP" -eq 1 ]; then
    info "Swap step skipped (--no-swap)."
    return 0
  fi
  if [ "$swap_gb" -ge 4 ]; then
    info "Disk swap is already active (${swap_gb} GiB); leaving it alone."
    return 0
  fi
  if [ -z "$SWAP_SIZE" ]; then
    SWAP_SIZE="$(default_swap_size)"
  fi
  if [ "$SWAP_SIZE" = "0" ]; then
    info "Swap creation skipped (--swap 0)."
    return 0
  fi
  if ! [[ "$SWAP_SIZE" =~ ^[0-9]+[GgMm]$ ]]; then
    warn "Invalid --swap value '$SWAP_SIZE'; using $(default_swap_size)."
    SWAP_SIZE="$(default_swap_size)"
  fi

  echo "No swap is active. Ryoku's first build can peak above RAM, so a swapfile"
  echo "gives the compiler room to finish instead of being OOM-killed."
  if ! ask_yn "Create and enable a $SWAP_SIZE swapfile at /swap/swapfile?" y; then
    warn "Continuing without swap; the build will be limited to one derivation at a time."
    return 0
  fi

  size_gb="${SWAP_SIZE%[GgMm]}"
  if [ "${SWAP_SIZE: -1}" = M ] || [ "${SWAP_SIZE: -1}" = m ]; then
    size_gb=$(( size_gb / 1024 ))
  fi
  mkdir -p /swap
  if swapon --show=NAME --noheadings 2>/dev/null | grep -qx '/swap/swapfile'; then
    info "The swapfile is already active."
  else
    if [ -s /swap/swapfile ]; then
      info "Using the existing /swap/swapfile."
    else
      fstype=$(findmnt -no FSTYPE / 2>/dev/null || true)
      if [ "$fstype" = btrfs ] && btrfs filesystem mkswapfile --help >/dev/null 2>&1; then
        btrfs filesystem mkswapfile --size "$SWAP_SIZE" /swap/swapfile
      else
        if ! fallocate -l "$SWAP_SIZE" /swap/swapfile 2>/dev/null; then
          dd if=/dev/zero of=/swap/swapfile bs=1M count=$(( size_gb * 1024 )) status=none
        fi
        chmod 600 /swap/swapfile
        mkswap /swap/swapfile >/dev/null
      fi
    fi
    if ! swapon /swap/swapfile; then
      if ! { mkswap /swap/swapfile >/dev/null 2>&1 && swapon /swap/swapfile; }; then
        warn "Could not enable /swap/swapfile; continuing without it."
        return 0
      fi
    fi
  fi
  chmod 600 /swap/swapfile 2>/dev/null || true
  # Let configuration.nix's swapDevices entry manage the file across boots.
  sed -i '/^[[:space:]]*swapDevices[[:space:]]*=[[:space:]]*lib\.mkForce[[:space:]]*\[[[:space:]]*\];/d' "$HOST_FILE"
  info "Swap enabled. Removed the swapDevices mkForce line so NixOS keeps it."
}

required_secret_paths() {
  printf '%s\n' /etc/secrets/hermes.env
  if [ "$(get_feature dramatis)" = true ]; then
    printf '%s\n' \
      /etc/secrets/platform.env \
      /etc/secrets/platform-training-pepper \
      /etc/secrets/platform-lv-api-key \
      /etc/secrets/platform-lv-callback-secret
  fi
  if [ "$(get_feature spellChecker)" = true ]; then
    printf '%s\n' "$TARGET_HOME/.config/lt-proxy.env"
  fi
}

missing_secret_report() {
  local missing=0 p
  while IFS= read -r p; do
    if [ ! -s "$p" ]; then
      printf '  missing: %s\n' "$p"
      missing=1
      continue
    fi
    if [ "$p" = "$TARGET_HOME/.config/lt-proxy.env" ] \
      && grep -q '^GROQ_API_KEY=paste-your-key-here' "$p" 2>/dev/null; then
      printf '  placeholder: %s (GROQ_API_KEY)\n' "$p"
      missing=1
    fi
  done < <(required_secret_paths)
  return "$missing"
}

run_secrets() {
  local report
  section "Machine-local secrets"
  if [ ! -x "$REPO/scripts/provision-secrets.sh" ]; then
    warn "scripts/provision-secrets.sh is not executable; skipping secret provisioning."
    return 0
  fi
  # This exits non-zero after creating placeholders; that is expected.
  set +e
  SUDO_USER="$TARGET_USER" "$REPO/scripts/provision-secrets.sh"
  set -e

  if [ "$(get_feature dramatis)" = true ] && [ ! -s /etc/secrets/platform-training-pepper ]; then
    random_hex > /etc/secrets/platform-training-pepper
    chmod 600 /etc/secrets/platform-training-pepper
    info "Generated /etc/secrets/platform-training-pepper."
  fi

  report=$(missing_secret_report) || true
  if [ -z "$report" ]; then
    info "All secrets required by this profile are present."
    return 0
  fi

  printf '%s\n' "$report"
  warn "Missing values do not block the build, but the services that use them will fail."
  if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ]; then
    if ask_yn "Pause so you can fill them now?" y; then
      echo "Fill these files, then press Enter:"
      required_secret_paths | sed 's/^/  /'
      read -r -p "Press Enter to re-check... " _ || true
      report=$(missing_secret_report) || true
    fi
  fi

  if [ -n "$report" ]; then
    printf '%s\n' "$report"
    if ! ask_yn "Continue to build anyway? (services may fail until filled)" y; then
      die "Stopped before building. Fill the secrets, then rerun this script."
    fi
    warn "Continuing with incomplete secrets."
  else
    info "All required secrets are now present."
  fi
}

choose_build_limits() {
  local ncpu ram_gb
  ncpu=$(nproc 2>/dev/null || echo 2)
  ram_gb=$(read_ram_gb)
  # Same rule as scripts/install-to-disk.sh and modules/build-limits.nix: one
  # derivation at a time — several at once is what gets a Ryoku build OOM-killed
  # — with as many compiler threads inside it as the RAM holds (~2 GiB each).
  if [ -z "$JOBS" ]; then JOBS=1; fi
  [ "$JOBS" -lt 1 ] && JOBS=1
  if [ -z "$CORES" ]; then
    CORES=$(( ram_gb / 2 ))
    [ "$CORES" -lt 2 ] && CORES=2
  fi
  [ "$CORES" -gt "$ncpu" ] && CORES="$ncpu"
  [ "$CORES" -lt 1 ] && CORES=1
  info "Detected ${ram_gb} GiB RAM and ${ncpu} CPUs."
  info "Using max-jobs=$JOBS and cores=$CORES for the first build."
  echo "  $CORES compiler thread(s) per build (~2 GiB each); running more than"
  echo "  one build at a time is what gets Ryoku's Qt/Quickshell compile OOM-killed."
  echo "  Override with --jobs N / --cores N."
  if [ "$JOBS" -gt 1 ]; then
    warn "max-jobs=$JOBS builds that many derivations at once; more than one is what has OOM-killed this build. --jobs 1 --cores $CORES is the setting that finishes."
  fi

  # Keep the same numbers for every later rebuild. Without them the installed
  # system builds with NixOS' default (one build per CPU, every core inside
  # each — 12 × 12 processes on a 12-core box). An existing nix.settings block
  # is left alone: explicit values always win over the module's default.
  if [ -f "$HOST_FILE" ] && grep -qE '^[[:space:]]*nix\.settings[[:space:]]*=' "$HOST_FILE"; then
    info "Keeping the nix.settings already in $HOST_FILE."
  elif [ -f "$HOST_FILE" ]; then
    append_attr_line "  nix.settings = { max-jobs = $JOBS; cores = $CORES; };"
    info "Wrote max-jobs=$JOBS cores=$CORES to $HOST_FILE for later rebuilds."
  fi
}

generate_hardware() {
  section "Hardware configuration"
  if [ -f "$HW_FILE" ]; then
    info "Keeping the existing $HW_FILE."
  else
    echo "Reads this machine's disks with nixos-generate-config. Run this from"
    echo "the installed system, not the installer ISO, so the UUIDs are real."
    ask_yn "Generate $HW_FILE now?" y || die "Cannot continue without a hardware file."
    nixos-generate-config --show-hardware-config > "$HW_FILE"
    info "Generated $HW_FILE."
  fi
  if grep -q '\./_generic-hardware\.nix' "$HOST_FILE"; then
    sed -i "s|\\./_generic-hardware\\.nix|./$HOST-hardware.nix|g" "$HOST_FILE"
    info "Pointed the host import at ./$HOST-hardware.nix."
  elif ! grep -q "\\./$HOST-hardware\\.nix" "$HOST_FILE"; then
    warn "Could not find the hardware import in $HOST_FILE; add ./$HOST-hardware.nix manually."
  fi
}

git_stage() {
  if [ -d "$REPO/.git" ]; then
    local files=("$HOST_FILE")
    [ -f "$HW_FILE" ] && files+=("$HW_FILE")
    if ! git -C "$REPO" add "${files[@]}" 2>/dev/null; then
      warn "Could not git add the host files. Flake evaluation only sees tracked files."
    fi
  else
    warn "Not a git checkout; flake evaluation may not see the new host files."
  fi
}

do_build() {
  section "Build and activate"
  if [ "$SKIP_BUILD" -eq 1 ]; then
    info "Skipping the build (--skip-build)."
    return 0
  fi

  # Enable flakes for the first switch and pass the same limits to every Nix
  # process (client settings are forwarded to the daemon for builds).
  export NIX_CONFIG="experimental-features = nix-command flakes
max-jobs = $JOBS
cores = $CORES"

  info "Stage 1/3: evaluate $HOST"
  nix eval --raw ".#nixosConfigurations.$HOST.config.system.build.toplevel.drvPath" >/dev/null

  info "Stage 2/3: build the system (no activation yet)"
  nix build --no-link --print-build-logs \
    ".#nixosConfigurations.$HOST.config.system.build.toplevel" \
    --max-jobs "$JOBS" --cores "$CORES"

  info "Stage 3/3: activate with nixos-rebuild switch"
  nixos-rebuild switch --flake ".#$HOST" \
    --max-jobs "$JOBS" --cores "$CORES" --show-trace
}

post_setup() {
  section "Post-install checks"
  if [ "$SKIP_BUILD" -eq 1 ]; then
    info "Build skipped; run the checks after your first switch:"
    echo "  systemctl --failed"
    echo "  ./scripts/provision-secrets.sh --check"
    return 0
  fi

  systemctl --failed --no-legend || true

  local report
  report=$(missing_secret_report) || true
  if [ -n "$report" ]; then
    printf '%s\n' "$report"
    warn "Some secrets required by this profile are still missing."
  else
    info "All secrets required by this profile are present."
  fi

  if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ] && command -v passwd >/dev/null 2>&1; then
    if passwd -S "$USER_NAME" 2>/dev/null | awk '{ print $2 }' | grep -qE '^(L|NP|!)$'; then
      if ask_yn "Set a login password for $USER_NAME now?" y; then
        passwd "$USER_NAME" || warn "Password not set; run: sudo passwd $USER_NAME"
      fi
    fi
  fi
}

# ---------------------------------------------------------------------------
# Argument parsing / validation
# ---------------------------------------------------------------------------
parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --host)
        [ "$#" -ge 2 ] || die "--host needs a value"
        HOST="$2"
        shift 2
        ;;
      --host=*) HOST="${1#*=}"; shift ;;
      --preset)
        [ "$#" -ge 2 ] || die "--preset needs a value"
        PRESET="$2"
        shift 2
        ;;
      --preset=*) PRESET="${1#*=}"; shift ;;
      --customize) CUSTOMIZE=1; shift ;;
      --yes|-y) ASSUME_YES=1; shift ;;
      --jobs)
        [ "$#" -ge 2 ] || die "--jobs needs a value"
        JOBS="$2"
        shift 2
        ;;
      --jobs=*) JOBS="${1#*=}"; shift ;;
      --cores)
        [ "$#" -ge 2 ] || die "--cores needs a value"
        CORES="$2"
        shift 2
        ;;
      --cores=*) CORES="${1#*=}"; shift ;;
      --swap)
        [ "$#" -ge 2 ] || die "--swap needs a value"
        SWAP_SIZE="$2"
        shift 2
        ;;
      --swap=*) SWAP_SIZE="${1#*=}"; shift ;;
      --no-swap) NO_SWAP=1; shift ;;
      --skip-build) SKIP_BUILD=1; shift ;;
      --help|-h) usage; exit 0 ;;
      --) shift; break ;;
      -*) die "Unknown option '$1' (try --help)" ;;
      *)
        [ -z "$HOST" ] || die "More than one host name given"
        HOST="$1"
        shift
        ;;
    esac
  done

  if [ -n "$JOBS" ] && ! [[ "$JOBS" =~ ^[0-9]+$ ]]; then
    die "--jobs must be a positive integer"
  fi
  if [ -n "$CORES" ] && ! [[ "$CORES" =~ ^[0-9]+$ ]]; then
    die "--cores must be a positive integer"
  fi
  case "$PRESET" in
    ""|minimal|desktop|gaming|full|keep) ;;
    *) die "--preset must be one of minimal, desktop, gaming, full or keep" ;;
  esac
}

validate_host() {
  local h="$1"
  [[ "$h" =~ ^[A-Za-z0-9][A-Za-z0-9_-]*$ ]] || return 1
  [ "$h" != "_generic" ] || return 1
  [ "$h" != "generic" ] || return 1
}

validate_machine_hostname() {
  [[ "$1" =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]]
}

validate_username() {
  local u="$1"
  [[ "$u" =~ ^[A-Za-z0-9_][A-Za-z0-9_-]*$ ]] || return 1
  [ "$u" != "root" ] || return 1
}

# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------
main() {
  parse_args "$@"

  [ "$(id -u)" -eq 0 ] || die "Run this with sudo: sudo ./scripts/setup.sh $*"
  command -v nix >/dev/null 2>&1 || die "nix is required."
  command -v nixos-generate-config >/dev/null 2>&1 || die "nixos-generate-config is required (run from an installed NixOS system)."
  command -v nixos-rebuild >/dev/null 2>&1 || die "nixos-rebuild is required."
  command -v git >/dev/null 2>&1 || die "git is required so the new host file is visible to flake evaluation."

  REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
  [ -f "$REPO/flake.nix" ] || die "Cannot find flake.nix under $REPO."
  [ -f "$REPO/hosts/_generic.nix" ] || die "Cannot find hosts/_generic.nix under $REPO."

  if [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != "root" ]; then
    TARGET_USER="$SUDO_USER"
  else
    TARGET_USER="$(getent passwd | awk -F: '$3 >= 1000 && $3 < 65534 { print $1; exit }')"
  fi
  [ -n "$TARGET_USER" ] || die "Could not determine the primary user. Pass one with --host? (set SUDO_USER or run via sudo from your user.)"
  TARGET_HOME="$(getent passwd "$TARGET_USER" | cut -d: -f6)"
  TARGET_HOME="${TARGET_HOME:-/home/$TARGET_USER}"

  while IFS= read -r f; do
    [ -n "$f" ] && AVAILABLE_FEATURES+=("$f")
  done < <(grep -oE '[A-Za-z0-9_]+ = lib\.mkEnableOption' "$REPO/modules/features.nix" \
    | sed 's/[[:space:]]*=.*//' | sort -u || true)
  [ "${#AVAILABLE_FEATURES[@]}" -gt 0 ] || die "Could not read feature options from modules/features.nix."

  # Warn if setup.sh's labels drift from the option registry.
  local f
  for f in "${AVAILABLE_FEATURES[@]}"; do
    if feature_label "$f" | grep -q '^new feature'; then
      warn "setup.sh has no label for my.features.$f (it will still be written to the profile)."
    fi
  done

  section "Host profile"
  if [ -z "$HOST" ]; then
    local default_host
    default_host="$(hostname -s 2>/dev/null || echo nixos)"
    default_host="$(printf '%s' "$default_host" | tr -c 'A-Za-z0-9_-' '-' | sed 's/^-*//; s/-*$//')"
    [ -n "$default_host" ] || default_host="nixos"
    while :; do
      ask "Flake host name (filename under hosts/, no .nix)" "$default_host"
      HOST="$REPLY"
      validate_host "$HOST" && break
      warn "Use letters, digits, underscores or hyphens; '_generic' and 'generic' are reserved."
    done
  fi
  validate_host "$HOST" || die "Invalid host name '$HOST'."

  HOST_FILE="$REPO/hosts/$HOST.nix"
  HW_FILE="$REPO/hosts/$HOST-hardware.nix"
  if [ -f "$HOST_FILE" ]; then
    info "Using the existing profile $HOST_FILE."
  else
    ask_yn "Create $HOST_FILE from the complete template hosts/_generic.nix?" y \
      || die "Create the host file first, then rerun."
    cp "$REPO/hosts/_generic.nix" "$HOST_FILE"
    NEW_HOST=1
    info "Created $HOST_FILE."
  fi

  # `nixified` rebuilds `--flake <dir>#<attr>` from NIXIFIED_FLAKE, which the
  # running system exports. An image built through an alias (this repo's
  # `.#Dramatis`) would otherwise make every shell on the new machine default
  # to that alias. Write the attr this script just created, so the first
  # switch and every later `nixified` run target the new host.
  set_string programs.nixified.flakeAttr "$HOST"
  info "nixified target: .#$HOST (programs.nixified.flakeAttr in $HOST_FILE)."

  if grep -qE '^[[:space:]]*my\.features[[:space:]]*=[[:space:]]*\{' "$HOST_FILE"; then
    HAS_FEATURES_BLOCK=1
  fi
  ensure_profile_completeness

  # --- identity -----------------------------------------------------------
  section "Machine identity"
  local cur_hostname cur_user cur_home cur_cpu
  cur_hostname="$(get_string networking.hostName)"
  [ -n "$cur_hostname" ] || cur_hostname="$HOST"
  cur_user="$(get_string ryoku.host.username)"
  [ -n "$cur_user" ] && [ "$cur_user" != "CHANGE_ME" ] || cur_user="$TARGET_USER"
  cur_home="$(get_string ryoku.host.homeDirectory)"
  [ -n "$cur_home" ] || cur_home="/home/$cur_user"
  cur_cpu="$(get_string myHost.cpuVendor)"
  [ -n "$cur_cpu" ] || cur_cpu="$(detect_cpu_vendor)"

  while :; do
    ask "Hostname" "$cur_hostname"
    MACHINE_HOSTNAME="$REPLY"
    validate_machine_hostname "$MACHINE_HOSTNAME" && break
    warn "Use letters, digits and hyphens (no dots or spaces)."
  done

  while :; do
    ask "Primary username" "$cur_user"
    USER_NAME="$REPLY"
    validate_username "$USER_NAME" && break
    warn "Use letters, digits, underscores or hyphens; 'root' is not allowed."
  done

  local default_home="/home/$USER_NAME"
  [ "$cur_user" = "$USER_NAME" ] && default_home="$cur_home"
  ask "Home directory" "$default_home"
  HOME_DIR="$REPLY"
  [[ "$HOME_DIR" = /* ]] || die "Home directory must be an absolute path."

  ask "CPU vendor (amd or intel)" "$cur_cpu"
  CPU_VENDOR="${REPLY,,}"
  [ "$CPU_VENDOR" = "amd" ] || [ "$CPU_VENDOR" = "intel" ] \
    || die "CPU vendor must be 'amd' or 'intel'."

  set_string networking.hostName "$MACHINE_HOSTNAME"
  set_string ryoku.host.username "$USER_NAME"
  set_string ryoku.host.homeDirectory "$HOME_DIR"
  set_string myHost.cpuVendor "$CPU_VENDOR"
  info "Identity: $USER_NAME@$MACHINE_HOSTNAME ($HOME_DIR), CPU=$CPU_VENDOR."

  # Home-directory secrets must land in the configured account, not the
  # account that happened to run sudo. On a fresh box the configured user is
  # created by the first switch, so rerun setup afterwards if it did not exist.
  if getent passwd "$USER_NAME" >/dev/null 2>&1; then
    TARGET_USER="$USER_NAME"
    TARGET_HOME="$HOME_DIR"
  else
    warn "User $USER_NAME does not exist yet (the first switch creates it)."
    warn "Home-directory secrets will target $TARGET_USER now; rerun setup after the switch."
  fi

  # --- features -----------------------------------------------------------
  section "Feature profile"
  if [ -z "$PRESET" ]; then
    if [ "$ASSUME_YES" -eq 1 ] || [ ! -t 0 ]; then
      if [ "$NEW_HOST" -eq 1 ]; then PRESET=minimal; else PRESET=keep; fi
    else
      local preset_default=1
      [ "$NEW_HOST" -eq 1 ] || preset_default=5
      cat <<'EOF'
Choose a starting point:
  1) Minimal   — Ryoku desktop + the nixified helper only (recommended for a fresh install)
  2) Desktop   — minimal + spell checker, flatpak, AppImage, wallpaper engine,
                 alarm clock, WARP, AI gateways/tooling (larger)
  3) Gaming    — desktop + Steam/Gaming/OBS/Sunshine/controller/bedrock/Epic
                 + Android VMs + media/download tools (much larger)
  4) Full      — every public stack (large; not recommended under 16 GiB)
  5) Keep      — leave this profile's current toggles unchanged
EOF
      ask "Preset [1-5]" "$preset_default"
      case "$REPLY" in
        1) PRESET=minimal ;;
        2) PRESET=desktop ;;
        3) PRESET=gaming ;;
        4) PRESET=full ;;
        5) PRESET=keep ;;
        *) die "Choose 1-5." ;;
      esac
    fi
  fi

  if [ "$PRESET" != "keep" ]; then
    apply_preset "$PRESET"
    info "Applied preset '$PRESET'."
  else
    info "Keeping the existing feature toggles."
  fi

  local review=0
  if [ "$CUSTOMIZE" -eq 1 ] && [ "$ASSUME_YES" -eq 0 ]; then
    review=1
  elif [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ]; then
    if ask_yn "Review every feature toggle individually?" n; then
      review=1
    fi
  fi
  if [ "$review" -eq 1 ]; then
    echo "Answer y to enable, n to disable. The current value is the default."
    for f in "${AVAILABLE_FEATURES[@]}"; do
      local cur def
      cur=$(get_feature "$f")
      if [ "$cur" = true ]; then def=y; else def=n; fi
      if ask_yn "  $f — $(feature_label "$f")" "$def"; then
        set_feature "$f" true
      else
        set_feature "$f" false
      fi
    done
  fi
  info "Enabled: $(print_enabled_features)"

  # --- optional downloads / services -------------------------------------
  section "Optional downloads and services"
  if [ "$(get_feature spellChecker)" = true ]; then
    prompt_bool my.preflight.languagetoolNgrams \
      "Enable LanguageTool n-gram download (~8.9 GiB compressed, skip-if-present)?" n
  fi
  if [ "$(get_feature waydroid)" = true ]; then
    prompt_bool my.preflight.waydroidImages \
      "Enable headless Waydroid image provisioning (skip-if-present)?" n
  fi
  if [ "$(get_feature breezeTts)" = true ]; then
    prompt_bool my.preflight.breezeTtsModels \
      "Enable Breeze TTS checkpoint download (~7 GiB, skip-if-present)?" n
  fi
  if [ "$(get_feature aiRepair)" = true ]; then
    prompt_bool my.preflight.salukiModel \
      "Enable the Saluki 27B model download (~7.9 GiB)?" n
  fi
  if [ "$(get_feature dramatis)" = true ]; then
    prompt_bool my.preflight.agevisionModels \
      "Enable public AgeVision ONNX model downloads?" n
  fi
  prompt_bool my.persistentShell.enable \
    "Enable the persistent terminal hub (tmux + mosh + sshd)?" n

  # --- hardware -----------------------------------------------------------
  # Generate before creating swap so nixos-generate-config cannot add a
  # duplicate /swap/swapfile entry; configuration.nix owns the swapfile.
  generate_hardware

  # --- swap ---------------------------------------------------------------
  section "Swap / build headroom"
  ensure_swap

  # --- build limits -------------------------------------------------------
  section "Build resources"
  choose_build_limits

  # --- secrets ------------------------------------------------------------
  run_secrets

  # --- summary ------------------------------------------------------------
  section "Summary"
  cat <<EOF
  Flake attribute : $HOST
  Host file       : $HOST_FILE
  Hostname        : $MACHINE_HOSTNAME
  Primary user    : $USER_NAME ($HOME_DIR)
  CPU vendor      : $CPU_VENDOR
  Enabled         : $(print_enabled_features)
  Build           : max-jobs=$JOBS, cores=$CORES
  Activate        : $([ "$SKIP_BUILD" -eq 1 ] && echo "no (--skip-build)" || echo "nixos-rebuild switch --flake .#$HOST")
EOF

  if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ]; then
    ask_yn "Proceed with the build and switch?" y || die "Stopped before building. Your profile changes are saved."
  fi

  git_stage
  do_build
  post_setup

  section "Done"
  cat <<EOF
Next steps:
  - Reboot once (kernel/display-manager/services take effect cleanly).
  - Set the login password if you skipped it: sudo passwd $USER_NAME
  - Fill any remaining secrets: sudo nano /etc/secrets/hermes.env
    then: ./scripts/provision-secrets.sh --check
  - Optional remote access: sudo tailscale up
    Put the MagicDNS URL in myPlatform.corsOrigins in $HOST_FILE, then:
    sudo nixos-rebuild switch --flake ~/nixos#$HOST
  - Future rebuilds: nixified switch (or sudo nixos-rebuild switch --flake ~/nixos#$HOST)
EOF
}

trap 'status=$?; if [ "$status" -ne 0 ]; then printf "\n"; warn "Setup stopped with status $status."; if [ -n "${HOST:-}" ]; then warn "If the build ran out of memory, retry with: sudo ./scripts/setup.sh --host $HOST --jobs 1 --cores 1"; fi; fi' EXIT

main "$@"
