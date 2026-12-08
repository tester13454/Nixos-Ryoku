#!/usr/bin/env bash
#
# Sign this machine's own boot chain with the sbctl Secure Boot key.
#
# Secure Boot has to be enabled for EAC Linux v2, and that means the firmware
# must accept the boot manager this machine normally starts (Limine here).
# That is this machine's own key — Epic scopes the "well-known key" rule to the
# boot session where the protected game runs, so the everyday boot chain may be
# signed by a key of our own, enrolled in db (NOT as a MOK: every enrolled MOK
# must be well-known).
#
# Never pass the CachyOS-signed files to sbctl: a second signature makes
# eac-status (and EAC) treat the EAC kernel as tampered with. They are excluded
# by path below.
#
# Run after `nixos-rebuild switch` and before rebooting: the switch rewrites
# the boot manager and kernel copies, dropping their signatures.

set -uo pipefail

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}
note() { printf 'note: %s\n' "$*" >&2; }

[ "$(id -u)" -eq 0 ] || die "must be run as root"

if ! sbctl status >/dev/null 2>&1; then
  die "sbctl has no usable keys; run cachyos-eac-enroll-db first"
fi

esp=$(bootctl --print-esp-path 2>/dev/null) || die "cannot determine the ESP"
esp=${esp%/}
[ -d "$esp" ] || die "ESP not found: $esp"

signed=0
skipped=0
failed=0

sign_file() {
  local f=$1
  case "$f" in
    "$esp"/EFI/cachyos-eac/*)
      note "skipping CachyOS-signed file: $f"
      return
      ;;
  esac
  # sbctl only signs PE images; filenames ending in .efi are not enough (an old
  # systemd-boot layout leaves cpio initramfs files named *.efi here). Test the
  # DOS magic that every PE file starts with: `file` reports a PE-wrapped
  # bzImage as "Linux kernel x86 boot executable", so matching its text would
  # skip every kernel and leave it unsigned — exactly the unbootable case.
  if [ "$(head -c2 "$f")" != "MZ" ]; then
    note "not a signable PE image, skipping: $f"
    skipped=$((skipped + 1))
    return
  fi
  if sbctl sign -s "$f" >/dev/null 2>&1; then
    signed=$((signed + 1))
  else
    printf 'failed to sign: %s\n' "$f" >&2
    failed=$((failed + 1))
  fi
}

# The boot manager this machine actually starts (Limine), the fallback loader,
# any systemd-boot copies, and the kernel/UKI images on the ESP.
for f in \
  "$esp"/EFI/BOOT/BOOTX64.EFI \
  "$esp"/EFI/limine/*.efi \
  "$esp"/EFI/limine/*.EFI \
  "$esp"/EFI/systemd/systemd-bootx64.efi \
  "$esp"/EFI/nixos/*.efi \
  "$esp"/EFI/Linux/*.efi; do
  [ -e "$f" ] || continue
  sign_file "$f"
done

# Limine reads kernels from the ESP too; sign them when present so the
# boot manager can vouch for them under Secure Boot.
for f in "$esp"/limine/* "$esp"/limine/kernels/*; do
  [ -f "$f" ] || continue
  case "$f" in
    # Limine's copy of the EAC kernel is already CachyOS-signed. Adding a
    # second signature makes EAC treat it as tampered with, so leave it alone.
    *cachyos-eac*)
      note "skipping CachyOS-signed kernel: $f"
      continue
      ;;
    *.efi | *-bzImage | *-vmlinuz) ;;
    *) continue ;;
  esac
  sign_file "$f"
done

printf '\nsigned %d file(s), skipped %d, failed %d\n' "$signed" "$skipped" "$failed"
sbctl verify || true

if [ "$failed" -gt 0 ]; then
  printf 'Some files could not be signed; Secure Boot may refuse to boot them.\n' >&2
  exit 1
fi
