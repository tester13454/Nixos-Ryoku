#!/usr/bin/env bash
#
# Install the CachyOS-signed EAC boot chain onto the EFI system partition.
#
# This copies files only. It does not touch Secure Boot keys, the boot order or
# your normal bootloader, and it never signs anything: the kernel and
# systemd-boot are already signed by the CachyOS EAC CA.
#
# Run once after `nixos-rebuild switch` with cachyos-eac.enable = true.

usage() {
  cat <<'EOF'
Usage: cachyos-eac-install [options]

  --specialisation PATH  NixOS specialisation to take the kernel/initrd from
                         (default: /run/current-system/specialisation/fortnite)
  --esp PATH             EFI system partition mount point
                         (default: output of `bootctl --print-esp-path`)
  --write-loader-conf    Also write <ESP>/loader/loader.conf, making the EAC
                         entry the default for EVERY systemd-boot on this ESP
                         (including your normal one). Only use this when no
                         other systemd-boot uses this partition, e.g. with
                         GRUB or Limine.
  --no-firmware-entry    Do not create the "CachyOS EAC" firmware boot entry.
  --dry-run              Print what would be done, change nothing.
  -h, --help             Show this help.

Files written:
  <ESP>/EFI/cachyos-eac/systemd-bootx64.efi   CachyOS-signed systemd-boot
  <ESP>/EFI/cachyos-eac/vmlinuz               CachyOS-signed EAC kernel
  <ESP>/EFI/cachyos-eac/initrd                NixOS-built initrd for that kernel
  <ESP>/loader/entries/cachyos-eac.conf       boot entry (shared loader dir)
  <ESP>/loader/loader.conf                    only with --write-loader-conf

The boot order is left alone; use `cachyos-eac-boot-once` to boot the entry
once, or pick "CachyOS EAC" in the firmware boot menu.
EOF
}

spec=/run/current-system/specialisation/fortnite
esp=""
dry_run=0
write_loader_conf=0
create_firmware_entry=1

die() { printf 'error: %s\n' "$*" >&2; exit 1; }
note() { printf 'note: %s\n' "$*" >&2; }

run() {
  if [ "$dry_run" -eq 1 ]; then
    printf '+ %s\n' "$*" >&2
  else
    "$@"
  fi
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --specialisation)
      [ "$#" -ge 2 ] || die "--specialisation needs a path"
      spec=$2
      shift 2
      ;;
    --esp)
      [ "$#" -ge 2 ] || die "--esp needs a path"
      esp=$2
      shift 2
      ;;
    --write-loader-conf)
      write_loader_conf=1
      shift
      ;;
    --no-firmware-entry)
      create_firmware_entry=0
      shift
      ;;
    --dry-run)
      dry_run=1
      shift
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      usage >&2
      die "unknown option: $1"
      ;;
  esac
done

[ "$(id -u)" -eq 0 ] || die "must be run as root"

if [ -z "$esp" ]; then
  esp=$(bootctl --print-esp-path) || die "cannot determine the ESP; pass --esp"
fi
esp=${esp%/}
[ -d "$esp" ] || die "ESP not found: $esp"

[ -d "$spec" ] || die "specialisation not found: $spec
Enable my.features.fortniteReady and run nixos-rebuild switch first."

# Pin the entry to this exact closure. `kernel-params` holds only the kernel
# parameters; the bootloader normally prepends `init=<toplevel>/init`. Without
# that the initrd falls back to the profile's system, i.e. the next EAC boot
# would come up as the normal, non-EAC generation.
spec=$(readlink -f "$spec")

for f in init kernel initrd kernel-params; do
  [ -e "$spec/$f" ] || die "$spec/$f is missing; is the specialisation enabled and built?"
done

# Never copy an unsigned or foreign kernel into the EAC entry.
printf 'verifying CachyOS signature on %s/kernel\n' "$spec" >&2
sbverify --cert "$CACHYOS_EAC_CA" "$spec/kernel" >/dev/null ||
  die "$spec/kernel is NOT signed by the CachyOS EAC CA; refusing to install"

opts="init=$spec/init $(cat "$spec/kernel-params")"
case "$opts" in
  *lockdown=integrity*) : ;;
  *) die "kernel cmdline is missing lockdown=integrity: $opts" ;;
esac
case "$opts" in
  *module.sig_enforce=1*) : ;;
  *) die "kernel cmdline is missing module.sig_enforce=1: $opts" ;;
esac

dst="$esp/EFI/cachyos-eac"
entry="$esp/loader/entries/cachyos-eac.conf"

run mkdir -p "$dst" "$esp/loader/entries"
run install -m644 "$CACHYOS_EAC_BOOT_EFI" "$dst/systemd-bootx64.efi"
run install -m644 "$spec/kernel" "$dst/vmlinuz"
run install -m644 "$spec/initrd" "$dst/initrd"

if [ "$dry_run" -eq 0 ]; then
  sbverify --cert "$CACHYOS_EAC_CA" "$dst/vmlinuz" >/dev/null ||
    die "$dst/vmlinuz lost its signature; aborting"
  sbverify --cert "$CACHYOS_EAC_CA" "$dst/systemd-bootx64.efi" >/dev/null ||
    die "$dst/systemd-bootx64.efi lost its signature; aborting"
fi

tmp_entry=$(mktemp)
trap 'rm -f "$tmp_entry"' EXIT
printf 'title   CachyOS (EAC)\nlinux   /EFI/cachyos-eac/vmlinuz\ninitrd  /EFI/cachyos-eac/initrd\noptions %s\n' \
  "$opts" >"$tmp_entry"
run install -m644 "$tmp_entry" "$entry"

loader_conf="$esp/loader/loader.conf"
if [ -e "$loader_conf" ] && [ "$write_loader_conf" -eq 0 ]; then
  note "$loader_conf already exists and was left untouched"
  note "  current default: $(grep -E '^[[:space:]]*default' "$loader_conf" 2>/dev/null || echo '(unset)')"
  note "  the CachyOS EAC screen will follow that default; select \"CachyOS (EAC)\""
  note "  in the menu, or re-run with --write-loader-conf if nothing else uses"
  note "  this ESP's loader.conf."
elif [ "$write_loader_conf" -eq 1 ] || [ ! -e "$loader_conf" ]; then
  tmp_loader=$(mktemp)
  printf 'default cachyos-eac.conf\ntimeout 0\n' >"$tmp_loader"
  run install -m644 "$tmp_loader" "$loader_conf"
  rm -f "$tmp_loader"
fi

if [ "$create_firmware_entry" -eq 1 ]; then
  if efibootmgr | grep -qF 'CachyOS EAC'; then
    note 'firmware boot entry "CachyOS EAC" already exists; leaving it alone'
  else
    esp_dev=$(findmnt -no SOURCE "$esp") || die "cannot find the device for $esp"
    esp_disk="/dev/$(lsblk -no PKNAME "$esp_dev")"
    esp_part=$(cat "/sys/class/block/$(basename "$esp_dev")/partition")
    run efibootmgr --create-only \
      --disk "$esp_disk" --part "$esp_part" \
      --label 'CachyOS EAC' \
      --loader '\EFI\cachyos-eac\systemd-bootx64.efi'
  fi
fi

cat <<EOF

Done. Files installed under $dst and $entry.

  - Your boot order was not changed. Boot the entry once with:
        cachyos-eac-boot-once
    or pick "CachyOS EAC" in the firmware boot menu.
  - Do NOT run sbctl sign or sbctl-batch-sign on anything under
    $dst. If "sbctl list-files" lists those paths, remove them with
    "sbctl remove-file <path>" and re-run this script.
  - Check the result after booting with: cachyos-eac-verify
EOF
