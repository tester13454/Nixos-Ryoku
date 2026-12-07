#!/usr/bin/env bash
#
# Post-boot checklist for the CachyOS EAC entry. Run this after booting
# "CachyOS (EAC)". It mirrors the checks CachyOS' `eac-status` performs; that
# tool ships only in cachyos-settings and is not available on NixOS.
#
# Exit status: 0 when every check passes, 1 otherwise.

ok=0
bad=0

pass() { printf '[ OK ] %s\n' "$*"; ok=$((ok + 1)); }
fail() { printf '[FAIL] %s\n' "$*"; bad=$((bad + 1)); }
note() { printf '[note] %s\n' "$*"; }

[ "$(id -u)" -eq 0 ] || note "some checks need root; re-run with sudo for full output"

# Secure Boot and firmware state.
if mokutil --sb-state 2>/dev/null | grep -q 'SecureBoot enabled'; then
  pass "Secure Boot is enabled"
elif mokutil --sb-state 2>/dev/null | grep -q 'SecureBoot disabled'; then
  fail "Secure Boot is disabled"
else
  fail "cannot read Secure Boot state (mokutil failed)"
fi

if [ -e /sys/class/tpm/tpm0 ]; then
  pass "TPM 2.0 present ($(cat /sys/class/tpm/tpm0/tpm_version_major 2>/dev/null || echo '?'))"
else
  fail "no TPM device at /sys/class/tpm/tpm0"
fi

# Kernel hardening as measured by EAC.
if grep -q '\[integrity\]' /sys/kernel/security/lockdown 2>/dev/null; then
  pass "lockdown is in [integrity] mode"
else
  fail "lockdown is not in integrity mode: $(cat /sys/kernel/security/lockdown 2>/dev/null || echo '(unreadable)')"
fi

if grep -qw bpf /sys/kernel/security/lsm 2>/dev/null; then
  pass "BPF LSM is active"
else
  fail "BPF LSM is not active: $(cat /sys/kernel/security/lsm 2>/dev/null || echo '(unreadable)')"
fi

if [ "$(cat /sys/module/module/parameters/sig_enforce 2>/dev/null)" = "Y" ]; then
  pass "module signature enforcement is on"
else
  fail "module signature enforcement is off (module.sig_enforce=1 missing?)"
fi

if [ "$(cat /proc/sys/kernel/kexec_load_disabled 2>/dev/null)" = "1" ]; then
  pass "kexec is disabled"
else
  fail "kexec is not disabled (kernel.kexec_load_disabled != 1)"
fi

for opt in lockdown=integrity module.sig_enforce=1 iommu.passthrough=0; do
  if grep -q -- "$opt" /proc/cmdline; then
    pass "cmdline has $opt"
  else
    fail "cmdline is missing $opt"
  fi
done

if [ "$(uname -r)" = "$CACHYOS_EAC_MODDIR" ]; then
  pass "running the EAC kernel $CACHYOS_EAC_MODDIR"
else
  fail "running $(uname -r), expected $CACHYOS_EAC_MODDIR"
fi

# Signatures: the running system's kernel, and the bootloader from the ESP.
# When booted through the EAC entry, /run/current-system *is* the
# specialisation, so /run/booted-system is the reliable path.
krnl=/run/booted-system/kernel
[ -e "$krnl" ] || krnl=/run/current-system/kernel
if [ -e "$krnl" ] && sbverify --cert "$CACHYOS_EAC_CA" "$krnl" >/dev/null 2>&1; then
  pass "EAC kernel is signed by the CachyOS EAC CA"
else
  fail "EAC kernel signature missing or not CachyOS-signed ($krnl)"
fi

esp=$(bootctl --print-esp-path 2>/dev/null || true)
esp=${esp%/}
if [ -n "$esp" ] && sbverify --cert "$CACHYOS_EAC_CA" "$esp/EFI/cachyos-eac/systemd-bootx64.efi" >/dev/null 2>&1; then
  pass "systemd-boot is signed by the CachyOS EAC CA"
else
  fail "systemd-boot signature missing or not CachyOS-signed"
fi

# The CA has to be enrolled for the firmware to accept those files.
if command -v sbctl >/dev/null 2>&1; then
  if sbctl list-enrolled-keys 2>/dev/null | grep -q 'CachyOS EAC CA'; then
    pass "CachyOS EAC CA is enrolled in the Secure Boot db"
  else
    fail "CachyOS EAC CA is not enrolled (run cachyos-eac-enroll-db)"
  fi
  if sbctl list-files 2>/dev/null | grep -q 'cachyos-eac'; then
    fail "sbctl tracks CachyOS-signed files and will re-sign them; run: sbctl remove-file <path>"
  else
    pass "sbctl does not track the CachyOS-signed files"
  fi
else
  note "sbctl not installed; skipping enrolled-key and sbctl-database checks"
fi

# IOMMU has to be on with DMA translation.
groups=$(find /sys/kernel/iommu_groups -mindepth 1 -maxdepth 1 -type d 2>/dev/null | wc -l)
if [ "$groups" -gt 0 ]; then
  pass "IOMMU is active with $groups groups"
else
  fail "no IOMMU groups; enable IOMMU in firmware and boot with iommu.passthrough=0"
fi

printf '\n'
if [ "$bad" -eq 0 ]; then
  printf 'All %d checks passed.\n' "$ok"
  note "This does not prove EAC accepts the system; only launching a protected"
  note "game does. Start Fortnite from the Epic Games Launcher (Proton beta)."
  exit 0
fi

printf '%d of %d checks failed.\n' "$bad" "$((ok + bad))"
exit 1
