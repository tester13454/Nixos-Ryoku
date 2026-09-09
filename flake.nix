{
  description = "NixOS system configuration";

  inputs = {
    ryoku = {
      url = "github:aethctl/Ryoku-on-NixOS/main";
    };
    nur.url = "github:nix-community/NUR";
    hermes-agent.url = "github:NousResearch/hermes-agent";
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    llm-agents.url = "github:numtide/llm-agents.nix";
    home-manager = {
      url = "github:nix-community/home-manager";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { self, nixpkgs, ryoku, hermes-agent, nur, home-manager, llm-agents, ... }@inputs:
    {
      nixosConfigurations.nixos = nixpkgs.lib.nixosSystem {
        system = "x86_64-linux";

        #Pass inputs down to other modules
        specialArgs = { inherit inputs; };

        modules = [
          ryoku.nixosModules.default
          ./ryoku.nix
          ./configuration.nix
          ./hardware-configuration.nix
          hermes-agent.nixosModules.default
          nur.modules.nixos.default
          # Custom overlay — exposes ./pkgs/*.nix as pkgs.<name> (like NUR does for helium)
          # Usage in packages.nix/home.nix: just add `tiktok-desktop` to home.packages
          {
            nixpkgs.overlays = [
              (final: prev: {
                tiktok-desktop = final.callPackage ./pkgs/tiktok-desktop {};
                freebuff = inputs.llm-agents.packages.${prev.system}.freebuff;
                # Fix genymotion 3.8.0 URL 403 — use local 3.10.0 derivation (upstream .bin removed)
                genymotion = final.callPackage ./pkgs/genymotion/genymotion.nix {};
              })
            ];
          }
          home-manager.nixosModules.home-manager
          {
            home-manager.useGlobalPkgs = true;
            home-manager.useUserPackages = true;
            home-manager.backupFileExtension = "hm-backup";
            home-manager.extraSpecialArgs = { inherit inputs; };
            home-manager.users.mst = import ./home.nix;
          }
        ];
      };
    };
}