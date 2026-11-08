{ config, lib, ... }:

let
  cfg = config.ryoku.host;
in
{
  options.myHost = {
    cpuVendor = lib.mkOption {
      type = lib.types.enum [ "amd" "intel" ];
      default = "amd";
      description = ''
        CPU vendor of this machine. Drives the microcode-update default.
        (The kvm-amd/kvm-intel module itself comes from the generated
        hardware-configuration.nix — scripts/setup.sh regenerates it.)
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
    # duplicate-definition conflict (only one branch ever defines anything).
    # The kvm-amd/kvm-intel module itself always comes from the generated
    # hardware file — scripts/setup.sh regenerates it per machine.
    hardware.cpu.amd.updateMicrocode = lib.mkIf (config.myHost.cpuVendor == "amd")
      (lib.mkForce config.hardware.enableRedistributableFirmware);
    hardware.cpu.intel.updateMicrocode = lib.mkIf (config.myHost.cpuVendor == "intel")
      (lib.mkForce config.hardware.enableRedistributableFirmware);
  };
}
