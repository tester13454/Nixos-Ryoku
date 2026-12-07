#!/usr/bin/env bash
#
# Boot the "CachyOS EAC" firmware entry exactly once (EFI BootNext).
# The following boot goes back to your normal default entry.

usage() {
  cat <<'EOF'
Usage: cachyos-eac-boot-once [--dry-run] [--no-reboot]

  --dry-run    Only print the BootNext value that would be set.
  --no-reboot  Set BootNext but do not reboot.
EOF
}

dry_run=0
reboot=1

die() { printf 'error: %s\n' "$*" >&2; exit 1; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run) dry_run=1; shift ;;
    --no-reboot) reboot=0; shift ;;
    -h | --help) usage; exit 0 ;;
    *) usage >&2; die "unknown option: $1" ;;
  esac
done

[ "$(id -u)" -eq 0 ] || die "must be run as root"

num=$(efibootmgr | sed -n 's/^Boot\([0-9A-F]\{4\}\)\* CachyOS EAC.*/\1/p' | head -n1)
[ -n "$num" ] || die 'no "CachyOS EAC" firmware entry found; run cachyos-eac-install first'

printf 'CachyOS EAC firmware entry: %s\n' "$num"

if [ "$dry_run" -eq 1 ]; then
  printf '+ efibootmgr --bootnext %s\n' "$num"
  exit 0
fi

efibootmgr --bootnext "$num" || die "efibootmgr failed to set BootNext"
printf 'BootNext set. The next boot starts CachyOS (EAC).\n'

if [ "$reboot" -eq 1 ]; then
  printf 'Rebooting in 5 seconds, press Ctrl-C to cancel.\n'
  sleep 5
  systemctl reboot
fi
