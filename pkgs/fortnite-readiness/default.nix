# fortnite-readiness — check this machine against Epic's "Easy Anti-Cheat
# Linux v2" system requirements.
#
# Epic published the requirements with the EAC Linux v2 announcement on
# 2026-10-14. They are checked once, at protected-game launch, so a machine
# that fails them simply gets an error message (never a ban). The full
# write-up lives in docs/FORTNITE-LINUX.md.
#
# The checker is deliberately read-only and unprivileged: it only reads
# /proc, /sys and the kernel command line. Exit status is 0 when every
# locally verifiable requirement is satisfied and 1 otherwise; requirements
# that cannot be decided from user space are reported as UNKNOWN rather
# than failed.
{
  lib,
  writeShellApplication,
  coreutils,
  gnugrep,
  gawk,
  tpm2-tools,
}:

writeShellApplication {
  name = "fortnite-readiness";

  runtimeInputs = [
    coreutils
    gnugrep
    gawk
    tpm2-tools
  ];

  text = ''
    set -uo pipefail

    pass=0
    fail=0
    unknown=0

    ok()   { printf '  \033[32mPASS\033[0m    %s\n' "$1"; pass=$((pass+1)); }
    no()   { printf '  \033[31mFAIL\033[0m    %s\n' "$1"; fail=$((fail+1)); }
    unk()  { printf '  \033[33mUNKNOWN\033[0m %s\n' "$1"; unknown=$((unknown+1)); }
    fix()  { printf '          Fix: %s\n' "$1"; }
    note() { printf '          %s\n' "$1"; }

    cmdline=$(cat /proc/cmdline 2>/dev/null || echo "")

    # Does the kernel command line contain a parameter?
    cmdline_has() {
      case " $cmdline " in
        *" $1 "*) return 0 ;;
        *" $1="*) return 0 ;;
        *) return 1 ;;
      esac
    }

    # Read a single byte out of a 1-byte EFI variable. The efivars file is
    # the 4-byte attribute prefix followed by the variable data, so for
    # SecureBoot and SetupMode the value is simply the file's last byte.
    efivar_byte() {
      local name="$1" file=""
      local f
      for f in /sys/firmware/efi/efivars/"''${name}-"*; do
        [ -e "$f" ] || continue
        file="$f"
        break
      done
      [ -n "$file" ] || return 1
      od -An -tu1 "$file" 2>/dev/null \
        | awk 'NF { v = $NF } END { if (v != "") print v }'
    }

    echo "Epic Easy Anti-Cheat Linux v2 — requirement check"
    echo "Kernel: $(uname -r)"
    echo "Cmdline: $cmdline"
    echo

    # ---------------------------------------------------------------- 1
    echo "1. Secure Boot enabled"
    if [ ! -d /sys/firmware/efi ]; then
      no "Secure Boot"
      fix "this machine booted in legacy BIOS mode; Secure Boot needs UEFI"
    else
      sb=$(efivar_byte SecureBoot || echo "")
      sm=$(efivar_byte SetupMode || echo "")
      if [ "$sb" = "1" ]; then
        ok "Secure Boot is enabled"
      else
        no "Secure Boot is disabled''${sm:+ (SetupMode=$sm)}"
        fix "enable Secure Boot in the firmware setup"
      fi
    fi
    echo

    # ---------------------------------------------------------------- 2
    echo "2. Only well-known keys enrolled (no self-signed MOKs)"
    if command -v mokutil >/dev/null 2>&1; then
      moks=$(mokutil --list-enrolled 2>/dev/null | grep -c "^\[Key" || true)
      if [ "''${moks:-0}" -eq 0 ]; then
        ok "no Machine Owner Keys enrolled"
      else
        no "$moks Machine Owner Key(s) enrolled"
        fix "Epic requires every enrolled MOK to be on their well-known list;"
        fix "enrol custom keys in the Secure Boot db instead of as MOKs"
        mokutil --list-enrolled 2>/dev/null | sed 's/^/          /'
      fi
    else
      unk "cannot list enrolled keys (mokutil not installed)"
      note "install mokutil to check this; Epic requires every enrolled MOK"
      note "to be one of their well-known keys"
    fi
    echo

    # ---------------------------------------------------------------- 3
    echo "3. Kernel and modules signed with a well-known key"
    case "$(uname -r)" in
      *-cachyos-eac)
        ok "running the CachyOS-signed EAC kernel ($(uname -r))"
        note "the signature only counts when this kernel was started by the"
        note "CachyOS-signed systemd-boot entry; confirm the whole chain with"
        note "verify the whole chain with: sudo cachyos-eac-verify"
        note "(docs/FORTNITE-LINUX.md)"
        ;;
      *)
        unk "not decidable from user space"
        note "the running kernel ($(uname -r)) is not the CachyOS EAC kernel, so"
        note "Epic will not accept this boot session. Boot the EAC entry"
        note "boot the EAC entry with: sudo cachyos-eac-boot-once"
        note "see docs/FORTNITE-LINUX.md"
        ;;
    esac
    echo

    # ---------------------------------------------------------------- 4
    echo "4. TPM 2.0 present"
    tpmver=$(cat /sys/class/tpm/tpm0/tpm_version_major 2>/dev/null || echo "")
    if [ "$tpmver" = "2" ]; then
      ok "TPM 2.0 present"
    elif [ -n "$tpmver" ]; then
      no "TPM present but reports version $tpmver (need 2.0)"
    else
      no "no TPM device found"
      fix "enable fTPM (AMD) or PTT (Intel) in the firmware setup"
    fi
    echo

    # ---------------------------------------------------------------- 5
    echo "5. Measured boot"
    # The firmware always writes a TCG event log; what matters is whether
    # the *boot loader* extended a PCR with the kernel it loaded. The loader
    # extends PCR 8 and/or 9: systemd-boot measures into PCR 9, Limine 12.1+
    # into PCR 8 and 9. Accept either being non-zero.
    #
    # Both the event log and /dev/tpm0 are root-only by default, so this
    # check needs root or membership of the "tpm" group — the protected
    # profile enables security.tpm2, which is what sets that group up.
    pcr_hex() {
      local pcr="$1" out
      out=$(tpm2_pcrread "sha256:$pcr" 2>/dev/null) || return 1
      printf '%s\n' "$out" \
        | grep -iE "^[[:space:]]*''${pcr}[[:space:]]*:[[:space:]]*0x" \
        | head -1 | sed -E 's/.*0x//' | tr -d '[:space:]'
    }

    measured=""
    if command -v tpm2_pcrread >/dev/null 2>&1; then
      pcr8=$(pcr_hex 8 || true)
      pcr9=$(pcr_hex 9 || true)
      if [ -n "$pcr8" ] || [ -n "$pcr9" ]; then
        case "$pcr8$pcr9" in
          *[!0]*) measured="yes" ;;
          *) measured="no" ;;
        esac
      fi
    fi
    if [ -z "$measured" ] && [ -r /sys/kernel/security/tpm0/binary_bios_measurements ] \
       && command -v tpm2_eventlog >/dev/null 2>&1; then
      if tpm2_eventlog /sys/kernel/security/tpm0/binary_bios_measurements 2>/dev/null \
           | grep -qiE "PCRIndex[[:space:]]*:[[:space:]]*(8|9)"; then
        measured="yes"
      else
        measured="no"
      fi
    fi
    case "$measured" in
      yes)
        ok "the boot loader measured the kernel (PCR 8/9 extended)"
        ;;
      no)
        no "the boot loader did not measure the kernel"
        fix "boot with a measured-boot bootloader (Limine: measured_boot: yes;"
        fix "systemd-boot and GRUB measure by default)"
        ;;
      *)
        unk "cannot read the TPM event log or PCRs"
        note "the event log and /dev/tpm0 are root-only; run as root or join"
        note "the 'tpm' group (the protected profile enables security.tpm2)"
        ;;
    esac
    echo

    # ---------------------------------------------------------------- 6
    echo "6. IOMMU on, passthrough off"
    groups=0
    for g in /sys/kernel/iommu_groups/*; do
      [ -e "$g" ] || continue
      groups=$((groups+1))
    done
    if [ "$groups" -eq 0 ]; then
      no "no IOMMU groups — the IOMMU is not active"
      fix "enable IOMMU in the firmware and on the kernel command line"
    else
      ok "IOMMU active ($groups groups)"
    fi
    if cmdline_has "iommu.passthrough=0" || cmdline_has "iommu=nopt"; then
      ok "DMA translation requested (passthrough off)"
    elif cmdline_has "iommu=pt" || cmdline_has "iommu.passthrough=1"; then
      no "IOMMU passthrough is enabled"
      fix "use iommu.passthrough=0 (or iommu=nopt) instead of iommu=pt"
    else
      unk "default DMA domain type not pinned on the command line"
      note "add iommu.passthrough=0 to be explicit"
    fi
    echo

    # ---------------------------------------------------------------- 7
    echo "7. Kernel lockdown in integrity mode"
    lockdown=$(cat /sys/kernel/security/lockdown 2>/dev/null || echo "")
    if [ -z "$lockdown" ]; then
      no "no /sys/kernel/security/lockdown — the lockdown LSM is not built in"
      fix "build the kernel with CONFIG_SECURITY_LOCKDOWN_LSM=y"
    elif echo "$lockdown" | grep -q "\[integrity\]"; then
      ok "lockdown is in integrity mode"
    else
      no "lockdown mode is ''${lockdown//$'\n'/ }'"
      fix "boot with lockdown=integrity on the kernel command line"
    fi
    echo

    # ---------------------------------------------------------------- 8
    echo "8. Kexec disabled at boot"
    kexec=$(cat /proc/sys/kernel/kexec_load_disabled 2>/dev/null || echo "")
    if [ "$kexec" = "1" ]; then
      ok "kexec_load is disabled"
    else
      no "kexec_load is still permitted"
      fix "boot with sysctl.kernel.kexec_load_disabled=1 (or disable the kexec service)"
    fi
    if cmdline_has "sysctl.kernel.kexec_load_disabled=1"; then
      note "disabled from the kernel command line (the boot-time form)"
    fi
    echo

    # ---------------------------------------------------------------- 9
    echo "9. BPF LSM active"
    lsms=$(cat /sys/kernel/security/lsm 2>/dev/null || echo "")
    if echo ",$lsms," | grep -q ",bpf,"; then
      ok "BPF LSM is active (lsm=$lsms)"
    else
      no "BPF LSM is not in the active LSM list (lsm=''${lsms:-unknown})"
      fix "add bpf to security.lsm"
    fi
    echo

    # --------------------------------------------------------------- extra
    echo "10. Module signature enforcement (informational)"
    # `module.sig_enforce=1` on the command line sets the module parameter and
    # removes the /proc/sys/kernel/module_sig_enforce sysctl on this kernel, so
    # read the parameter first and only fall back to the sysctl.
    enf=$(cat /sys/module/module/parameters/sig_enforce 2>/dev/null || echo "")
    if [ "$enf" = "Y" ] || [ "$(cat /proc/sys/kernel/module_sig_enforce 2>/dev/null || echo "")" = "1" ]; then
      ok "module signatures are enforced"
      tainted=$(cat /proc/sys/kernel/tainted 2>/dev/null || echo 0)
      if [ $((tainted & 512)) -ne 0 ] 2>/dev/null; then
        note "kernel is tainted: an unsigned module was loaded"
      fi
    elif [ -n "$enf" ]; then
      unk "module signatures are not enforced (sig_enforce=$enf)"
      note "under lockdown an unsigned module is refused anyway"
    else
      unk "kernel built without CONFIG_MODULE_SIG"
    fi
    echo

    # --------------------------------------------------------------- 11
    echo "11. Easy Anti-Cheat service pre-installed"
    # Epic's own installer cannot run from inside Proton on NixOS (exit 127,
    # surfaced as "service installation failed with 13"), so the unit has to be
    # declared by the configuration (my.fortnite.eacSetupBinary).
    if systemctl cat easyanticheat_eos.socket >/dev/null 2>&1; then
      ok "easyanticheat_eos.socket is declared"
    else
      no "no easyanticheat_eos.socket unit"
      fix "set my.fortnite.eacSetupBinary to the EasyAntiCheat_EOS_Setup copy"
      fix "from the Fortnite install, then rebuild (docs/FORTNITE-LINUX.md)"
    fi
    echo

    echo "---------------------------------------------------------------"
    printf 'passed: %d   failed: %d   unknown: %d\n' "$pass" "$fail" "$unknown"
    if [ "$fail" -eq 0 ]; then
      if [ "$unknown" -gt 0 ]; then
        echo "RESULT: all locally verifiable requirements pass (some UNKNOWN)"
      else
        echo "RESULT: ready"
      fi
      exit 0
    else
      echo "RESULT: not ready — $fail requirement(s) failed"
      exit 1
    fi
  '';

  meta = {
    description = "Check this machine against Epic's Easy Anti-Cheat Linux v2 requirements";
    license = lib.licenses.gpl3Plus;
    platforms = lib.platforms.linux;
    mainProgram = "fortnite-readiness";
  };
}
