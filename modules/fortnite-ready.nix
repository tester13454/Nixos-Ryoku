# Fortnite / Easy Anti-Cheat Linux v2 — the playable mode.
#
# Fortnite has been available on Linux since 2026-12-02 (beta): the Windows
# build runs through Proton from Epic's native Linux launcher, gated by Easy
# Anti-Cheat Linux v2. EAC v2 loads no kernel module; it requires a boot chain
# whose kernel and modules are signed with a key Epic trusts, Secure Boot,
# TPM 2.0, measured boot, IOMMU with translation, kernel lockdown in integrity
# mode, kexec disabled and the BPF LSM.
#
# A kernel built by this repo can never satisfy that: it would be signed with
# this machine's key, which Epic does not trust. So this module boots the
# prebuilt, CachyOS-signed `linux-cachyos-eac` kernel (the same binary CachyOS
# ships to its own users) through the CachyOS-signed systemd-boot, as its own
# firmware entry, with a NixOS-built initrd from that kernel's module tree.
# Nothing is rebuilt or re-signed; the everyday system is untouched and keeps
# booting Limine with the stock kernel.
#
#   my.features.fortniteReady = true;
#
# One-time setup (docs/FORTNITE-LINUX.md has the full runbook):
#   1. sudo cachyos-eac-enroll-db --execute     # own db key + CachyOS EAC CA
#   2. sudo cachyos-eac-sign                   # sign Limine / NixOS kernels
#   3. sudo cachyos-eac-install --write-loader-conf
#   4. enable Secure Boot in the firmware, then: sudo cachyos-eac-boot-once
#   5. sudo cachyos-eac-verify                  # after booting the EAC entry
#
# Every rebuild rewrites the boot manager and kernel copies, dropping their
# signatures. `nixified switch|update|boot` run step 2 again when they finish,
# so only a bare `nixos-rebuild switch` (or NIXIFIED_NO_SIGN=1) needs it by hand
# before rebooting.
{ config, lib, pkgs, ... }:

let
  cfg = config.my.features.fortniteReady;
  fcfg = config.my.fortnite;

  # Non-derivation package set (excluded from pkgs/default.nix's registry).
  eac = pkgs.callPackage ../pkgs/cachyos-eac { };

  # Epic's anti-cheat service binary, run from the operator's copy. It cannot
  # be copied into the store from the flake: the path lives outside the flake
  # (usually $HOME), which pure evaluation forbids, and nixified builds purely.
  # nix-ld (configuration.nix) supplies the FHS loader and libsystemd the
  # binary needs, so the packaged copy (pkgs/easyanticheat-eos) is not used.
  uid =
    let
      u = config.users.users.${config.ryoku.host.username}.uid;
    in
    if u == null then "1000" else toString u;

  # The command line Easy Anti-Cheat Linux v2 checks the measured cmdline for.
  # Taken from the CachyOS EAC PKGBUILD and the CachyOS wiki. amd_iommu=on is
  # included for AMD (IOMMU has to be on for both vendors); on Intel the
  # intel_iommu=on entry does the same job.
  eacKernelParams = [
    "lockdown=integrity"
    "lsm=landlock,lockdown,yama,integrity,bpf"
    "iommu.passthrough=0"
    "intel_iommu=on"
    "amd_iommu=on"
    "module.sig_enforce=1"
    "sysctl.kernel.kexec_load_disabled=1"
  ];
in
{
  options.my.fortnite = {
    specialisationName = lib.mkOption {
      type = lib.types.str;
      default = "fortnite";
      description = ''
        Name of the NixOS specialisation that carries the EAC kernel. The
        install script reads its kernel and initrd from
        /run/current-system/specialisation/<name>.
      '';
    };

    extraKernelParams = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "amdgpu.ppfeaturemask=0xffffffff" ];
      description = "Extra kernel parameters appended to the EAC boot entry.";
    };

    eacSetupBinary = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/home/mst/eac/EasyAntiCheat_EOS_Setup";
      description = ''
        Path to Epic's `EasyAntiCheat_EOS_Setup` binary, copied out of the
        Fortnite install (inside the Proton prefix, under the game's
        EasyAntiCheat directory). Without it, EAC's first protected launch
        fails with "Easy Anti-Cheat service installation failed with 13" on
        NixOS, because Epic's installer cannot run from inside Proton.
      '';
    };
  };

  config = lib.mkIf cfg {
    # The readiness checker, runnable any time (read-only, unprivileged).
    environment.systemPackages = [
      pkgs.fortnite-readiness

      # The boot-chain helpers.
      eac.cachyos-eac-install
      eac.cachyos-eac-boot-once
      eac.cachyos-eac-verify
      eac.cachyos-eac-enroll-db
      eac.cachyos-eac-sign

      # Tools the runbook calls by hand; small, and every one of them is
      # otherwise a "command not found" in the middle of a firmware step.
      pkgs.sbctl
      pkgs.sbsigntool
      pkgs.efibootmgr
      pkgs.mokutil
    ];

    # The protected-game boot entry. It runs the prebuilt, CachyOS-signed
    # kernel with a NixOS initrd generated from that kernel's signed module
    # tree. It is built here but must be started through the CachyOS-signed
    # systemd-boot; the bootloader entry NixOS generates is not EAC-valid.
    specialisation.${fcfg.specialisationName} = {
      inheritParentConfig = true;

      configuration = {
        boot.kernelPackages = lib.mkForce eac.linuxPackages-cachyos-eac;
        boot.kernelPatches = lib.mkForce [ ];
        boot.extraModulePackages = lib.mkForce [ ];

        # mkAfter: the kernel honours only the last lsm= on the command line.
        boot.kernelParams = lib.mkAfter (eacKernelParams ++ fcfg.extraKernelParams);

        # Defence in depth: the measured cmdline option above is what EAC reads,
        # this keeps kexec disabled for the running system too.
        boot.kernel.sysctl."kernel.kexec_load_disabled" = 1;
        boot.kexec.enable = false;

        # VirtualBox cannot work here: the EAC kernel loads only modules signed
        # at CachyOS build time, so vboxdrv/vboxnetadp/vboxnetflt do not exist.
        # The inherited vboxnet0.service still Requires /dev/vboxnetctl, so it
        # waits the full 90s device timeout and leaves a failed unit behind.
        # Drop it (and its address-config sibling) from this boot only; the
        # normal generation keeps VirtualBox/Genymotion working.
        systemd.services.vboxnet0.enable = lib.mkForce false;
        systemd.services.vboxnet0.wantedBy = lib.mkForce [ ];
        systemd.services."network-addresses-vboxnet0".enable = lib.mkForce false;
        systemd.services."network-addresses-vboxnet0".wantedBy = lib.mkForce [ ];

        # EAC's service talks to the TPM; give it the userspace stack.
        security.tpm2.enable = true;

        assertions = [
          {
            assertion = !(config.boot.supportedFilesystems.zfs or false);
            message = ''
              fortniteReady: ZFS is not usable with the EAC kernel. It only loads
              modules signed at CachyOS build time, and linux-cachyos-eac-zfs is
              not wired up here. Disable ZFS or my.features.fortniteReady.
            '';
          }
        ];
      };
    };

    warnings = [
      ''
        fortniteReady: the EAC kernel also appears as a normal NixOS boot entry
        (specialisation "${fcfg.specialisationName}"). Starting it from Limine
        does NOT pass Easy Anti-Cheat, because only the CachyOS-signed
        systemd-boot entry is a verified, measured boot chain. Use
        `sudo cachyos-eac-boot-once` and read docs/FORTNITE-LINUX.md.
      ''
    ]
    ++ lib.optional (config.boot.extraModulePackages != [ ]) ''
      fortniteReady: boot.extraModulePackages are dropped from the EAC entry
      (the EAC kernel only loads modules signed with it). On this host that
      includes the Flydigi Vader 3 Pro driver: the controller still works as a
      generic HID gamepad in the EAC session, without the vendor fix. The normal
      generation keeps both.
    '';

    # Epic's EAC service, pre-installed so the first protected launch does not
    # try (and fail) to install it from inside the Proton sandbox.
    systemd.sockets.easyanticheat_eos = lib.mkIf (fcfg.eacSetupBinary != null) {
      description = "Easy Anti-Cheat (Epic Online Services) — starts the anti-cheat service when a protected game launches";
      documentation = [ "https://easy.ac" ];
      wantedBy = [ "sockets.target" ];
      socketConfig = {
        ListenSequentialPacket = "@easyanticheat_eos";
        NonBlocking = "yes";
      };
    };

    systemd.services.easyanticheat_eos = lib.mkIf (fcfg.eacSetupBinary != null) {
      description = "Easy Anti-Cheat (Epic Online Services)";
      documentation = [ "https://easy.ac" ];
      requires = [ "easyanticheat_eos.socket" ];
      startLimitIntervalSec = 10;
      startLimitBurst = 20;
      serviceConfig = {
        ExecStart = "${fcfg.eacSetupBinary}";
        # Type=notify: the unit only counts as started once the service says so.
        Type = "notify";
        NotifyAccess = "main";
        TimeoutStartSec = 10;
        # Without this the binary treats a no-argument run as a mistyped setup
        # command: prints its usage text, exits 1, and the socket hits its
        # trigger limit — the game then still will not start.
        Environment = [ "EAC_MODE_SERVICE=1" ];
      };
    };

    # EAC's installer checks these paths before deciding it has to install
    # anything. Providing them means it never tries to escalate out of the
    # game's Proton sandbox.
    systemd.tmpfiles.rules = lib.mkIf (fcfg.eacSetupBinary != null) [
      "d /usr/local/bin 0755 root root -"
      "L+ /usr/local/bin/easyanticheat_eos - - - - ${fcfg.eacSetupBinary}"
      "d /var/lib/easyanticheat_eos 0755 root root -"
      "d /var/lib/easyanticheat_eos/authorizedusers 0755 root root -"
      # One file per authorised UID.
      "f /var/lib/easyanticheat_eos/authorizedusers/${uid} 0644 root root -"
    ];
  };

  meta.maintainers = [ ];
}
