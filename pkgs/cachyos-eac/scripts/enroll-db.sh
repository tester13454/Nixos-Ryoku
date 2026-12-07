#!/usr/bin/env bash
#
# One-time Secure Boot setup for the EAC boot path.
#
# Secure Boot has to be enabled for EAC Linux v2, and the firmware has to accept
# two different keys:
#
#   * this machine's own key (sbctl) — signs Limine and the normal NixOS
#     kernels, i.e. the everyday boot chain. Epic's FAQ allows that: the
#     "well-known key" rule is scoped to the boot session where the protected
#     game runs. Own keys belong in db, never in MOKs, because every enrolled
#     MOK has to be well-known.
#   * the CachyOS EAC CA — verifies the CachyOS-signed systemd-boot and EAC
#     kernel. It must be in db for the firmware to start that entry.
#
# This changes firmware keys, so it only prints the plan unless --execute is
# given. Read the plan, make sure you have your recovery keys, then re-run.
#
# Warning: changing Secure Boot keys changes what the TPM measures. BitLocker on
# a Windows dual boot can ask for its recovery key, and a TPM-bound LUKS volume
# can ask for its passphrase. Have those ready first.

execute=0

usage() {
  cat <<'EOF'
Usage: cachyos-eac-enroll-db [--execute]

Without --execute this only prints the commands it would run.
With --execute:
  * with no sbctl keys yet: `sbctl create-keys`, then enrol this machine's db
    key, Microsoft's certificates and the CachyOS EAC CA (firmware must be in
    Setup Mode, Secure Boot disabled);
  * with sbctl keys already: append the CachyOS EAC CA to db and keep
    everything already enrolled (Secure Boot may stay enabled).

Run this only once. sbctl does not deduplicate entries and the firmware has
limited key storage.
EOF
}

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}
note() { printf 'note: %s\n' "$*" >&2; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --execute) execute=1; shift ;;
    -h | --help) usage; exit 0 ;;
    *) usage >&2; die "unknown option: $1" ;;
  esac
done

[ "$(id -u)" -eq 0 ] || die "must be run as root (or re-run with sudo)"

if [ -f /var/lib/sbctl/keys/db/db.key ]; then
  have_own_keys=1
else
  have_own_keys=0
fi

cat <<EOF
This will:

  1. install the CachyOS EAC CA certificate to
     /var/lib/sbctl/keys/custom/db/cachyos-eac-ca.der
EOF

if [ "$have_own_keys" -eq 1 ]; then
  cat <<'EOF'
  2. append it to db while keeping every key already enrolled:
     sbctl enroll-keys --append --partial db --custom --ignore-immutable
EOF
else
  cat <<'EOF'
  2. create this machine's own Secure Boot keys (sbctl create-keys), then
     enrol them together with Microsoft's certificates and the CachyOS EAC CA:
     sbctl enroll-keys --microsoft --custom --ignore-immutable

     This DELETES the firmware's current db. The firmware must be in Setup Mode
     with Secure Boot disabled (delete the factory keys in the firmware setup),
     or the command fails. Keep a way to disable Secure Boot before you start.
EOF
fi

cat <<EOF

Before you continue:
  - BitLocker: have the recovery key.
  - TPM-bound LUKS: have the passphrase.
  - Do not run this twice; sbctl adds the certificate again every time.

EOF

if command -v sbctl >/dev/null 2>&1; then
  sbctl status || true
  printf '\n'
else
  die "sbctl is not installed"
fi

if [ "$execute" -eq 0 ]; then
  cat <<EOF
Dry run. The commands are:

  install -Dm644 $CACHYOS_EAC_DB_CERT /var/lib/sbctl/keys/custom/db/cachyos-eac-ca.der
EOF
  if [ "$have_own_keys" -eq 1 ]; then
    echo "  sbctl enroll-keys --append --partial db --custom --ignore-immutable"
  else
    echo "  sbctl create-keys"
    echo "  sbctl enroll-keys --microsoft --custom --ignore-immutable"
  fi
  printf '\nRe-run with --execute to run them.\n'
  exit 0
fi

install -Dm644 "$CACHYOS_EAC_DB_CERT" /var/lib/sbctl/keys/custom/db/cachyos-eac-ca.der

if [ "$have_own_keys" -eq 1 ]; then
  sbctl enroll-keys --append --partial db --custom --ignore-immutable || die "sbctl failed to enrol keys"
else
  sbctl create-keys || die "sbctl could not create keys"
  # No --firmware-builtin: on ASUS and Gigabyte boards it can create duplicate
  # entries and the board then stops with a Secure Boot violation.
  sbctl enroll-keys --microsoft --custom --ignore-immutable || die "sbctl failed to enrol keys (is the firmware in Setup Mode?)"
fi

printf '\n'
sbctl list-enrolled-keys
cat <<'EOF'

The db section must now list "CachyOS EAC CA" (and, on a fresh setup, your own
Database Key plus Microsoft's certificates).

Next:
  1. sign your own boot chain ........................ cachyos-eac-sign  (sudo)
  2. install the EAC boot entry ..................... sudo cachyos-eac-install --write-loader-conf
  3. enable Secure Boot in the firmware if it is still disabled
  4. boot it once ................................... sudo cachyos-eac-boot-once
EOF
