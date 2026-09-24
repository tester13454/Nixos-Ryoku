{
  description = "NixOS system configuration";

  inputs = {
    ryoku = {
      url = "github:aethctl/Ryoku-on-NixOS/main";
    };
    # Pinned to ryoku's own nixpkgs (see flake.lock nodes.ryoku.inputs.nixpkgs).
    # Provides the ABI-matched quickshell for ryogami's wall-ui picker
    # (programs.wallpaper-engine sets RYOGAMI_QUICKSHELL_BIN from it).
    # Re-sync the rev whenever the ryoku input updates past it.
    ryoku-nixpkgs = {
      url = "github:NixOS/nixpkgs/56c02bc00adcf003215cc4bd996d6efaf4cff188";
    };
    nur.url = "github:nix-community/NUR";
    hermes-agent.url = "github:NousResearch/hermes-agent";
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    llm-agents.url = "github:numtide/llm-agents.nix";
    home-manager = {
      url = "github:nix-community/home-manager";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    bedrock-on-linux = {
      url = "github:Wyze3306/BedrockOnLinux";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { self, nixpkgs, ryoku, ryoku-nixpkgs, hermes-agent, nur, home-manager, llm-agents, bedrock-on-linux, ... }@inputs:
    {
      # `nix build .#tt-offline` — standalone package (also exposed as pkgs.tt-offline)
      packages.x86_64-linux.tt-offline =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/tt-offline { };
      packages.x86_64-linux.nixified =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/nixified { };
      packages.x86_64-linux.opencode =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/opencode { };
      nixosConfigurations.nixos = nixpkgs.lib.nixosSystem {
        system = "x86_64-linux";

        #Pass inputs down to other modules
        specialArgs = { inherit inputs; };

        modules = [
          ryoku.nixosModules.default
          ./ryoku.nix
          ./configuration.nix
          ./hosts/nixos.nix
          ./modules/nixified.nix
          hermes-agent.nixosModules.default
          nur.modules.nixos.default
          # Custom overlay — exposes ./pkgs/*.nix as pkgs.<name> (like NUR does for helium)
          # Usage in packages.nix/home.nix: just add `tiktok-desktop` to home.packages
          {
            nixpkgs.overlays = [
              (final: prev: {
                tiktok-desktop = final.callPackage ./pkgs/tiktok-desktop {};
                tt-offline = final.callPackage ./pkgs/tt-offline {};
                nixified = final.callPackage ./pkgs/nixified {};
                opencode = final.callPackage ./pkgs/opencode {};
                freebuff = inputs.llm-agents.packages.${prev.stdenv.hostPlatform.system}.freebuff;
                # Fix genymotion 3.8.0 URL 403 — use local 3.10.0 derivation (upstream .bin removed)
                genymotion = final.callPackage ./pkgs/genymotion/genymotion.nix {};
                # Fix 2026-09-17: upstream microsoft/playwright-python re-tagged v1.63.0,
                # so nixpkgs pin sha256-DHMX... no longer matches (got sha256-RwIn...).
                # Override src until upstream nixpkgs fixes the hash.
                pythonPackagesExtensions = prev.pythonPackagesExtensions ++ [
                  (py-final: py-prev: {
                    playwright = py-prev.playwright.overrideAttrs (_old: {
                      src = prev.fetchFromGitHub {
                        owner = "microsoft";
                        repo = "playwright-python";
                        tag = "v1.63.0";
                        hash = "sha256-RwIn+0EcHnStjORVFmT7gp4bGjl+qer1FgtI3+aPF2w=";
                      };
                    });
                  })
                ];
              })
            ];
          }
          home-manager.nixosModules.home-manager
          {
            home-manager.useGlobalPkgs = true;
            home-manager.useUserPackages = true;
            home-manager.backupFileExtension = "hm-backup";
            home-manager.extraSpecialArgs = { inherit inputs; };
          }
        ];
      };
    };
}