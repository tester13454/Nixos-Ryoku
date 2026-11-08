# pins.nix — pin registry loader.
#
# Pins live as self-contained modules in pins/<name>.nix (one pin per
# file); this loader declares the myPins option schema and auto-imports
# every tracked *.nix file there (untracked files are invisible to flake
# evaluation, so a pin exists iff its file is tracked). Removing a pin
# is deleting its file; the toolkit does that with `pins remove`.
#
# SOURCE SPECS — the `source` field of each pin is a short request that
# `pins resolve` expands into pins-lock.nix (committed like flake.lock):
#   mesa-26.2.3        exact version
#   mesa-26.2          best match: highest 26.2.x
#   mesa26             sugar for mesa-26 (highest 26.x)
#   mesa               latest version
#   mesa-26.2*         FLOATING prefix — `pins resolve --refresh` re-floats
#                     it to the newest 26.2.x, gated by the pin's
#                     glibc-compat condition (incompatible candidates are
#                     rejected automatically)
#   mesa->=26.2        lower bound: highest version >= 26.2
#   mesa-<27           upper bound: highest version < 27
#   mesa->=26.2-<26.3  range
#   nixpkgs@2026-09-19 date snapshot (closest master rev before the date)
#   nixpkgs/<rev> or a full URL   passthrough escape hatch
# Fixed pins resolve once and never move unless the spec changes; floating
# pins (`*`) track newer best matches on --refresh, always gate-checked.
#
# CONDITION TYPES, and the preset sugar:
#   glibc-compat   { type; target = "hyprland"; dep = "mesa"; }
#                  — target/dep expand via the tables below into the full
#                  flat map (binaryPkg, binaryPattern, depPkg, depLibGlob,
#                  and the gatePkg default); explicit keys always win.
#                  Full form still accepted:
#                  { type; binaryPkg; binaryPattern; depPkg; depLibGlob; }
#   version-until  { type; pkg; min }   active while effective version < min
#   stale-path     { type; pkg; path }   active while outPath == path
#   manual         { type = "manual"; } never auto-removed; reported only
#
# TOOLKIT (`pins`, also runs in `nixified update`, see `nixified pin …`):
#   pins check | pins apply | pins resolve [--refresh] | pins add
#   pins list | pins enable/disable NAME | pins remove NAME
#   pins migrate | pins doctor
{
  config,
  lib,
  pkgs,
  inputs,
  ...
}:

let
  # Preset tables for condition sugar (extend when pinning new stacks).
  presets = {
    targets = {
      hyprland = {
        binaryPkg = "config.programs.hyprland.package";
        binaryPattern = ".Hyprland-wrapped Hyprland";
      };
    };
    deps = {
      mesa = {
        depPkg = "pkgs.mesa";
        depLibGlob = "lib/libgallium-*.so";
        # default gatePkg for pins that apply mesa to the GL driver set
        gatePkg = "config.hardware.graphics.package";
      };
    };
  };

  # Expand condition sugar: { type = "glibc-compat"; target; dep; }
  # into the full flat map the toolkit consumes. Explicit keys win;
  # the sugar keys (type/target/dep) are kept — the gatePkg default
  # below reads `dep` from the expanded value.
  expandCondition = cond:
    if (cond.type or "") != "glibc-compat" then cond
    else
      let
        t = presets.targets.${cond.target or "__none__"} or { };
        d = presets.deps.${cond.dep or "__none__"} or { };
      in
      t // d // cond;
in
{
  # Auto-import every tracked pin module via import-tree (the same
  # discovery the parts/, modules/ and hosts/ trees use — one idiom
  # repo-wide). A pin exists iff its file is tracked: untracked files are
  # invisible to flake evaluation, so adding/removing a file is
  # adding/removing a pin. Removing the last pin cannot break evaluation:
  # an empty (or absent) tree imports nothing.
  imports = [ (inputs.import-tree ./pins) ];

  options.myPins = lib.mkOption {
    description = ''
      Pin registry consumed by the pins toolkit. Each entry documents why
      a pin exists (condition), what it overrides (applied by the pin's
      own module under pins/<name>.nix), and how to resolve its source
      (source spec). Entries are declared by the pin files themselves.
    '';
    type = lib.types.attrsOf (lib.types.submodule ({ config, ... }: {
      options = {
        enable = lib.mkOption {
          type = lib.types.bool;
          default = true;
          description = "Master switch. Disabled pins apply nothing.";
        };

        description = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = "Human-readable reason for the pin.";
        };

        source = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = ''
            Short source spec expanded by `pins resolve` into
            pins-lock.nix (e.g. "mesa-26.2.3", "mesa-26.2*"). Empty for
            pins whose module hand-writes its source.
          '';
        };

        gatePkg = lib.mkOption {
          type = lib.types.str;
          default =
            let c = config.condition;
            in if (c.type or "") == "glibc-compat" && c ? dep
            then (presets.deps.${c.dep} or { }).gatePkg or ""
            else "";
          description = ''
            Option path this pin's apply provides (e.g.
            "config.hardware.graphics.package"); `pins resolve` verifies
            re-resolved sources against the pinned binary through it.
            Defaults from the condition's dep preset when applicable.
          '';
        };

        condition = lib.mkOption {
          type = lib.types.attrsOf lib.types.str;
          default = { };
          apply = expandCondition;
          description = ''
            Machine-readable condition for the pins toolkit. Accepts the
            preset sugar ({ type = "glibc-compat"; target = "hyprland";
            dep = "mesa"; }) or the full flat form; the value read back
            is always the expanded map. `manual` = never auto-remove.
          '';
        };

        apply = lib.mkOption {
          type = lib.types.lazyAttrsOf lib.types.unspecified;
          default = { };
          description = ''
            Deprecated documentation field: overrides are applied by each
            pin module itself (pins/<name>.nix) under mkIf enable; this
            value is not interpreted by the loader.
          '';
        };
      };
    }));
  };

  config = {
    # Loud backwards-compat warning: legacy monolithic marker blocks
    # (`# pin: <name> begin … end`) in this file no longer apply their
    # overrides — they must be migrated to pins/<name>.nix files.
    warnings =
      let
        self = builtins.readFile ./pins.nix;
        isMarkerLine = l:
          let t = lib.trim l;
          in lib.hasPrefix "# pin:" t && lib.hasSuffix "begin" t;
        hasLegacy = lib.any isMarkerLine (lib.splitString "\n" self);
      in
      lib.optional hasLegacy ''
        pins.nix: legacy monolithic marker blocks detected (legacy
        `# pin: …` style). These blocks are NOT applied by the new
        loader — their overrides are silently inactive. Migrate them:
        run `pins migrate`, or create pins/<name>.nix per pin manually
        (see pins/mesa-glibc.nix for the format).
      '';
  };
}
