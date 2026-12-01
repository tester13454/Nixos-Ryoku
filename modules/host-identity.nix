{ config, lib, pkgs, ... }:

let
  cfg = config.ryoku.host;
  cpu = config.myHost.cpuVendor;
  gpu = config.myHost.gpuVendor;
in
{
  options.myHost = {
    cpuVendor = lib.mkOption {
      type = lib.types.enum [ "amd" "intel" ];
      default = "amd";
      description = ''
        CPU vendor of this machine. Drives the microcode update and the
        kvm-amd/kvm-intel module (hosts/_generic-hardware.nix derives it from
        this option, so a hand-copied template is right on an Intel box too).
      '';
    };

    gpuVendor = lib.mkOption {
      type = lib.types.enum [ "amd" "intel" ];
      default = "amd";
      description = ''
        GPU vendor of this machine, for the vendor-specific userspace stack.
        AMD needs nothing beyond mesa's radeonsi/radv; "intel" adds the iHD
        VA-API driver and the oneVPL runtime, without which hardware video
        decode/encode silently runs on the CPU (and Sunshine's vaapi encoder
        fails outright). libva autodetects iHD, so no driver-name override is
        forced — that would break an AMD card.
      '';
    };

    liveMedia = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        This machine is a bootable medium (hosts/live.nix), not an installed
        system: it boots on hardware it cannot know in advance, so both CPU
        vendors' microcode is included instead of just the configured one.
      '';
    };
  };

  options.ryoku.host = {
    username = lib.mkOption {
      type = lib.types.str;
      description = ''
        Primary user name for this device. Set it in hosts/<name>.nix
        (copy hosts/generic.nix to start). Evaluation stops here with a
        missing-option error otherwise — that is intentional fail-fast.
      '';
      example = "mst";
    };

    homeDirectory = lib.mkOption {
      type = lib.types.str;
      default = "/home/${cfg.username}";
      description = "Home directory for the primary user.";
    };

    flakeDirectory = lib.mkOption {
      type = lib.types.str;
      default = "${cfg.homeDirectory}/nixos";
      description = "Live NixOS flake checkout used by nixified.";
    };
  };

  config = {
    # mkMerge so other modules (e.g. modules/guardian.nix, which declares
    # child accounts) can add users and homes without a definition clash.
    users.users = lib.mkMerge [
      {
        ${cfg.username} = {
          isNormalUser = true;
          name = cfg.username;
          home = cfg.homeDirectory;
          extraGroups = [
            "wheel"
            "networkmanager"
            "hermes"
            "vboxusers"
            "kvm"
            "gamemode"
            "input"
            "lp"
          ];
        };
      }
    ];

    users.extraGroups.vboxusers.members = [ cfg.username ];
    home-manager.users = lib.mkMerge [
      {
        ${cfg.username} = import ../home.nix;
      }
    ];
    programs.nixified.directory = cfg.flakeDirectory;

    # Microcode for the configured vendor. mkForce wins over the mkDefault
    # line in the generated hardware-configuration.nix without a
    # duplicate-definition conflict. Both vendors are always *defined* here so
    # the other one is explicitly off: a generated hardware file enables AMD
    # by default, which used to put amd-ucode in an Intel machine's initrd.
    # liveMedia opts into both, since a stick boots on unknown hardware.
    hardware.cpu.amd.updateMicrocode =
      lib.mkForce (config.hardware.enableRedistributableFirmware
        && (cpu == "amd" || config.myHost.liveMedia));
    hardware.cpu.intel.updateMicrocode =
      lib.mkForce (config.hardware.enableRedistributableFirmware
        && (cpu == "intel" || config.myHost.liveMedia));

    # GPU side of the same question (myHost.gpuVendor). AMD is covered by
    # mesa's radeonsi/radv with no extra packages; an Intel iGPU needs its
    # VA-API driver, or hardware video decode/encode silently falls back to
    # the CPU and Sunshine's vaapi encoder fails outright. libva autodetects
    # iHD on machines that have it, so no LIBVA_DRIVER_NAME is forced here —
    # forcing it would break an AMD card, and the live medium carries both.
    hardware.graphics.extraPackages =
      lib.optionals (gpu == "intel") (with pkgs; [
        intel-media-driver # iHD VA-API driver, Gen8+
        vpl-gpu-rt # oneVPL runtime for QSV encode paths
      ]);
  };
}
