#!/usr/bin/env bash
# scripts/install-to-disk.sh — guided installer for this flake, run from the
# USB image (docs/USB.md). It is destructive on purpose: it wipes the disk you
# name, so every choice is printed and confirmed.
#
# It creates the layout configuration.nix expects:
#
#   /boot       1 GiB vfat (ESP, label NIXBOOT)
#   /           btrfs subvol=@            compress=zstd:3,noatime
#   /home       btrfs subvol=@home        compress=zstd:3,noatime
#   /nix        btrfs subvol=@nix         compress=zstd:3,noatime
#   /swap       btrfs subvol=@swap        nodatacow,noatime + /swap/swapfile
#   /.snapshots btrfs subvol=@snapshots   noatime
#
# It then generates the machine's hardware file, writes hosts/<host>.nix from
# hosts/_generic.nix, creates the primary user with the password you type and
# runs `nixos-install --flake`. zram swap is always on (configuration.nix), so
# the machine swaps even before /swap/swapfile is used.
#
# Usage, on the USB image as root:
#   install-to-disk.sh
#
# Flags (automation and testing):
#   --device /dev/sdX   disk to erase (skips the menu)
#   --host NAME         flake attribute / hosts/NAME.nix (default: machine NAME)
#   --user NAME         primary user (default: same as --host)
#   --hostname NAME     networking.hostName (default: same as --host)
#   --password PW       primary user's password (otherwise prompted)
#   --jobs N            derivations built at the same time (default: 1 — more
#                       than one at a time is what OOM-kills this build)
#   --cores N           compiler jobs inside each derivation (default: as many
#                       as the RAM holds, up to one per CPU)
#   --swap SIZE         swapfile size (default: 16G, 8G, or 4G by disk size)
#   --flake-dir DIR     checkout to install (default: /etc/nixos-flake)
#   --mount-point DIR   where the target is mounted while installing (/mnt)
#   --yes               no prompts; also needs --force unless the target is a
#                       loop device (so tests cannot wipe a real disk by typo)
#   --force             allow --yes on a non-loop device, and skip the
#                       network preflight that refuses to wipe a disk offline
#   --skip-install      partition, format, mount and write the profiles, then
#                       stop (leaves the target mounted at /mnt)
#   --repair            do not install: repair the boot loader of a system that
#                       is already on a disk (scripts/repair-boot.sh)
#   --help, -h          this text
set -euo pipefail
# errtrace: the ERR trap below must fire for a failure inside a function
# (partition_and_mount, install_system, ...), not only at top level.
set -E

MNT=/mnt
WORK=/tmp/ryoku-install-flake
FLAKE_SRC=/etc/nixos-flake

DEVICE=""
HOST=""
USER_NAME=""
MACHINE_HOSTNAME=""
PASSWORD=""
SWAP_SIZE=""
JOBS=""
CORES=""
ASSUME_YES=0
FORCE=0
SKIP_INSTALL=0
REPAIR=0

if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  C_RESET=$'\033[0m'; C_BOLD=$'\033[1m'; C_DIM=$'\033[2m'
  C_CYAN=$'\033[36m'; C_GREEN=$'\033[32m'; C_YELLOW=$'\033[33m'; C_RED=$'\033[31m'
else
  C_RESET=''; C_BOLD=''; C_DIM=''; C_CYAN=''; C_GREEN=''; C_YELLOW=''; C_RED=''
fi

# Every run is kept in a file. When a step fails the console has usually
# scrolled away (or the stick is rebooted), and the reason is the only thing
# that can turn "it just fails" into something fixable.
STAGE=startup
LOG=/tmp/ryoku-install.log
if ! : > "$LOG" 2>/dev/null; then
  # A log left behind by an earlier run (or another user) must not cost us the
  # log of this one.
  LOG="/tmp/ryoku-install.$$.log"
  : > "$LOG" 2>/dev/null || LOG=/dev/null
fi
exec > >(tee -a "$LOG") 2>&1

info() { printf '%s==>%s %s\n' "$C_GREEN" "$C_RESET" "$*"; }
warn() { printf '%swarning:%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2; }
die() {
  printf '%serror:%s %s\n' "$C_RED" "$C_RESET" "$*" >&2
  [ "$LOG" != /dev/null ] && printf '  log     : %s\n' "$LOG" >&2
  exit 1
}
section() { STAGE="$*"; printf '\n%s%s==> %s%s\n' "$C_CYAN" "$C_BOLD" "$*" "$C_RESET"; }

# `set -e` alone stops on the first failing command and says nothing about
# which step it was, leaving the user at a bare root prompt.
on_error() {
  local rc=$?
  printf '\n%serror:%s the install stopped during "%s" (exit %s).\n' \
    "$C_RED" "$C_RESET" "$STAGE" "$rc" >&2
  printf '  The cause is the last error printed above this line.\n' >&2
  [ "$LOG" != /dev/null ] && printf '  log     : %s\n' "$LOG" >&2
  if mountpoint -q "$MNT" 2>/dev/null \
     && mkdir -p "$MNT/var/log" 2>/dev/null \
     && cp -f "$LOG" "$MNT/var/log/ryoku-install.log" 2>/dev/null; then
    printf '  kept on : %s\n' "$MNT/var/log/ryoku-install.log" >&2
  fi
  if dmesg 2>/dev/null | grep -qE 'Out of memory: Killed process|oom-kill:'; then
    printf '  The kernel log shows an out-of-memory kill: the build ran out of RAM.\n' >&2
    printf '  Rerun with fewer compiler threads: --jobs 1 --cores 2.\n' >&2
  fi
  printf '  The disk may be partially installed. Rerunning this installer\n' >&2
  printf '  repartitions it and starts over.\n' >&2
  exit "$rc"
}
trap on_error ERR

usage() { sed -n '2,/^set -euo/{/^set -euo/d;p}' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

ask() {
  local prompt="$1" default="${2-}" reply=""
  if [ "$ASSUME_YES" -eq 1 ] || [ ! -t 0 ]; then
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

ask_yn() {
  local prompt="$1" default="${2:-n}" reply
  default="${default,,}"
  if [ "$ASSUME_YES" -eq 1 ] || [ ! -t 0 ]; then
    [ "$default" = y ]
    return
  fi
  while :; do
    read -r -p "$prompt [$default]: " reply || reply=""
    reply="${reply:-$default}"
    case "${reply,,}" in
      y|yes) return 0 ;;
      n|no) return 1 ;;
      *) echo "Answer y or n." ;;
    esac
  done
}

section_banner() {
  printf '\n%s%sRyoku NixOS installer%s\n' "$C_BOLD" "$C_CYAN" "$C_RESET"
  printf '%sThis erases the disk you choose and installs this flake on it.%s\n' "$C_DIM" "$C_RESET"
  printf '%sThe checkout being installed is at %s.%s\n' "$C_DIM" "$FLAKE_SRC" "$C_RESET"
}

# --- argument parsing -------------------------------------------------------
parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --device) DEVICE="${2:?--device needs a value}"; shift 2 ;;
      --device=*) DEVICE="${1#*=}"; shift ;;
      --host) HOST="${2:?--host needs a value}"; shift 2 ;;
      --host=*) HOST="${1#*=}"; shift ;;
      --user) USER_NAME="${2:?--user needs a value}"; shift 2 ;;
      --user=*) USER_NAME="${1#*=}"; shift ;;
      --hostname) MACHINE_HOSTNAME="${2:?--hostname needs a value}"; shift 2 ;;
      --hostname=*) MACHINE_HOSTNAME="${1#*=}"; shift ;;
      --password) PASSWORD="${2:?--password needs a value}"; shift 2 ;;
      --password=*) PASSWORD="${1#*=}"; shift ;;
      --jobs) JOBS="${2:?--jobs needs a value}"; shift 2 ;;
      --jobs=*) JOBS="${1#*=}"; shift ;;
      --cores) CORES="${2:?--cores needs a value}"; shift 2 ;;
      --cores=*) CORES="${1#*=}"; shift ;;
      --swap) SWAP_SIZE="${2:?--swap needs a value}"; shift 2 ;;
      --swap=*) SWAP_SIZE="${1#*=}"; shift ;;
      --flake-dir) FLAKE_SRC="${2:?--flake-dir needs a value}"; shift 2 ;;
      --flake-dir=*) FLAKE_SRC="${1#*=}"; shift ;;
      --mount-point) MNT="${2:?--mount-point needs a value}"; shift 2 ;;
      --mount-point=*) MNT="${1#*=}"; shift ;;
      --yes|-y) ASSUME_YES=1; shift ;;
      --force) FORCE=1; shift ;;
      --skip-install) SKIP_INSTALL=1; shift ;;
      --repair) REPAIR=1; shift ;;
      --help|-h) usage; exit 0 ;;
      -*) die "unknown option '$1' (try --help)" ;;
      *) die "unexpected argument '$1' (try --help)" ;;
    esac
  done
}

# --- validation -------------------------------------------------------------
valid_name() { [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9_-]*$ ]]; }
valid_hostname() { [[ "$1" =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$ ]]; }

require_root() {
  [ "$(id -u)" -eq 0 ] || die "run this as root (it partitions disks)."
  for c in sgdisk mkfs.vfat mkfs.btrfs btrfs nixos-generate-config nixos-install blkid lsblk; do
    command -v "$c" >/dev/null 2>&1 || die "'$c' is missing from this image (expected on the USB installer)."
  done
  [ -f "$FLAKE_SRC/flake.nix" ] || die "no flake at $FLAKE_SRC (pass --flake-dir)."
}

# The device this live image boots from, so it is never offered as a target.
live_disk() {
  local dev parent root_src root_parents
  dev=$(blkid -t TYPE=iso9660 -o device 2>/dev/null | head -n1 || true)
  if [ -n "$dev" ]; then
    parent=$(lsblk -no PKNAME "$dev" 2>/dev/null | head -n1 || true)
    [ -n "$parent" ] && printf '%s\n' "$parent"
  fi
  # Booted from a normal system (not the ISO): also protect its root disk.
  root_src=$(findmnt -no SOURCE / 2>/dev/null || true)
  root_parents=$(lsblk -no PKNAME "$root_src" 2>/dev/null | head -n1 || true)
  if [ -n "$root_parents" ]; then printf '%s\n' "$root_parents"; fi
}

disk_in_use() {
  local dev="$1"
  lsblk -rno MOUNTPOINT "$dev" 2>/dev/null | grep -q .
}

candidate_disks() {
  local d name live
  live=$(live_disk)
  for d in /sys/block/*; do
    name=${d##*/}
    # Only real disks: skip loop, zram, ram, dm, md (no device symlink).
    [ -e "$d/device" ] || continue
    [ "$(cat "$d/removable" 2>/dev/null || echo 0)" = "0" ] || continue
    [ -n "$live" ] && [ "$name" = "$live" ] && continue
    disk_in_use "/dev/$name" && continue
    printf '/dev/%s\n' "$name"
  done
}

choose_disk() {
  local i=1 d name size model
  local -a disks=()
  while IFS= read -r d; do disks+=("$d"); done < <(candidate_disks)
  [ "${#disks[@]}" -gt 0 ] || die "no internal disk found. Plug the target disk in, or pass --device."

  echo "Disks that can be erased and installed onto:"
  for d in "${disks[@]}"; do
    name=$(basename "$d")
    size=$(lsblk -dno SIZE "$d")
    model=$(lsblk -dno MODEL "$d" | sed 's/[[:space:]]*$//')
    printf '  %d) %-12s %6s  %s\n' "$i" "$name" "$size" "$model"
    i=$((i + 1))
  done
  while :; do
    ask "Disk to erase [1-${#disks[@]}]" "1"
    [[ "$REPLY" =~ ^[0-9]+$ ]] || { warn "Enter a number."; continue; }
    [ "$REPLY" -ge 1 ] && [ "$REPLY" -le "${#disks[@]}" ] || { warn "Out of range."; continue; }
    DEVICE="${disks[$((REPLY - 1))]}"
    break
  done
}

show_target() {
  local disk="$1"
  section "Target disk /dev/$(basename "$disk")"
  lsblk -o NAME,SIZE,TYPE,FSTYPE,LABEL,MOUNTPOINT "$disk"
  if [ "$(blockdev --getsize64 "$disk")" -lt $((48 * 1024 * 1024 * 1024)) ]; then
    warn "This disk is smaller than 48 GiB; it is enough for a minimal install but tight."
  fi
}

confirm_target() {
  local disk="$1" name answer
  name=$(basename "$disk")
  if [ "$ASSUME_YES" -eq 1 ]; then
    if [ ! -b "$(readlink -f "$disk")" ]; then die "--device must be a block device"; fi
    if ! lsblk -dno NAME "$disk" | grep -q '^loop'; then
      [ "$FORCE" -eq 1 ] || die "--yes on a real disk ($disk) also requires --force."
    fi
    return 0
  fi
  printf '\n%sEverything on /dev/%s is about to be destroyed.%s\n' "$C_RED" "$name" "$C_RESET"
  printf 'Type %s%s%s to continue, anything else aborts: ' "$C_BOLD" "$name" "$C_RESET"
  read -r answer || answer=""
  [ "$answer" = "$name" ] || die "not confirmed; nothing was written."
  ask_yn "Last chance: wipe /dev/$name and install?" n || die "aborted; nothing was written."
}

# Default host name: the live image's hostname, bumped past any host file the
# checkout already carries. Every image carries hosts/nixos.nix, so the plain
# hostname "nixos" would collide on the first Enter press.
default_host_name() {
  local base candidate n=1
  base=$(hostname -s 2>/dev/null || echo ryoku)
  base=$(printf '%s' "$base" | tr -c 'A-Za-z0-9_-' '-' | sed 's/^-*//; s/-*$//')
  [ -n "$base" ] || base=ryoku
  candidate="$base"
  while [ -e "$FLAKE_SRC/hosts/$candidate.nix" ]; do
    n=$((n + 1))
    candidate="${base}-${n}"
  done
  printf '%s' "$candidate"
}

asked_identity() {
  local default_host

  if [ -z "$HOST" ]; then
    default_host=$(default_host_name)
    while :; do
      ask "Flake host name (hosts/<name>.nix)" "$default_host"
      HOST="$REPLY"
      if ! valid_name "$HOST" || [ "$HOST" = "_generic" ]; then
        warn "Use letters, digits, _ or - (not _generic)."
        continue
      fi
      if [ -e "$FLAKE_SRC/hosts/$HOST.nix" ]; then
        warn "hosts/$HOST.nix already exists in this checkout; pick another name."
        default_host=$(default_host_name)
        continue
      fi
      break
    done
  fi
  valid_name "$HOST" || die "invalid host name '$HOST' (letters, digits, _ and -, not _generic)."
  [ "$HOST" != "_generic" ] || die "'_generic' is the template, not a host."

  if [ -z "$USER_NAME" ]; then
    ask "Primary username" "${HOST}"
    USER_NAME="$REPLY"
  fi
  valid_name "$USER_NAME" || die "invalid username '$USER_NAME'."
  [ "$USER_NAME" != "root" ] || die "the primary user cannot be root."

  if [ -z "$MACHINE_HOSTNAME" ]; then
    ask "Hostname" "$HOST"
    MACHINE_HOSTNAME="$REPLY"
  fi
  valid_hostname "$MACHINE_HOSTNAME" || die "invalid hostname '$MACHINE_HOSTNAME'."

  if [ "$ASSUME_YES" -eq 0 ] && [ -z "$PASSWORD" ]; then
    local p1 p2
    while :; do
      read -rsp "Password for $USER_NAME: " p1 || true; echo
      read -rsp "Repeat password: " p2 || true; echo
      if [ -z "$p1" ]; then warn "Password cannot be empty."; continue; fi
      if [ "$p1" != "$p2" ]; then warn "Passwords do not match."; continue; fi
      PASSWORD="$p1"
      break
    done
  fi
}

# --- flake preparation (before anything is written to disk) ------------------
prepare_flake() {
  local host_file
  section "Preparing the checkout"
  if [ -e "$WORK" ] || [ -L "$WORK" ]; then rm -rf "$WORK"; fi
  # /etc/nixos-flake is a symlink into the read-only store. cp -a would copy
  # the link itself, and every chmod below would then fail with EROFS, so copy
  # the target's contents instead.
  mkdir -p "$WORK"
  cp -a "$(readlink -f "$FLAKE_SRC")/." "$WORK/"
  chmod -R u+w "$WORK"
  [ -f "$WORK/hosts/_generic.nix" ] || die "$WORK does not contain the checkout (hosts/_generic.nix missing)."
  host_file="$WORK/hosts/$HOST.nix"
  if [ -e "$host_file" ]; then
    die "$host_file already exists in this checkout; pick another host name (it is not overwritten)."
  fi
  [ -f "$WORK/hosts/_generic.nix" ] || die "$WORK/hosts/_generic.nix is missing."
  info "Checkout copied to $WORK (writable; the image itself is read-only)."
}

# --- network preflight ------------------------------------------------------
# cache.nixos.org is where nixos-install gets everything it does not build, so
# reaching it is the actual requirement. The bash /dev/tcp probe needs nothing
# installed beyond the shell that is already running.
network_ok() {
  ( exec 3<>/dev/tcp/cache.nixos.org/443 ) 2>/dev/null
}

wait_for_network() {
  local i
  for i in 1 2 3 4 5 6 7 8 9 10; do
    network_ok && return 0
    sleep 1
  done
  return 1
}

wifi_devices() {
  command -v nmcli >/dev/null 2>&1 || return 0
  nmcli -t -f DEVICE,TYPE device status 2>/dev/null | awk -F: '$2 == "wifi" { print $1 }'
}

# Runs before the disk is touched: an offline install leaves a wiped machine
# and no system, which is the worst outcome this installer can produce.
ensure_network() {
  section "Network"
  if wait_for_network; then
    info "Online: cache.nixos.org is reachable."
    return 0
  fi
  warn "No internet. nixos-install downloads this flake's inputs and builds from cache.nixos.org, so it cannot finish offline."
  if [ "$ASSUME_YES" -eq 1 ]; then
    [ "$FORCE" -eq 1 ] || die "no network; refusing to wipe the disk (pass --force to install anyway)."
    warn "--force given: continuing without a network; nixos-install will fail."
    return 0
  fi

  local wifi reply
  wifi=$(wifi_devices | tr '\n' ' ')
  if [ -n "$wifi" ]; then
    info "Wi-Fi hardware: ${wifi% }"
  else
    warn "No Wi-Fi device detected. If this machine has an ethernet port, a cable works too; otherwise check the card's firmware with: dmesg | grep -i firmware"
  fi
  cat <<'EOF'
Connect with NetworkManager's text UI: choose your network, type the Wi-Fi
password, then Back/Quit to come back here. The connection stays up for the
whole install; this installer and nmtui share the console.
EOF
  while :; do
    printf '\n[Enter] open nmtui   [r] check again   [s] install anyway   [q] quit: '
    read -r reply || reply=q
    case "${reply,,}" in
      ""|n|nmtui) nmtui || true ;;
      r) ;;
      s)
        ask_yn "Install without a network? nixos-install will not be able to finish" n || continue
        return 0
        ;;
      q) die "aborted; nothing was written." ;;
      *) warn "answer Enter, r, s or q."; continue ;;
    esac
    if wait_for_network; then
      info "Online: cache.nixos.org is reachable."
      return 0
    fi
    warn "Still offline (has the association finished? try again in a moment)."
  done
}

# --- partitioning / formatting ----------------------------------------------
part_dev() {
  local dev="$1" n="$2"
  case "$dev" in
    *[0-9]) printf '%sp%s\n' "$dev" "$n" ;;
    *) printf '%s%s\n' "$dev" "$n" ;;
  esac
}

default_swap() {
  local bytes="$1"
  if [ "$bytes" -ge $((120 * 1024 * 1024 * 1024)) ]; then echo 16G
  elif [ "$bytes" -ge $((60 * 1024 * 1024 * 1024)) ]; then echo 8G
  else echo 4G; fi
}

partition_and_mount() {
  local disk="$1" esp root bytes
  bytes=$(blockdev --getsize64 "$disk")
  [ -n "$SWAP_SIZE" ] || SWAP_SIZE=$(default_swap "$bytes")
  esp=$(part_dev "$disk" 1)
  root=$(part_dev "$disk" 2)

  section "Partitioning $(basename "$disk")"
  info "GPT: 1 GiB EFI system partition + the rest as btrfs."
  sgdisk --zap-all "$disk"
  sgdisk -n "1:0:+1G" -t "1:ef00" -c "1:NIXBOOT" "$disk"
  sgdisk -n "2:0:0" -t "2:8300" -c "2:NIXROOT" "$disk"
  partprobe "$disk" 2>/dev/null || blockdev --rereadpt "$disk" 2>/dev/null || true
  udevadm settle 2>/dev/null || true
  [ -b "$esp" ] && [ -b "$root" ] || die "partitions did not appear ($esp, $root)."

  section "Formatting"
  mkfs.vfat -F 32 -n NIXBOOT "$esp"
  mkfs.btrfs -f -L NIXROOT "$root"

  section "btrfs subvolumes"
  mount "$root" "$MNT"
  for sub in @ @nix @home @swap @snapshots; do
    btrfs subvolume create "$MNT/$sub"
  done
  umount "$MNT"

  mount -o subvol=@,compress=zstd:3,noatime "$root" "$MNT"
  mkdir -p "$MNT"/{boot,nix,home,swap,.snapshots}
  mount -o subvol=@nix,compress=zstd:3,noatime "$root" "$MNT/nix"
  mount -o subvol=@home,compress=zstd:3,noatime "$root" "$MNT/home"
  mount -o subvol=@swap,nodatacow,noatime "$root" "$MNT/swap"
  mount -o subvol=@snapshots,noatime "$root" "$MNT/.snapshots"
  mount "$esp" "$MNT/boot"

  section "Swapfile on @swap"
  btrfs filesystem mkswapfile --size "$SWAP_SIZE" "$MNT/swap/swapfile"
  chmod 600 "$MNT/swap/swapfile"
  info "Created $SWAP_SIZE /swap/swapfile (zram swap is on as well)."

  # nixos-install builds the target's *own* store, and this flake's system
  # closure is about 33 GiB for a fresh profile (measured). On a smaller disk
  # the build dies hours in with ENOSPC, which looks like a random failure.
  local avail
  avail=$(df -B1 --output=avail "$MNT" 2>/dev/null | tail -n1 || true)
  if [ -n "$avail" ] && [ "$avail" -lt $((30 * 1024 * 1024 * 1024)) ]; then
    warn "only $((avail / 1073741824)) GiB free after formatting, but the system that gets built here needs about 33 GiB."
    ask_yn "Install anyway?" n || die "aborted before installing anything."
  fi

  findmnt -Rno TARGET "$MNT"
  df -h "$MNT" | tail -n1
}

# Insert an attribute line inside the module's final `}` (the template ends
# with a bare closing brace, so appending at EOF would be invalid Nix).
insert_attr() {
  local file="$1" line="$2" tmp
  tmp="$file.tmp.$$"
  awk -v line="$line" '
    { lines[NR] = $0 }
    END {
      last = 0
      for (i = 1; i <= NR; i++)
        if (lines[i] ~ /^[[:space:]]*\}[[:space:]]*;?[[:space:]]*$/) last = i
      for (i = 1; i <= NR; i++) {
        if (i == last) print line
        print lines[i]
      }
    }
  ' "$file" > "$tmp" && mv "$tmp" "$file"
}

# nixos-generate-config keeps only the subvolume option, dropping the
# compression/noatime/nodatacow settings configuration.nix expects and the
# neededForBoot flag the template sets. Rewrite those lines canonically.
canonical_hardware() {
  local hw="$1" tmp mount
  tmp="$hw.tmp.$$"
  awk '
    /^[[:space:]]*fileSystems\."/ {
      match($0, /fileSystems\.[^=]*/)
      mount = substr($0, RSTART, RLENGTH)
      gsub(/[[:space:]]/, "", mount)
    }
    /^[[:space:]]*options[[:space:]]*=[[:space:]]*\[/ {
      print_options = 1
      if (mount == "fileSystems.\"/\"") {
        print "      options = [ \"subvol=@\" \"compress=zstd:3\" \"noatime\" ];"; print "      neededForBoot = true;"
      } else if (mount == "fileSystems.\"/nix\"") {
        print "      options = [ \"subvol=@nix\" \"compress=zstd:3\" \"noatime\" ];"; print "      neededForBoot = true;"
      } else if (mount == "fileSystems.\"/home\"") {
        print "      options = [ \"subvol=@home\" \"compress=zstd:3\" \"noatime\" ];";
      } else if (mount == "fileSystems.\"/swap\"") {
        print "      options = [ \"subvol=@swap\" \"nodatacow\" \"noatime\" ];";
      } else if (mount == "fileSystems.\"/.snapshots\"") {
        print "      options = [ \"subvol=@snapshots\" \"noatime\" ];";
      } else {
        print
      }
      next
    }
    { print }
  ' "$hw" > "$tmp" && mv "$tmp" "$hw"
}

# --- profiles ---------------------------------------------------------------
write_profiles() {
  local disk="$1" host_file hw_src hw_dst vendor
  host_file="$WORK/hosts/$HOST.nix"

  # How hard this machine builds. Detected before the host file is written so
  # the installed system keeps the same numbers for every later rebuild.
  section "Build resources"
  detect_build_limits
  hw_dst="$WORK/hosts/$HOST-hardware.nix"
  hw_src="$MNT/etc/nixos/hardware-configuration.nix"

  section "Hardware configuration"
  nixos-generate-config --root "$MNT"
  [ -f "$hw_src" ] || die "nixos-generate-config did not write $hw_src."
  # The live image itself may be swapping to zram; that is not a property of
  # the target machine, so drop any zram entry the scan picked up.
  sed -i '/\/dev\/zram/d' "$hw_src"
  canonical_hardware "$hw_src"
  cp "$hw_src" "$hw_dst"

  section "Host profile"
  # The template is the minimal profile: nixified on, every other toggle off.
  # That is the point of the ISO install — the fewest packages to fetch and
  # build, and none running that the person did not ask for. setup.sh toggles
  # the rest later; the summary prints how.
  cp "$WORK/hosts/_generic.nix" "$host_file"
  vendor=amd
  grep -qi 'GenuineIntel' /proc/cpuinfo 2>/dev/null && vendor=intel

  sed -i \
    -e "s|imports = \[ ./_generic-hardware.nix \];|imports = [ ./$HOST-hardware.nix ];|" \
    -e "s|^  networking.hostName = \"nixos\";|  networking.hostName = \"$MACHINE_HOSTNAME\";|" \
    -e "s|^  ryoku.host.username = \"CHANGE_ME\";|  ryoku.host.username = \"$USER_NAME\";|" \
    -e "s|^  myHost.cpuVendor = \"amd\";|  myHost.cpuVendor = \"$vendor\";|" \
    "$host_file"

  # @swap exists and holds the swapfile, so the "no swap subvolume" opt-out
  # in the template must not survive.
  sed -i '/^[[:space:]]*swapDevices[[:space:]]*=[[:space:]]*lib\.mkForce/d' "$host_file"

  # Pin what `nixified switch/update` rebuilds to the host just created.
  if grep -q '^  # programs.nixified.flakeAttr' "$host_file"; then
    sed -i "s|^  # programs.nixified.flakeAttr = \"<host>\";|  programs.nixified.flakeAttr = \"$HOST\";|" "$host_file"
  else
    printf '  programs.nixified.flakeAttr = "%s";\n' "$HOST" >> "$host_file"
  fi

  # The build parallelism this install used, kept for the installed system:
  # without it a later `nixos-rebuild` falls back to NixOS' default of one
  # build per CPU with every core inside each (a 12-core box starts 144
  # compilers, which is both slower and an OOM). One build, wide inside, is
  # the setting that survives a small machine. modules/build-limits.nix is
  # only the fallback for a host that sets nothing.
  insert_attr "$host_file" "  nix.settings = { max-jobs = $JOBS; cores = $CORES; };"

  # The account's password. A hash (not the plaintext) goes into the profile,
  # so nixos-install creates the user with it and nothing needs chpasswd
  # inside the chroot.
  if [ -n "$PASSWORD" ]; then
    local hash
    hash=$(openssl passwd -6 -salt "$(openssl rand -hex 8)" "$PASSWORD") \
      || die "could not hash the password (is openssl available?)."
    insert_attr "$host_file" "  users.users.\"$USER_NAME\".initialHashedPassword = \"$hash\";"
  fi

  # Flake evaluation only sees git-tracked files if this checkout has a .git.
  if [ -d "$WORK/.git" ]; then git -C "$WORK" add -A; fi

  info "Wrote hosts/$HOST.nix and hosts/$HOST-hardware.nix."
  grep -nE 'ryoku\.host\.username|networking\.hostName|programs\.nixified\.flakeAttr|myHost\.cpuVendor|imports' "$host_file" | sed 's/^/  /'
}

# --- install ----------------------------------------------------------------
# --- boot loader check ------------------------------------------------------
# `nixos-install`'s last step is switch-to-configuration boot, which for this
# flake is the limine installer: it writes <ESP>/limine/ and then adds a
# firmware entry with efibootmgr. That needs a UEFI-booted live medium and
# writable EFI variables; when it fails, the whole system is installed and
# nothing boots. Put limine at the path firmware falls back to
# (EFI/BOOT/BOOTX64.EFI) so the disk boots regardless.
ensure_boot_entry() {
  local reason="${1:-after install}" esp
  local -a args
  if [ -f "$MNT/boot/EFI/BOOT/BOOTX64.EFI" ]; then
    info "Boot loader present: /boot/EFI/BOOT/BOOTX64.EFI ($reason)."
    return 0
  fi
  warn "no boot path firmware finds on its own ($reason); installing the fallback loader."
  # Hand over the device backing $MNT/boot. A target that has not booted yet
  # has no /etc/fstab (NixOS writes it during activation at first boot, not
  # during nixos-install), so repair-boot cannot read the ESP out of it.
  esp=$(findmnt -no SOURCE --target "$MNT/boot" 2>/dev/null | head -n1 || true)
  [ -n "$esp" ] && esp=$(readlink -f "${esp%%\[*}")
  [ -n "$esp" ] && args+=(--boot "$esp")
  [ -n "$DEVICE" ] && args+=(--device "$DEVICE")
  if /etc/ryoku-installer/repair-boot.sh \
       --root-mount "$MNT" --boot-mount "$MNT/boot" "${args[@]}" --yes; then
    info "Boot loader installed at /boot/EFI/BOOT/BOOTX64.EFI."
  else
    warn "could not install a fallback loader; the disk may not boot."
    return 1
  fi
}

# How hard to build. Memory, not CPU, is the limit here, and it is the thing
# that has actually killed installs on this image: `max-jobs > 1` runs several
# derivations at once, each one a whole toolchain's worth of compiler RAM, and
# the kernel's OOM killer takes the biggest process it finds — the build, and
# with it the console, which lands the user back at a root prompt mid-install.
# (The old note in hosts/_generic.nix said the same: "building many derivations
# at once is what triggered the OOM".) So: exactly one derivation at a time,
# and the speed bought inside it instead, with as many compiler threads as the
  # RAM holds (~2 GiB per thread, which is the peak of a compile-heavy
  # derivation; zram and the target's swapfile cover the rest). A 12-core /
  # 15 GiB machine gets 1 x 7 rather than 1 x 2 — still none of the 12 x 12
  # process storm NixOS' own default would start.
detect_build_limits() {
  local ncpu ram_gib
  ncpu=$(nproc 2>/dev/null || echo 1)
  [ "$ncpu" -ge 1 ] 2>/dev/null || ncpu=1
  ram_gib=$(( $(awk '/^MemTotal:/{print $2}' /proc/meminfo 2>/dev/null || echo 0) / 1048576 ))
  if [ -z "$JOBS" ]; then JOBS=1; fi
  [ "$JOBS" -ge 1 ] 2>/dev/null || die "--jobs must be a number >= 1."
  if [ -z "$CORES" ]; then
    CORES=$(( ram_gib / 2 ))
    [ "$CORES" -lt 2 ] && CORES=2
    [ "$CORES" -gt "$ncpu" ] && CORES=$ncpu
  fi
  [ "$CORES" -ge 1 ] 2>/dev/null || die "--cores must be a number >= 1."
  info "Building with max-jobs=$JOBS cores=$CORES (${ncpu} CPUs, ${ram_gib} GiB RAM)."
  if [ "$JOBS" -gt 1 ]; then
    warn "max-jobs=$JOBS builds that many derivations at once; more than one is what has OOM-killed installs on this image. --jobs 1 --cores $CORES is the setting that finishes."
  fi
  if [ $(( JOBS * CORES )) -gt "$ncpu" ]; then
    warn "$(( JOBS * CORES )) compiler threads on ${ncpu} CPUs; they will time-share."
  fi
}

install_system() {
  section "Evaluating $HOST"
  nix eval --raw "$WORK#nixosConfigurations.$HOST.config.system.build.toplevel.drvPath" >/dev/null \
    || die "the generated configuration does not evaluate; nothing was built (the disk is already formatted: rerun or fix by hand)."

  # The build's compilers are what the OOM killer takes, and this machine may
  # not have much RAM. The target's swapfile was created while partitioning, so
  # let the live system swap into it for the duration instead of losing the
  # install (and the console with it) halfway through.
  local swapped=0
  if [ -f "$MNT/swap/swapfile" ] \
     && ! swapon --show=NAME --noheadings 2>/dev/null | grep -qxF "$MNT/swap/swapfile"; then
    if swapon "$MNT/swap/swapfile" 2>/dev/null; then
      swapped=1
      info "Swapping into $MNT/swap/swapfile while the build runs."
    else
      warn "could not enable $MNT/swap/swapfile as swap; continuing without it."
    fi
  fi

  section "Installing (this fetches the flake inputs and builds the system)"
  echo "This is the long step: it needs network access, and a first Ryoku build"
  echo "can take hours on a laptop. Progress is printed as it goes."
  if ! nixos-install --root "$MNT" --flake "$WORK#$HOST" --no-root-passwd --no-channel-copy \
      --option max-jobs "$JOBS" --option cores "$CORES"; then
    if [ -f "$MNT/nix/var/nix/profiles/system/boot.json" ]; then
      warn "nixos-install failed after the system was built (see the output above)."
      warn "The system is installed; making the disk bootable before carrying on."
    else
      warn "nixos-install failed before a system was installed (see the error above)."
      df -h "$MNT" 2>/dev/null | sed 's/^/  /' >&2 || true
      die "nothing is bootable yet. The disk is formatted and mounted at $MNT, so once the cause above is fixed you can retry the build without repartitioning:
   nixos-install --root $MNT --flake $WORK#$HOST --no-root-passwd --no-channel-copy \\
     --option max-jobs $JOBS --option cores $CORES"
    fi
  fi

  if [ "$swapped" -eq 1 ]; then
    swapoff "$MNT/swap/swapfile" 2>/dev/null \
      || warn "could not disable the install-time swap; it is gone at reboot."
  fi

  # Even a successful nixos-install can end with limine installed but no
  # firmware entry; make sure there is a boot path either way.
  ensure_boot_entry || true

  section "Account"
  if [ -n "$PASSWORD" ]; then
    info "$USER_NAME was created with the password you chose (root is locked; use sudo)."
  else
    warn "No password given; set one after first boot with: sudo passwd $USER_NAME"
  fi

  section "Checkout for nixified"
  mkdir -p "$MNT/home/$USER_NAME"
  rm -rf "$MNT/home/$USER_NAME/nixos"
  cp -a "$WORK" "$MNT/home/$USER_NAME/nixos"
  nixos-enter --root "$MNT" -c "chown -R $USER_NAME:users /home/$USER_NAME/nixos && chmod u+rwX -R /home/$USER_NAME/nixos" \
    || warn "could not chown the checkout; fix ownership after first boot."
  info "Installed checkout at /home/$USER_NAME/nixos (what nixified expects)."

  sync
}

summary() {
  section "Done"
  cat <<EOF
  Disk        : $DEVICE
  Host attr   : $HOST
  Hostname    : $MACHINE_HOSTNAME
  User        : $USER_NAME
  Profile     : minimal (Ryoku desktop + nixified only)
  Checkout    : /home/$USER_NAME/nixos
  Swap        : zram + $SWAP_SIZE /swap/swapfile

Remove the USB stick and reboot. First boot starts Hyprland; log in as
$USER_NAME (the greeter can also start niri or mango). The install is
deliberately minimal — fewer packages to fetch and build, and nothing running
that you did not ask for. Everything else is added to the same host file, no
reinstall:
  sudo ./scripts/setup.sh $HOST --preset desktop   # flatpak, AppImages, AI gateways
  sudo ./scripts/setup.sh $HOST --preset gaming    # Steam, OBS, Sunshine, Epic, Android VMs
  sudo ./scripts/setup.sh $HOST --preset full      # every public stack
  sudo ./scripts/setup.sh $HOST --customize        # decide toggle by toggle
  sudo ./scripts/provision-secrets.sh              # per-machine secrets (optional stacks)
EOF
}

main() {
  parse_args "$@"
  require_root

  # Same USB, second job: fix the boot loader of a system that is already on a
  # disk, without reinstalling or rebuilding it (scripts/repair-boot.sh).
  if [ "$REPAIR" -eq 1 ]; then
    exec /etc/ryoku-installer/repair-boot.sh
  fi

  if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ] && [ -z "$DEVICE" ]; then
    section "What do you want to do?"
    printf '  1) Install this flake on a disk  %s(erases that disk)%s\n' "$C_DIM" "$C_RESET"
    printf '  2) Repair the boot of an existing install  %s(keeps everything)%s\n' "$C_DIM" "$C_RESET"
    ask "Choice" 1
    if [ "$REPLY" = 2 ]; then
      exec /etc/ryoku-installer/repair-boot.sh
    fi
  fi

  section_banner

  if [ ! -d /sys/firmware/efi ]; then
    if [ "$FORCE" -eq 1 ]; then
      warn "not booted in UEFI mode (--force): limine is EFI-only, so the disk may not boot."
    else
      die "this USB booted in legacy BIOS mode, but this flake's bootloader (limine) is UEFI-only, so the installed disk would not boot. Reboot the stick and choose its UEFI entry (often 'UEFI: <stick>' in the boot menu), then run this again. Pass --force to install anyway."
    fi
  fi
  [ "$(stat -f -c %T /)" = "tmpfs" ] || warn "this does not look like the live USB image; installing from a running system is not supported."

  asked_identity
  prepare_flake
  ensure_network
  if [ -z "$DEVICE" ]; then choose_disk; fi
  [ -b "$DEVICE" ] || die "$DEVICE is not a block device."
  show_target "$DEVICE"
  confirm_target "$DEVICE"

  partition_and_mount "$DEVICE"
  write_profiles "$DEVICE"
  if [ "$SKIP_INSTALL" -eq 1 ]; then
    section "Stopped before nixos-install (--skip-install)"
    echo "Target is mounted at $MNT with hosts/$HOST.nix written in $WORK."
    return 0
  fi
  install_system
  summary
  if ask_yn "Reboot now?" y; then reboot; fi
}

main "$@"
