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
      packages.x86_64-linux.charplatform-server-dev =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/charplatform-server-dev { };
      packages.x86_64-linux.charplatform-memory-worker-dev =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/charplatform-memory-worker-dev { };
      packages.x86_64-linux.nixified =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/nixified { };
      packages.x86_64-linux.opencode =
        nixpkgs.legacyPackages.x86_64-linux.callPackage ./pkgs/opencode { };
      # Multi-host helper: each hosts/<name>.nix is a thin per-machine
      # override on top of the shared ./configuration.nix base.
      # Add a new machine by copying hosts/generic.nix to hosts/<name>.nix
      # and adding it to the list below — no other file needs editing.
      # `nixos` stays the default for backwards compat (apply.sh, pins toolkit).
      nixosConfigurations =
        let
          mkHost = hostFile: nixpkgs.lib.nixosSystem {
            system = "x86_64-linux";

            #Pass inputs down to other modules
            specialArgs = { inherit inputs; };

            modules = [
              ryoku.nixosModules.default
              ./ryoku.nix
              ./configuration.nix
              hostFile
          hermes-agent.nixosModules.default
          nur.modules.nixos.default
          # Custom overlay — exposes ./pkgs/*.nix as pkgs.<name> (like NUR does for helium)
          # Usage in packages.nix/home.nix: just add `tiktok-desktop` to home.packages
          {
            nixpkgs.overlays = [
              (final: prev: {
                tiktok-desktop = final.callPackage ./pkgs/tiktok-desktop {};
                charplatform-server = final.callPackage ./pkgs/charplatform-server {};
                charplatform-server-dev = final.callPackage ./pkgs/charplatform-server-dev {};
                charplatform-memory-worker-dev = final.callPackage ./pkgs/charplatform-memory-worker-dev {};
                tt-offline = final.callPackage ./pkgs/tt-offline {};
                nixified = final.callPackage ./pkgs/nixified {};
                pins = final.callPackage ./pkgs/pins {};
                check-updates = final.callPackage ./pkgs/check-updates {};
                opencode = final.callPackage ./pkgs/opencode {};
                # Prebuilt ONNX Runtime w/ AMD MIGraphX EP. nixpkgs' own
                # `rocmSupport = true` has no binary-cache substitute, so it
                # means a multi-hour local onnxruntime compile. This wraps AMD's
                # official prebuilt instead. Used by modules/obs.nix.
                onnxruntime-rocm-prebuilt = final.callPackage ./pkgs/onnxruntime-rocm-prebuilt {};
                # llama.cpp v0.5.0 for the platform's embedding + rerank sidecar.
                # nixpkgs pins v0.4.1, which has no /v1/rerank. See the file
                # header for why decision models need a separate derivation.
                llama-cpp-050 = final.callPackage ./pkgs/llama-cpp { };
                llama-cpp-decision = final.callPackage ./pkgs/llama-cpp-decision { };
                freebuff = inputs.llm-agents.packages.${prev.stdenv.hostPlatform.system}.freebuff;
                # Fix genymotion 3.8.0 URL 403 — use local 3.10.0 derivation (upstream .bin removed)
                genymotion = final.callPackage ./pkgs/genymotion/genymotion.nix {};
                # Fix 2026-10-02: lazarus' postInstall strips build-time `-rpath` flags out
                # of $NIX_LDFLAGS with sed, leaving a leading/trailing space behind; the new
                # wrapProgram PATH-segment validation then rejects it and lazarus-qt6 (build
                # dep of goverlay, modules/gaming.nix) dies with:
                #   #error --prefix NIX_LDFLAGS would introduce an empty PATH-like segment
                # Local copy of upstream fix d02c4b3 ("lazarus: fix build") — remove once
                # nixos-unstable contains that commit.
                lazarus-qt6 = prev.lazarus-qt6.overrideAttrs (old: {
                  postInstall =
                    assert prev.lib.hasInfix "| sed -re 's/-rpath [^ ]+//g'" old.postInstall;
                    builtins.replaceStrings
                      [ "| sed -re 's/-rpath [^ ]+//g'" ]
                      [ "| sed -re 's/-rpath [^ ]+//g' | sed -re 's/(^ *| *$)//g;'" ]
                      old.postInstall;
                });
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
        in
        {
          nixos = mkHost ./hosts/nixos.nix;
          # Same operator machine under its hostname; hosts/nixos.nix sets
          # programs.nixified.flakeAttr = "Dramatis", while the pins toolkit
          # defaults to "nixos" (NIXIFIED_FLAKE) — both attrs must exist.
          Dramatis = mkHost ./hosts/nixos.nix;
          generic = mkHost ./hosts/generic.nix;
        };
    };
}