{
  config,
  lib,
  ...
}: let
  cfg = config.my.features;
in {
  options.my.features = {
    dramatis = lib.mkEnableOption "the Dramatis web stack: platform, web client, Anubis, Linkvertise, model stack, age sidecars, and remote access";
    supportAi = lib.mkEnableOption "the self-hosted support AI: the llama-rpc model server and its authenticated Tailscale Funnel gateway, independent of the Dramatis storefront";
    inference = lib.mkEnableOption "local inference without Dramatis";
    breezeTts = lib.mkEnableOption "the Breeze TTS 2 text-to-speech stack (BreezeBlue open-weight TTS: voice design / voice clone / voice direction) served locally from the operator's weights and the official inference runtime";
    gaming = lib.mkEnableOption "GameMode/GameScope and gaming tooling";
    steam = lib.mkEnableOption "Steam";
    obs = lib.mkEnableOption "OBS Studio";
    moonlightSunshine = lib.mkEnableOption "Sunshine streaming host and Moonlight client";
    spellChecker = lib.mkEnableOption "the spell checker stack: the LanguageTool grammar engine (with n-gram data) and the Lexicon desktop assistant that fronts it";
    wallpaperEngine = lib.mkEnableOption "Wallpaper Engine scene support";
    vader3Pro = lib.mkEnableOption "the Flydigi Vader 3 Pro controller fix";
    bedrock = lib.mkEnableOption "the Minecraft Bedrock launcher";
    epicGamesLauncher = lib.mkEnableOption "the Epic Games Store launcher (Epic's native Linux Preview build)";
    fortniteReady = lib.mkEnableOption "Fortnite / Easy Anti-Cheat Linux v2: a separate boot entry running the prebuilt, CachyOS-signed linux-cachyos-eac kernel (plus the readiness checker and boot-chain helpers), so protected games can start under Secure Boot";
    waydroid = lib.mkEnableOption "Waydroid and its extras";
    genymotion = lib.mkEnableOption "Genymotion on the VirtualBox host backend";
    blissos = lib.mkEnableOption "BlissOS (Android-x86) VM on KVM with USB webcam passthrough";
    cobalt = lib.mkEnableOption "the Cobalt media backend container";
    winboat = lib.mkEnableOption "WinBoat: Windows apps in a containerised KVM VM, integrated into the desktop with FreeRDP RemoteApps";
    flatpak = lib.mkEnableOption "Flatpak and the declarative app installer";
    appImage = lib.mkEnableOption "AppImage support";
    cloudflareWarp = lib.mkEnableOption "Cloudflare WARP";
    spectrumBypass = lib.mkEnableOption "the Spectrum pause-schedule evader: Wi-Fi MAC rotation watchdog, pinned/spoofed MAC fallback and Cloudflare WARP keep-alive";
    tiktok = lib.mkEnableOption "the TikTok desktop app";
    studyos = lib.mkEnableOption "the StudyOS user service";
    nixified = lib.mkEnableOption "the nixified update/rebuild helper";
    fightplanner = lib.mkEnableOption "the FightPlanner desktop entry (requires the AppImage in ~/Downloads/aria2 — see home.nix)";
    guardian = lib.mkEnableOption "the guardian: child accounts with their own homes, screen-time limits, a curfew, usage accounting and the owner dashboard (loopback web + CLI). Off = nothing is created; the per-child policy is declared per host";
    ttOffline = lib.mkEnableOption "the TT-Offline downloader CLI (tt): TikTok FYP scraping + yt-dlp/Cobalt video + Spotify/YouTube music, with its dev python env and CLI media toolchain (source ships in pkgs/tt-offline/app)";
    aiRepair = lib.mkEnableOption "the AI-assisted update repair stack: failure-log capture on nixified update/switch, the nix-repair orchestrator (shadow worktree + verification harness), and the opencode agent. Root exists only at the final human-approved switch";
    aiRouter = lib.mkEnableOption "the local AI gateway (9Router): one OpenAI-compatible loopback endpoint over subscription/CLI providers (Antigravity, Claude Code, Codex, Copilot, Gemini CLI), free tiers, and API-key providers";
    freellmapi = lib.mkEnableOption "FreeLLMAPI: one OpenAI-compatible loopback endpoint over the free tiers of ~87 LLM providers (smart routing, automatic failover, per-key quota tracking, encrypted keys)";
    rea = lib.mkEnableOption "the REA reverse-engineering stack: rea-agents MCP, Ghidra + JDK 21, and the Rea Studio local web UI (local model endpoint + opencode)";
    aegis = lib.mkEnableOption "the Aegis security watcher: a signing sensor, an append-only watcher with rule + anomaly detection, and signed checkpoints for the Dramatis host";
    deltaLocal = lib.mkEnableOption "the delta-local browser extension: a local truth-first study assistant whose correct answers are read from the platform's own payload and whose local model only labels complexity, writes wrong answers and teaches (brain defaults to the local Ollama daemon)";
    deltaLocalSolver = lib.mkEnableOption "the delta-local solver: a loopback-only SymPy user service that computes exact answers (fractions, complex numbers, equations, systems, radicals — no model, no network) for problems the platform has not released yet, with a per-skill trust flywheel that verifies every answer against the platform once it releases its own";
    aiVram = lib.mkEnableOption "VRAM-aware model management: the ai-vram CLI plus automatic LRU eviction when the card is full";
    needleShell = lib.mkEnableOption "needle_shell: offline natural-language to CLI command layer (lighter than the opencode repair agent)";
    alarmClock = lib.mkEnableOption "the Loud Alarm Clock (Rust + iced): daemon + GUI, replaces loud-alarm.sh";
    omphoria = lib.mkEnableOption "omphoria: the desktop chat client over the omp agent harness (live token/tool streaming, local ollama models)";
    strata = lib.mkEnableOption "Strata: the Strata inference engine (HIP backend for AMD Radeon) built from source per docs/AMD_HIP.md";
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

    # Support AI is its own stack: the model server and its public gateway do
    # not require the storefront, Anubis, Linkvertise or the Dramatis web client.
    myLlamaRpc.enable = lib.mkDefault cfg.supportAi;
    myRemoteAccess.modelGateway.enable = lib.mkDefault cfg.supportAi;

    myInference.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.sidecar.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.sidecar.decision.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.sidecar.classify.enable = lib.mkDefault (cfg.inference || cfg.dramatis);
    myInference.loadDetect.enable = lib.mkDefault (cfg.inference || cfg.dramatis);

    my.breezeTts.enable = lib.mkDefault cfg.breezeTts;

    programs.steam.enable = lib.mkDefault (cfg.steam || cfg.gaming);
    programs.nixified.enable = lib.mkDefault cfg.nixified;
    programs.wallpaper-engine.enable = lib.mkDefault cfg.wallpaperEngine;
    programs.bedrock-on-linux.enable = lib.mkDefault cfg.bedrock;
    programs.epic-games-launcher.enable = lib.mkDefault cfg.epicGamesLauncher;
    # The AppImage in the store cannot self-update, so follow Epic's CDN on a
    # timer (bump + rebuild + sign + commit) instead of by hand.
    programs.epic-games-launcher.autoUpdate.enable = lib.mkDefault cfg.epicGamesLauncher;
    hardware.vader3-pro.enable = lib.mkDefault cfg.vader3Pro;
    my.guardian.enable = lib.mkDefault cfg.guardian;
    my.deltaLocal.enable = lib.mkDefault cfg.deltaLocal;
    my.deltaLocal.solver.enable = lib.mkDefault cfg.deltaLocalSolver;

    my.aiVram.enable = lib.mkDefault cfg.aiVram;

    my.needleShell.enable = lib.mkDefault cfg.needleShell;

    my.freellmapi.enable = lib.mkDefault cfg.freellmapi;

    my.alarmClock.enable = lib.mkDefault cfg.alarmClock;

    my.spectrumBypass.enable = lib.mkDefault cfg.spectrumBypass;

    myAegis.enable = lib.mkDefault (cfg.aegis || cfg.dramatis);
    myAegis.sensor.enable = lib.mkDefault (cfg.aegis || cfg.dramatis);
    myAegis.watcher.enable = lib.mkDefault (cfg.aegis || cfg.dramatis);
    # The platform's security_audit table is the actor-aware source; the
    # read-only role is created by aegis-db-init.
    myAegis.postgres.enable = lib.mkDefault (cfg.aegis || cfg.dramatis);
    # Discord is the off-host witness. With no webhook installed it is a no-op.
    myAegis.alerts.discord.enable = lib.mkDefault (cfg.aegis || cfg.dramatis);
  };
}
