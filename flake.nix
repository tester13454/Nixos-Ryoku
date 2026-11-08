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
    # Dendritic substrate: flake-parts renders the flake schema from module
    # options; import-tree discovers the parts/ modules below (and the
    # modules/, hosts/, pins/ trees they wire). Pin import-tree to signed
    # releases — it is a single pure-builtins default.nix.
    flake-parts.url = "github:hercules-ci/flake-parts";
    import-tree.url = "github:denful/import-tree/v0.3.0";
  };

  # Every non-entry-point .nix file under parts/ is a flake-parts module,
  # auto-imported (dendritic pattern; see docs/ONBOARDING.md). The tree is
  # only as visible as git makes it: new part files must be `git add`-ed
  # before they evaluate.
  outputs = inputs:
    inputs.flake-parts.lib.mkFlake { inherit inputs; }
      (inputs.import-tree ./parts);
}
