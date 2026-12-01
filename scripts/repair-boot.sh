#!/usr/bin/env bash
# scripts/repair-boot.sh — make an already-installed NixOS bootable, from the
# USB image, without reinstalling or rebuilding anything.
#
# The installer's last step is `switch-to-configuration boot`, which for this
# flake means limine: EFI only (configuration.nix sets biosSupport = false) and,
# with boot.loader.efi.canTouchEfiVariables = true, it adds a firmware NVRAM
# entry via efibootmgr. If that step fails — the stick was booted in legacy
# BIOS mode, the NVRAM is full, the firmware refuses the entry — the build is
# complete but the machine has nothing to boot: the ESP holds
# `limine/BOOTX64.EFI` and no firmware entry, and `EFI/BOOT/BOOTX64.EFI` (the
# path every UEFI firmware falls back to) is empty.
#
# This script fixes exactly that. It finds the installed root, mounts its ESP,
# copies limine to `EFI/BOOT/BOOTX64.EFI` with its config beside it (so the
# firmware boots it with no NVRAM entry at all), and adds the entry when the
# firmware variables are writable. When the ESP has no limine at all it writes
# a self-contained rescue entry instead: kernel and initrd copied onto the ESP,
# a generated limine.conf, and limine from the live image. Nothing on the
# installed root is modified.
#
# Usage, on the USB image as root:
#   repair-boot.sh
#
# Flags:
#   --root DEV        installed root partition (skips the disk scan)
#   --boot DEV        EFI system partition (default: /boot in the target fstab)
#   --device DISK     disk the firmware entry points at (default: the ESP's disk)
#   --root-mount DIR  target root is already mounted here (used by the installer)
#   --boot-mount DIR  ESP is already mounted here (used by the installer)
#   --no-efi-entry    write the files only; do not touch firmware variables
#   --yes             no prompts
#   --list            list candidate installs and exit
#   --help, -h        this text
set -euo pipefail

MNT=/mnt/ryoku-repair
BOOTMNT=/mnt/ryoku-repair-boot

ROOT_DEV=""
ROOT_SUBVOL=""
BOOT_DEV=""
DISK_DEV=""
ROOT_MOUNT=""
BOOT_MOUNT=""
ASSUME_YES=0
NO_EFI_ENTRY=0
LIST_ONLY=0

C_RESET=''; C_BOLD=''; C_CYAN=''; C_GREEN=''; C_YELLOW=''; C_RED=''
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  C_RESET=$'\033[0m'; C_BOLD=$'\033[1m'; C_CYAN=$'\033[36m'
  C_GREEN=$'\033[32m'; C_YELLOW=$'\033[33m'; C_RED=$'\033[31m'
fi

# Progress goes to stderr: probe_root/describe_root return their answer on
# stdout and are read with $( ), so anything informational written there ends up
# spliced into the caller's value.
info() { printf '%s==>%s %s\n' "$C_GREEN" "$C_RESET" "$*" >&2; }
warn() { printf '%swarning:%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2; }
die() { printf '%serror:%s %s\n' "$C_RED" "$C_RESET" "$*" >&2; exit 1; }
section() { printf '\n%s%s==> %s%s\n' "$C_CYAN" "$C_BOLD" "$*" "$C_RESET"; }

usage() { sed -n '2,/^set -euo/{/^set -euo/d;p}' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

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

parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --root) ROOT_DEV="${2:?--root needs a value}"; shift 2 ;;
      --root=*) ROOT_DEV="${1#*=}"; shift ;;
      --boot) BOOT_DEV="${2:?--boot needs a value}"; shift 2 ;;
      --boot=*) BOOT_DEV="${1#*=}"; shift ;;
      --device) DISK_DEV="${2:?--device needs a value}"; shift 2 ;;
      --device=*) DISK_DEV="${1#*=}"; shift ;;
      --root-mount) ROOT_MOUNT="${2:?--root-mount needs a value}"; shift 2 ;;
      --root-mount=*) ROOT_MOUNT="${1#*=}"; shift ;;
      --boot-mount) BOOT_MOUNT="${2:?--boot-mount needs a value}"; shift 2 ;;
      --boot-mount=*) BOOT_MOUNT="${1#*=}"; shift ;;
      --no-efi-entry) NO_EFI_ENTRY=1; shift ;;
      --yes|-y) ASSUME_YES=1; shift ;;
      --list) LIST_ONLY=1; shift ;;
      --help|-h) usage; exit 0 ;;
      *) die "unknown argument: $1 (try --help)" ;;
    esac
  done
}

require_root() {
  [ "$(id -u)" -eq 0 ] || die "run this as root (on the USB image you already are)."
  for c in mount umount findmnt lsblk blkid jq; do
    command -v "$c" >/dev/null 2>&1 || die "missing required command: $c"
  done
}

# --- discovery --------------------------------------------------------------

disk_of() { lsblk -nro PKNAME "$1" 2>/dev/null | head -1; }
partnum_of() { lsblk -nro PARTN "$1" 2>/dev/null | head -1; }

# Resolve a path inside the mounted target the way the *target* would, not the
# way this machine would. NixOS profiles are absolute links
# (/nix/var/nix/profiles/system-1-link -> /nix/store/...-nixos-system-...), so
# asking the live system about them answers for the live store: on a real
# install the target's store paths exist only on the target, and every check
# here used to fail with "no installed NixOS found". Prints a path relative to
# the mount, or fails when the link chain is broken.
target_realpath() {
  local mnt="$1" p="$2" link hops=0
  p="${p#"$mnt"}"
  while [ "$hops" -lt 8 ]; do
    if [ ! -L "$mnt$p" ]; then
      printf '%s\n' "$p"
      return 0
    fi
    link=$(readlink "$mnt$p") || return 1
    case "$link" in
      /*) p="$link" ;;
      *) p="$(dirname "$p")/$link" ;;
    esac
    hops=$((hops + 1))
  done
  return 1
}

# boot.json of the target's current generation, as a path usable on this
# machine ($MNT + the resolved relative path).
target_boot_json() {
  local mnt="$1" sys
  sys=$(target_realpath "$mnt" /nix/var/nix/profiles/system) || return 1
  printf '%s%s/boot.json\n' "$mnt" "$sys"
}

# The block device behind an existing mount point. btrfs reports the source as
# "/dev/sda2[/@]", so drop the subvolume suffix; the caller resolves symlinks.
mount_source() {
  local src
  src=$(findmnt -no SOURCE --target "$1" 2>/dev/null | head -n1) || return 1
  [ -n "$src" ] || return 1
  printf '%s\n' "${src%%\[*}"
}

# Disks that host something currently mounted: the live medium itself and
# anything the user has open. Installing/repairing them is never intended.
live_disks() {
  local src
  while read -r src; do
    [ -n "$src" ] || continue
    if [ -b "$src" ]; then disk_of "$src"; fi
  done < <(findmnt -rno SOURCE | sort -u)
}

# Does this partition hold an installed NixOS? Prints the subvolume to mount
# ("@" for the installer's layout, "" for the fs default) and returns 0.
probe_root() {
  local dev="$1" sub tried
  for sub in "@" ""; do
    tried="${dev}"
    [ -n "$sub" ] && tried="${dev} (subvol=$sub)"
    mkdir -p "$MNT"
    if mount -o ro${sub:+,subvol=$sub} "$dev" "$MNT" 2>/dev/null; then
      mount_target_nix
      if [ -f "$(target_boot_json "$MNT" 2>/dev/null)" ]; then
        echo "$sub"
        unmount_target_nix
        umount "$MNT"
        return 0
      fi
      unmount_target_nix
      umount "$MNT"
    fi
  done
  return 1
}

# Candidate root partitions: real block partitions, not on a mounted disk,
# with a filesystem NixOS can live on.
candidates() {
  local skip line path fs type mp disk
  skip=$(live_disks | sort -u)
  while IFS= read -r line; do
    path=$(awk '{print $1}' <<<"$line")
    fs=$(awk '{print $2}' <<<"$line")
    type=$(awk '{print $3}' <<<"$line")
    mp=$(awk '{print $4}' <<<"$line")
    [ "$type" = "part" ] || continue
    [ -z "$mp" ] || continue
    case "$fs" in btrfs|ext4|xfs) ;; *) continue ;; esac
    disk=$(disk_of "$path")
    [ -n "$disk" ] || continue
    if [ -n "$skip" ] && grep -qx "$disk" <<<"$skip"; then continue; fi
    echo "$path"
  done < <(lsblk -rno PATH,FSTYPE,TYPE,MOUNTPOINT)
}

describe_root() {
  local dev="$1" sub="$2" label gen size
  label=$(blkid -s LABEL -o value "$dev" 2>/dev/null || true)
  gen=unknown
  if mount -o ro${sub:+,subvol=$sub} "$dev" "$MNT" 2>/dev/null; then
    gen=$(basename "$(readlink "$MNT/nix/var/nix/profiles/system" 2>/dev/null)" 2>/dev/null \
      | sed -e 's/^system-//' -e 's/-link$//')
    [ -n "${gen:-}" ] || gen=unknown
    umount "$MNT"
  fi
  size=$(blockdev --getsize64 "$dev")
  printf '%s (%s, %s GiB, generation %s)\n' "$dev" "${label:-no label}" "$((size / 1073741824))" "$gen"
}

choose_root() {
  local -a found=() subs=()
  local dev sub i choice

  if [ -n "$ROOT_DEV" ]; then
    [ -b "$ROOT_DEV" ] || die "$ROOT_DEV is not a block device."
    sub=$(probe_root "$ROOT_DEV") || die "$ROOT_DEV does not contain a NixOS install (no /nix/var/nix/profiles/system/boot.json)."
    ROOT_SUBVOL="$sub"
    return 0
  fi

  section "Looking for installed systems"
  while read -r dev; do
    if sub=$(probe_root "$dev"); then
      found+=("$dev"); subs+=("$sub")
    fi
  done < <(candidates)

  [ "${#found[@]}" -gt 0 ] || die "no installed NixOS found on this machine's internal disks.
   If it is encrypted, this rescue cannot open it; boot the installed system's
   own rescue entry instead."

  for i in "${!found[@]}"; do
    printf '  %d) %s\n' "$((i + 1))" "$(describe_root "${found[$i]}" "${subs[$i]}")"
  done

  if [ "$LIST_ONLY" -eq 1 ]; then return 0; fi

  if [ "${#found[@]}" -eq 1 ] || [ "$ASSUME_YES" -eq 1 ] || [ ! -t 0 ]; then
    choice=1
  else
    read -r -p "System to repair [1]: " choice || choice=1
    choice=${choice:-1}
  fi
  case "$choice" in
    *[!0-9]*|'') die "not a number: $choice" ;;
  esac
  [ "$choice" -ge 1 ] && [ "$choice" -le "${#found[@]}" ] || die "out of range: $choice"

  ROOT_DEV="${found[$((choice - 1))]}"
  ROOT_SUBVOL="${subs[$((choice - 1))]}"
}

# /boot from the target's own fstab, so the ESP repaired is the one it boots.
#
# NixOS writes /etc/fstab as an absolute symlink (/etc/static/fstab), and
# /etc/static points into the store. Read from the *mounted* target, never
# follow one of those links out of it: an unresolvable /etc/fstab would answer
# with the live system's fstab and point this at the wrong disk's ESP.
fstab_file() {
  local mnt="$1" t u
  t=$(readlink "$mnt/etc/fstab" 2>/dev/null || true)
  if [ "$t" = "/etc/static/fstab" ]; then
    # /etc/static is itself a link into the store; map it back into the mount
    # rather than letting the live system's store answer.
    u=$(readlink "$mnt/etc/static" 2>/dev/null || true)
    case "$u" in
      /*) [ -f "$mnt$u/fstab" ] && { echo "$mnt$u/fstab"; return 0; } ;;
    esac
  fi
  case "$t" in
    /*) [ -f "$mnt$t" ] && { echo "$mnt$t"; return 0; } ;;
  esac
  # A plain file (what nixos-install leaves before the first activation).
  [ ! -L "$mnt/etc/fstab" ] && [ -f "$mnt/etc/fstab" ] && { echo "$mnt/etc/fstab"; return 0; }
  return 1
}

# Device (and options) for a mount point in the target's own fstab. The same
# fstab that names the ESP names /nix, which is a separate btrfs subvolume in
# the installer's layout: without it the store, the profile and the kernel are
# not visible at all.
fstab_device() {
  local mnt="$1" mp="$2" spec fstab
  fstab=$(fstab_file "$mnt") || return 1
  spec=$(awk -v mp="$mp" '$2 == mp { print $1; exit }' "$fstab")
  [ -n "$spec" ] || return 1
  case "$spec" in
    UUID=*) spec=$(blkid -U "${spec#UUID=}") || return 1 ;;
    LABEL=*) spec=$(blkid -L "${spec#LABEL=}") || return 1 ;;
    /dev/*) ;;
    *) return 1 ;;
  esac
  # blkid can answer with a /dev/disk/by-uuid/… link; the disk derivation
  # below needs the real partition node.
  readlink -f "$spec"
}

fstab_options() {
  local fstab
  fstab=$(fstab_file "$1") || return 1
  awk -v mp="$2" '$2 == mp { print $4; exit }' "$fstab"
}

esp_from_fstab() { fstab_device "$1" /boot; }

NIX_MOUNTED=0

# Mount the target's /nix when it lives on its own subvolume. Nothing in an
# installed system can be read without it, and a plain `mount subvol=@` does
# not include it.
mount_target_nix() {
  local dev opts
  mountpoint -q "$MNT/nix" 2>/dev/null && return 0
  [ -d "$MNT/nix" ] || return 0
  dev=$(fstab_device "$MNT" /nix 2>/dev/null || true)
  opts=$(fstab_options "$MNT" /nix 2>/dev/null || true)
  [ -n "$dev" ] && [ -b "$dev" ] || return 0
  mount -o "ro${opts:+,$opts}" "$dev" "$MNT/nix" 2>/dev/null \
    || mount -o "${opts:-defaults}" "$dev" "$MNT/nix" 2>/dev/null \
    || return 0
  NIX_MOUNTED=1
  info "mounted the target's /nix: $dev"
}

unmount_target_nix() {
  [ "$NIX_MOUNTED" = 1 ] || return 0
  umount "$MNT/nix" 2>/dev/null || true
  NIX_MOUNTED=0
}

choose_boot() {
  local esp disk vfats
  if [ -n "$BOOT_DEV" ]; then
    [ -b "$BOOT_DEV" ] || die "$BOOT_DEV is not a block device."
    return 0
  fi

  # The installer calls this with the ESP already mounted (--boot-mount), so ask
  # the kernel which device backs that mount instead of reading the target's
  # fstab: a freshly installed system has no /etc/fstab at all, because NixOS
  # writes it during activation at first boot, not during nixos-install.
  if [ -n "$BOOT_MOUNT" ] && mountpoint -q "$BOOT_MOUNT" 2>/dev/null; then
    esp=$(mount_source "$BOOT_MOUNT" || true)
    [ -n "$esp" ] && esp=$(readlink -f "$esp")
    if [ -n "$esp" ] && [ -b "$esp" ]; then
      BOOT_DEV="$esp"
      info "EFI system partition from the mounted $BOOT_MOUNT: $BOOT_DEV"
      return 0
    fi
  fi

  esp=$(esp_from_fstab "$MNT" || true)
  if [ -n "$esp" ] && [ -b "$esp" ]; then
    BOOT_DEV="$esp"
    info "EFI system partition from the target's fstab: $BOOT_DEV"
    if [ "$(disk_of "$BOOT_DEV")" != "$(disk_of "$ROOT_DEV")" ]; then
      warn "that ESP is not on the same disk as the installed root; pass --boot if it is wrong."
    fi
    return 0
  fi

  # No usable fstab entry: the ESP on the same disk as the root, if there is
  # exactly one vfat partition.
  disk=$(disk_of "$ROOT_DEV")
  if [ -z "$disk" ] || [ ! -b "/dev/$disk" ]; then
    disk=$(dirname "$ROOT_DEV")
  fi
  vfats=$(lsblk -rno PATH,FSTYPE "/dev/$disk" 2>/dev/null | grep ' vfat$' | cut -d' ' -f1)
  if [ -n "$vfats" ] && [ "$(printf '%s\n' "$vfats" | wc -l)" -eq 1 ]; then
    BOOT_DEV="$vfats"
    warn "no /boot in the target fstab; using the only vfat partition on $disk: $BOOT_DEV"
    return 0
  fi
  die "could not identify the EFI system partition. Pass --boot /dev/… (a vfat partition)."
}

# --- repair -----------------------------------------------------------------

cleanup() {
  local status=$?
  if [ -z "$BOOT_MOUNT" ] && mountpoint -q "$BOOTMNT" 2>/dev/null; then umount "$BOOTMNT" || true; fi
  unmount_target_nix
  if [ -z "$ROOT_MOUNT" ] && mountpoint -q "$MNT" 2>/dev/null; then umount "$MNT" || true; fi
  return $status
}

secure_boot_on() {
  local f
  f=$(ls /sys/firmware/efi/efivars/SecureBoot-* 2>/dev/null | head -1) || return 1
  [ -n "$f" ] || return 1
  # 4-byte attributes, then the EFI variable value; byte 0 is 1 when enabled.
  [ "$(od -An -t u1 -j 4 -N 1 "$f" 2>/dev/null | tr -d ' ')" = "1" ]
}

write_limine() {
  # Prefer the limine the installed system already wrote: its config lists
  # every generation and carries the Ryoku branding. Everything it references
  # is `boot():/…` on this same ESP, so moving the binary and its config to
  # EFI/BOOT changes nothing else.
  local src_bin="" src_conf=""
  for d in limine EFI/limine; do
    if [ -f "$BOOTMNT/$d/BOOTX64.EFI" ]; then src_bin="$BOOTMNT/$d/BOOTX64.EFI"; break; fi
  done
  for c in limine/limine.conf limine.conf EFI/limine/limine.conf; do
    if [ -f "$BOOTMNT/$c" ]; then src_conf="$BOOTMNT/$c"; break; fi
  done

  mkdir -p "$BOOTMNT/EFI/BOOT"
  if [ -n "$src_bin" ]; then
    cp -f "$src_bin" "$BOOTMNT/EFI/BOOT/BOOTX64.EFI"
    info "EFI/BOOT/BOOTX64.EFI <- ${src_bin#"$BOOTMNT"/}"
    if [ -n "$src_conf" ]; then
      cp -f "$src_conf" "$BOOTMNT/EFI/BOOT/limine.conf"
      info "EFI/BOOT/limine.conf <- ${src_conf#"$BOOTMNT"/} (the installed boot menu)"
      return 0
    fi
    warn "the installed limine has no config on the ESP; writing a rescue entry."
  fi

  # Nothing usable on the ESP: build a self-contained entry. Kernel and initrd
  # are copied next to the loader, so this needs no filesystem driver and no
  # Nix store on the root.
  local system spec kernel initrd init label cmdline
  local -a params=()
  # Relative to the mount: the profile is an absolute /nix/store/... link that
  # only means something inside the installed system.
  system=$(target_realpath "$MNT" /nix/var/nix/profiles/system) \
    || die "could not resolve the installed system profile."
  [ -f "$MNT$system/boot.json" ] || die "installed system has no boot.json; cannot build a rescue entry."
  spec="$MNT$system/boot.json"
  kernel=$(jq -r '."org.nixos.bootspec.v1".kernel' "$spec")
  initrd=$(jq -r '."org.nixos.bootspec.v1".initrd // empty' "$spec")
  init=$(jq -r '."org.nixos.bootspec.v1".init' "$spec")
  label=$(jq -r '."org.nixos.bootspec.v1".label // "NixOS"' "$spec")
  mapfile -t params < <(jq -r '."org.nixos.bootspec.v1".kernelParams[]?' "$spec")

  # kernelParams deliberately exclude `init=`: the NixOS boot loader adds it,
  # because that is how stage 1 finds the closure to switch to. Without it the
  # boot reaches stage 1 and dies with "Failed to start Find NixOS closure".
  cmdline="${params[*]}"
  case " $cmdline " in
    *" init="*) ;;
    *) cmdline="init=$init $cmdline" ;;
  esac

  [ -f "$MNT$kernel" ] || die "kernel $kernel is not on the installed root."
  mkdir -p "$BOOTMNT/ryoku-rescue"
  cp -f "$MNT$kernel" "$BOOTMNT/ryoku-rescue/bzImage"
  info "kernel copied to ESP: ryoku-rescue/bzImage"
  if [ -n "$initrd" ] && [ -f "$MNT$initrd" ]; then
    cp -f "$MNT$initrd" "$BOOTMNT/ryoku-rescue/initrd"
    info "initrd copied to ESP: ryoku-rescue/initrd"
  fi

  cp -f "$(limine_binary)" "$BOOTMNT/EFI/BOOT/BOOTX64.EFI"
  info "EFI/BOOT/BOOTX64.EFI <- limine from the live image"

  {
    echo "timeout: 5"
    echo "default_entry: 1"
    echo
    echo "/Ryoku rescue (installed system)"
    echo "    protocol: linux"
    echo "    path: boot():/ryoku-rescue/bzImage"
    [ -n "$initrd" ] && echo "    module_path: boot():/ryoku-rescue/initrd"
    echo "    cmdline: $cmdline"
    echo "    comment: $label"
  } > "$BOOTMNT/EFI/BOOT/limine.conf"
  info "wrote EFI/BOOT/limine.conf (rescue entry)"
}

limine_binary() {
  local p
  for p in /run/current-system/sw/share/limine/BOOTX64.EFI \
           /etc/ryoku-limine/BOOTX64.EFI; do
    [ -f "$p" ] && { echo "$p"; return 0; }
  done
  p=$(ls -d /nix/store/*-limine-*/share/limine/BOOTX64.EFI 2>/dev/null | sort -V | tail -1)
  [ -n "$p" ] || die "no limine EFI binary on this image."
  echo "$p"
}

add_efi_entry() {
  local partnum disk existing
  disk=$(disk_of "$BOOT_DEV")
  partnum=$(partnum_of "$BOOT_DEV")
  [ -n "$disk" ] && [ -n "$partnum" ] || { warn "cannot derive disk/partition for $BOOT_DEV; skipping the firmware entry."; return 0; }
  [ -n "$DISK_DEV" ] && disk="$DISK_DEV"
  command -v efibootmgr >/dev/null 2>&1 || { warn "efibootmgr not available; the fallback loader still boots without an entry."; return 0; }

  # limine's own installer adds a "Limine" entry when
  # boot.loader.efi.canTouchEfiVariables is on, and that entry follows rebuilds.
  # This script's entry points at the copy of the menu written below, which does
  # not, so never put a second entry in front of it.
  if efibootmgr -v 2>/dev/null | grep -qi 'efi\\limine\\BOOTX64.EFI'; then
    info "the firmware already has limine's entry; leaving the boot order alone"
    return 0
  fi

  # Replace an entry this script created earlier instead of piling up.
  for existing in $(efibootmgr 2>/dev/null | awk '/^Boot[0-9A-Fa-f]{4}\*? /{print $1}' | sed 's/^Boot//'); do
    if efibootmgr -v -b "$existing" 2>/dev/null | grep -qi 'Ryoku rescue'; then
      efibootmgr -b "$existing" -B >/dev/null 2>&1 || true
    fi
  done

  if efibootmgr -c -d "$disk" -p "$partnum" -L "Ryoku rescue" -l '\EFI\BOOT\BOOTX64.EFI' >/dev/null 2>&1; then
    info "firmware boot entry added: $disk partition $partnum -> \\EFI\\BOOT\\BOOTX64.EFI"
  else
    warn "could not add a firmware boot entry (NVRAM full or read-only)."
    warn "That is not fatal: EFI/BOOT/BOOTX64.EFI is the path firmware falls back to."
  fi
}

main() {
  parse_args "$@"
  require_root
  trap cleanup EXIT

  section "Ryoku boot repair"
  echo "Finds an installed system and gives it a working EFI boot path."
  echo "Nothing on the installed root is changed and nothing is rebuilt."

  if [ -n "$ROOT_MOUNT" ]; then
    [ -f "$(target_boot_json "$ROOT_MOUNT" 2>/dev/null)" ] \
      || die "$ROOT_MOUNT is not an installed root (no boot.json in its current generation)."
    MNT="$ROOT_MOUNT"
    # Reported in the summary and used to check the ESP is on the same disk.
    if [ -z "$ROOT_DEV" ]; then
      ROOT_DEV=$(mount_source "$MNT" || true)
      [ -n "$ROOT_DEV" ] && ROOT_DEV=$(readlink -f "$ROOT_DEV")
    fi
  else
    choose_root
    [ "$LIST_ONLY" -eq 1 ] && exit 0
    section "Mounting $ROOT_DEV"
    mount -o ro${ROOT_SUBVOL:+,subvol=$ROOT_SUBVOL} "$ROOT_DEV" "$MNT" 2>/dev/null \
      || mount -o rw${ROOT_SUBVOL:+,subvol=$ROOT_SUBVOL} "$ROOT_DEV" "$MNT"
  fi

  # /nix on its own subvolume; the installer's layout always does this.
  mount_target_nix

  choose_boot
  if [ -n "$BOOT_MOUNT" ]; then
    BOOTMNT="$BOOT_MOUNT"
  else
    mkdir -p "$BOOTMNT"
    mount "$BOOT_DEV" "$BOOTMNT" || die "could not mount the EFI system partition $BOOT_DEV."
  fi

  if mountpoint -q "$BOOTMNT" && [ "$(stat -f -c %T "$BOOTMNT")" != "msdos" ] && [ "$(stat -f -c %T "$BOOTMNT")" != "vfat" ]; then
    warn "$BOOT_DEV is not FAT; UEFI firmware cannot read it. This is not an EFI system partition."
  fi

  section "Installing the fallback loader"
  write_limine

  if [ -d /sys/firmware/efi ]; then
    if secure_boot_on; then
      warn "Secure Boot is enabled; limine is not signed by a key your firmware trusts."
      warn "Disable Secure Boot in firmware setup, or this entry will be refused."
    fi
    if [ "$NO_EFI_ENTRY" -eq 1 ]; then
      info "skipping the firmware entry (--no-efi-entry)"
    else
      add_efi_entry
    fi
  else
    warn "this machine booted in legacy BIOS mode."
    warn "The files are on the ESP, but this flake's limine is EFI-only, so the BIOS"
    warn "still has nothing to boot. Reboot the USB and pick its UEFI entry, then run"
    warn "this again (or run it from a shell on the installed system)."
  fi

  section "Done"
  cat <<EOF
  Root        : ${ROOT_DEV:-$MNT}
  ESP         : ${BOOT_DEV:-$BOOTMNT}
  Loader      : $( [ -f "$BOOTMNT/EFI/BOOT/BOOTX64.EFI" ] && echo "$BOOTMNT/EFI/BOOT/BOOTX64.EFI" || echo MISSING )

Remove the USB stick and reboot. The firmware now has a loader on the ESP even
with no NVRAM entry. Once you are in the installed system, reinstall the real
boot menu from its checkout (usually ~/nixos) with:

  sudo nixos-rebuild boot --flake ~/nixos
EOF

  if [ -z "$BOOT_MOUNT" ]; then
    if ask_yn "Unmount and reboot now?" n; then
      cleanup
      trap - EXIT
      reboot
    fi
  fi
}

main "$@"
