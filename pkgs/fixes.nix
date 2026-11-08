# pkgs/fixes.nix — nixpkgs fix layers: patches to EXISTING derivations,
# not new packages (those live in pkgs/default.nix's registry). Kept as a
# separate overlay so package registration and nixpkgs patching stay
# visibly distinct. Each fix carries its removal condition.

final: prev: {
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
  # so the nixpkgs pin (sha256-DHMX...) no longer matches (got sha256-RwIn...).
  # Applied as a pythonPackagesExtension so it reaches every python env in
  # the system profile. Remove once nixos-unstable carries the corrected hash.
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
}
