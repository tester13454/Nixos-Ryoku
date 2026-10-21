{
  config,
  lib,
  ...
}: let
  cfg = config.my.features;
in {
  options.my.features = {
    dramatis = lib.mkEnableOption "the Dramatis web stack: platform, web client, Anubis, Linkvertise, model stack, age sidecars, and remote access";
    inference = lib.mkEnableOption "local inference without Dramatis";
    gaming = lib.mkEnableOption "GameMode/GameScope and gaming tooling";
    steam = lib.mkEnableOption "Steam";
    obs = lib.mkEnableOption "OBS Studio";
    moonlightSunshine = lib.mkEnableOption "Sunshine streaming host and Moonlight client";
    spellChecker = lib.mkEnableOption "the spell checker stack: the LanguageTool grammar engine (with n-gram data) and the Lexicon desktop assistant that fronts it";
    wallpaperEngine = lib.mkEnableOption "Wallpaper Engine scene support";
    vader3Pro = lib.mkEnableOption "the Flydigi Vader 3 Pro controller fix";
    bedrock = lib.mkEnableOption "the Minecraft Bedrock launcher";
    waydroid = lib.mkEnableOption "Waydroid and its extras";
    genymotion = lib.mkEnableOption "Genymotion on the VirtualBox host backend";
    cobalt = lib.mkEnableOption "the Cobalt media backend container";
    flatpak = lib.mkEnableOption "Flatpak and the declarative app installer";
    appImage = lib.mkEnableOption "AppImage support";
    cloudflareWarp = lib.mkEnableOption "Cloudflare WARP";
    tiktok = lib.mkEnableOption "the TikTok desktop app";
    studyos = lib.mkEnableOption "the StudyOS user service";
    nixified = lib.mkEnableOption "the nixified update/rebuild helper";
    fightplanner = lib.mkEnableOption "the FightPlanner desktop entry (requires the AppImage in ~/Downloads/aria2 — see home.nix)";
    guardian = lib.mkEnableOption "the guardian: child accounts with their own homes, screen-time limits, a curfew, usage accounting and the owner dashboard (loopback web + CLI). Off = nothing is created; the per-child policy is declared per host";
    ttOffline = lib.mkEnableOption "the TT-Offline downloader CLI (tt): TikTok FYP scraping + yt-dlp/Cobalt video + Spotify/YouTube music, with its dev python env and CLI media toolchain (source ships in pkgs/tt-offline/app)";
    aiRepair = lib.mkEnableOption "the AI-assisted update repair stack: failure-log capture on nixified update/switch, the nix-repair orchestrator (shadow worktree + verification harness), and the opencode agent. Root exists only at the final human-approved switch";
    aiRepairOmniroute = lib.mkEnableOption "the OmniRoute model-router gateway (loopback podman container) as the repair agent's provider layer; upstream provider keys come from /etc/secrets/omniroute.env";
  };

  config = {
    myPlatform.enable = lib.mkDefault cfg.dramatis;
    myDramatisWeb.enable = lib.mkDefault cfg.dramatis;
    myPlatform.anubis.enable = lib.mkDefault cfg.dramatis;
    myPlatform.linkvertise.enable = lib.mkDefault cfg.dramatis;
    myPlatform.training = lib.mkDefault { enable = cfg.dramatis; };
    myPlatform.ageServe.enable = lib.mkDefault cfg.dramatis;
    myPlatform.ageVision.enable = lib.mkDefault cfg.dramatis;
    myRemoteAccess.enable = lib.mkDefault cfg.dramatis;

    myInference.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.sidecar.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.sidecar.decision.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.sidecar.classify.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.loadDetect.enable = lib.mkDefault (cfg.inference || cfg.dramatis);

    programs.steam.enable = lib.mkDefault (cfg.steam || cfg.gaming);
    programs.nixified.enable = lib.mkDefault cfg.nixified;
    programs.wallpaper-engine.enable = lib.mkDefault cfg.wallpaperEngine;
    programs.bedrock-on-linux.enable = lib.mkDefault cfg.bedrock;
    hardware.vader3-pro.enable = lib.mkDefault cfg.vader3Pro;
    my.guardian.enable = lib.mkDefault cfg.guardian;
  };
}
