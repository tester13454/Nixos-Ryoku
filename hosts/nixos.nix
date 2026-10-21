# Operator machine (user "mst", hostname "Dramatis"; flake attrs `nixos` and
# `Dramatis` both resolve to this host — see flake.nix).
# Shared defaults live in configuration.nix; only machine-specific
# identity lives here so new hosts can be added without touching it.
{
  imports = [ ./nixos-hardware.nix ];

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

  # Feature selection is per-host (option defaults are all off; wiring in
  # modules/features.nix). This is the full operator profile:
  my.features = {
    dramatis = false; # platform stack off while not in use
    inference = false;
    gaming = true;
    steam = true;
    obs = true;
    moonlightSunshine = true;
    languagetool = true;
    wallpaperEngine = true;
    # This machine owns the Vader 3 Pro (MAC default in modules/vader3-pro.nix
    # — override `hardware.vader3-pro.mac` if the controller changes).
    vader3Pro = true;
    bedrock = true;
    waydroid = true;
    genymotion = true;
    cobalt = true;
    flatpak = true;
    appImage = true;
    cloudflareWarp = true;
    tiktok = true;
    studyos = false;
    nixified = true;
    # Off: the FightPlanner AppImage is not currently in ~/Downloads/aria2.
    # Flip to true when it is back (home.nix pins the version).
    fightplanner = false;
    # TT-Offline downloader CLI (`tt`) — source ships in pkgs/tt-offline/app.
    ttOffline = true;
    # AI-assisted update repair: failure-log capture, shadow-worktree agent,
    # verified harness, human-gated switch. OmniRoute = provider layer.
    aiRepair = true;
    aiRepairOmniroute = true;
    # Guardian: child accounts with their own homes, screen-time limits, a
    # curfew, usage accounting and the owner dashboard. Off = nothing is
    # created. Add children like this:
    #   my.guardian.children.kid = {
    #     uid = 1500;
    #     initialHashedPassword = "…";   # scripts/guardian-setup.sh prints one
    #     dailyLimit = "2h";
    #     # curfew = { from = "21:30"; to = "07:00"; };
    #     # appBudgets = { steam = "1h"; };
    #   };
    guardian = true;
  };

  # English ngram data is already on disk (15G, /var/lib/languagetool/ngrams/en)
  # so this runs as a skip-if-present no-op; it only matters if the dir is
  # ever wiped. See modules/preflight.nix.
  my.preflight.languagetoolNgrams = true;

  # Distributed llama.cpp. llama-server runs here and offloads layers to the
  # second machine's GPU over the LAN (RPC, port 47613) whenever that
  # machine answers on that port; otherwise it runs local-only. See
  # modules/llama-rpc.nix for why the launcher has to decide this at startup.
  myLlamaRpc = {
    enable = true;
    rpcHost = "192.168.1.108";
    rpcPort = 47613;
    port = 38417;
    # The API and web UI are served on the LAN, not to the whole world.
    openFirewall = true;
    firewallInterface = "wlp8s0";
  };

  # The RPC peer, so the address is readable in logs and the config.
  networking.hosts = {
    "192.168.1.108" = [ "win-pc" ];
  };

  # programs.nixified.flakeAttr is derived from the flake attr name by
  # parts/hosts.nix — no longer set here.
}
