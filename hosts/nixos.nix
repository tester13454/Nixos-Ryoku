# Operator machine (user "mst", hostname "Dramatis"; flake attrs `nixos` and
# `Dramatis` both resolve to this host — see flake.nix).
# Shared defaults live in configuration.nix; only machine-specific
# identity lives here so new hosts can be added without touching it.
{
  imports = [ ../hardware-configuration.nix ];

  networking.hostName = "Dramatis";
  networking.domain = null;

  ryoku.host.username = "mst";
  # This is the private operator checkout: keep building proprietary
  # components from local source. Redistributed configurations default
  # usePrivateSource to false and must use signed release artifacts.
  myPlatform.usePrivateSource = true;

  # Tailnet MagicDNS origin of the web client (CORS allowlist).
  myPlatform.corsOrigins = [ "https://nixos.unicorn-mixolydian.ts.net" ];

  myHost.cpuVendor = "amd";

  # Must match this host's key in flake.nix nixosConfigurations.
  programs.nixified.flakeAttr = "Dramatis";

  # This machine owns the Vader 3 Pro (MAC in modules/vader3-pro.nix), so keep
  # the fix stack on. Fresh hosts default to off (features.nix) — they opt in
  # with `hardware.vader3-pro.enable = true;` plus their own MAC.
  hardware.vader3-pro.enable = true;

  # English ngram data is already on disk (15G, /var/lib/languagetool/ngrams/en)
  # so this runs as a skip-if-present no-op; it only matters if the dir is
  # ever wiped. See modules/preflight.nix.
  my.preflight.languagetoolNgrams = true;
}
