# pkgs/default.nix — the package registry: the ONE table naming every
# custom package in this flake. Both consumers — the per-host nixpkgs
# overlay (parts/overlay.nix) and the flake's perSystem packages output
# (parts/packages.nix) — build from these entries, so a package can never
# exist in one and drift from the other (previously five attrs were
# registered twice, through two different nixpkgs instantiations).
#
# Registration rules:
#   * Every pkgs/<dir>/default.nix is discovered automatically — add a
#     directory with a default.nix and `git add` it; it is in the overlay
#     and in .#packages with no other edit.
#   * `renames` — discovered packages whose attr name differs from the
#     directory name (llama-cpp builds as llama-cpp-050).
#   * `extra`  — packages whose entry file is not <dir>/default.nix.
#   * `excluded` — NOT overlayed on purpose: consumed by callPackage at
#     their use site (kernel-version- or input-argument-matched). Listed
#     here so the registry is exhaustive and the exclusion is deliberate.
#
# Not in this table: `freebuff` (passthrough of an llm-agents input
# package, see parts/overlay.nix) and the nixpkgs fix layers
# (pkgs/fixes.nix) — those patch existing derivations rather than add new
# ones.
{ import-tree }:

let
  # Every <dir>/default.nix exactly one level under pkgs/. leaves-mode
  # returns the file list (not modules); import-tree filters match
  # RELATIVE paths (hence no leading .*/ — this file itself, at depth 0,
  # and non-default entry files like genymotion.nix fall out of the set).
  discovered = import-tree.leaves.match "/[^/]+/default\.nix" ./.;

  attrOf = p: builtins.baseNameOf (dirOf p);

  renames = {
    llama-cpp = "llama-cpp-050";
  };

  excluded = [
    # pkgs/ryogami-we: callPackage'd by modules/wallpaper-engine.nix with
    # build arguments (ryoku source pin) that only that call site knows.
    "ryogami-we"
    # pkgs/cachyos-eac: an attrset of packages (kernel + boot chain + helpers),
    # not a derivation, and every entry is built with the host's pkgs. Overlaying
    # it would also expose a non-derivation to `nix flake check`.
    "cachyos-eac"
    # pkgs/easyanticheat-eos: needs Epic's binary (`src`), which only the
    # operator's install provides; callPackage'd by modules/fortnite-ready.nix.
    "easyanticheat-eos"
    # pkgs/rtw89-morrownr: an out-of-tree kernel module. It must be built
    # against the kernel of the generation it loads in, so it is callPackage'd
    # at the one site that knows that kernel (configuration.nix,
    # boot.extraModulePackages) — same reason as hid-vader3.
    "rtw89-morrownr"
  ];

  auto = builtins.listToAttrs (map
    (p: {
      name = renames.${attrOf p} or (attrOf p);
      value = p;
    })
    (builtins.filter (p: !builtins.elem (attrOf p) excluded) discovered));

  extra = {
    # Upstream .bin URL 403 fix lives in a non-default entry file
    # (pkgs/genymotion/genymotion.nix) — also referenced by
    # pkgs/check-updates' version table; do not move it.
    genymotion = ./genymotion/genymotion.nix;
  };
in
{
  entries = auto // extra;
  inherit excluded;
}
