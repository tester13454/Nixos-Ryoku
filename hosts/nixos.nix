# Operator machine (user "mst", hostname "Dramatis"; flake attrs `nixos` and
# `Dramatis` both resolve to this host — see flake.nix).
# Shared defaults live in configuration.nix; only machine-specific
# identity lives here so new hosts can be added without touching it.
{ config, ... }:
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

  # Epic's Linux EAC service binary, copied out of a launch (the game extracts
  # it to $TMPDIR; see docs/FORTNITE-LINUX.md step 2). Declaring the socket,
  # service and paths here means EAC finds the service already installed
  # instead of failing with "service installation failed with 13".
  my.fortnite.eacSetupBinary = "/home/mst/eac/EasyAntiCheat_EOS_Setup";

  # Build resources. One derivation at a time, seven compiler threads inside it
  # (this machine has 12 CPUs and ~15 GiB, and the rule the installer writes is
  # one thread per ~2 GiB of RAM). More builds at once is what runs a
  # 15 GiB box out of RAM — NixOS' own default would start 12 builds × 12
  # compilers here. Delete the block to take modules/build-limits.nix' 1 × 2.
  nix.settings = {
    max-jobs = 1;
    cores = 7;
  };

  # amd_pstate reports a 2.385 GHz floor in scaling_min_freq on this APU (the
  # CPPC lowest non-linear point), while the hardware minimum is 421 MHz. The
  # value is not set anywhere in this repository (no scaling_min_freq, no
  # governor override), and it is identical across all 12 policies, so it comes
  # from power-profiles-daemon re-applying the curve on its amd_pstate driver.
  # The effect is that no core ever drops below 2.4 GHz, so an otherwise idle
  # desktop still burns boost-range voltage and sits in the mid 60s C. This
  # lowers the floor to the hardware minimum once PPD is up and again whenever
  # PPD restarts (partOf). scaling_max_freq is left alone, so single-core boost
  # and all-core clocks are unchanged; only the idle end of the range moves.
  systemd.services.amd-pstate-min-freq = {
    description = "Allow the CPU to idle at its hardware minimum frequency";
    wantedBy = [ "multi-user.target" ];
    after = [ "power-profiles-daemon.service" ];
    partOf = [ "power-profiles-daemon.service" ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    script = ''
      min=$(cat /sys/devices/system/cpu/cpufreq/policy0/cpuinfo_min_freq)
      for f in /sys/devices/system/cpu/cpufreq/policy*/scaling_min_freq; do
        echo "$min" > "$f"
      done
    '';
  };

  # Pull the Saluki 27B GGUF (~7.9 GB) and register it with Ollama as the
  # repair agent's main local model. Runs only when my.features.aiRepair
  # is on (see modules/preflight.nix + modules/ai-repair.nix).
  # TEMP: the Saluki 27B GGUF preflight is disabled — its /var/lib/ollama
  # state directory is still owned by the uid the service had while
  # DynamicUser= was enabled, so the download finishes but the Modelfile
  # write fails with EACCES and the unit (and therefore every switch)
  # ends in status 4. Re-enable once the ollama state directory ownership
  # is repaired. The GGUF itself is already on disk.
  my.preflight.salukiModel = false;

  # Feature selection is per-host (option defaults are all off; wiring in
  # modules/features.nix). This is the full operator profile:
  my.features = {
    dramatis = false; # platform stack off while not in use
    supportAi = true; # support model + Funnel gateway, independent of dramatis
    inference = false;
    breezeTts = false;
    gaming = true;
    steam = true;
    obs = true;
    moonlightSunshine = true;
    spellChecker = true;
    wallpaperEngine = true;
    # This machine owns the Vader 3 Pro (MAC default in modules/vader3-pro.nix
    # — override `hardware.vader3-pro.mac` if the controller changes).
    vader3Pro = true;
    bedrock = true;
    # The Epic Games Store launcher (Epic's native Linux Preview build) and
    # the Fortnite / Easy Anti-Cheat Linux v2 mode: a separate boot entry on
    # the prebuilt, CachyOS-signed linux-cachyos-eac kernel. The daily system
    # and Limine are unchanged. Boot it with `sudo cachyos-eac-boot-once`.
    # See docs/FORTNITE-LINUX.md for the Secure Boot runbook.
    epicGamesLauncher = true;
    fortniteReady = true;
    waydroid = true;
    genymotion = true;
    blissos = true;
    cobalt = true;
    # WinBoat: Windows apps in a containerised VM (Docker + KVM). Windows
    # itself is installed from WinBoat's first-run wizard.
    winboat = true;
    flatpak = true;
    appImage = true;
    cloudflareWarp = true;
    spectrumBypass = false;
    tiktok = true;
    studyos = false;
    nixified = true;
    # Off: the FightPlanner AppImage is not currently in ~/Downloads/aria2.
    # Flip to true when it is back (home.nix pins the version).
    fightplanner = false;
    # TT-Offline downloader CLI (`tt`) — source ships in pkgs/tt-offline/app.
    ttOffline = true;
    # AI-assisted update repair: failure-log capture, shadow-worktree agent,
    # verified harness, human-gated switch. Models come from the local Ollama
    # daemon.
    aiRepair = false;
    # 9Router: one loopback endpoint for subscription/CLI providers
    # (Antigravity, Claude Code, Codex, Copilot), free tiers and API keys.
    # Dashboard on 127.0.0.1:20128; connect providers in the UI after the
    # first switch (see docs/AI-ROUTER.md).
    aiRouter = true;
    # FreeLLMAPI: a second loopback gateway, this one over free-tier
    # providers (Groq, Cerebras, Gemini, OpenRouter, NVIDIA, …) with
    # routing, failover and per-key quota tracking. Dashboard on
    # 127.0.0.1:3001; add provider keys after the first switch
    # (see docs/FREELLMAPI.md).
    freellmapi = true;
    # delta-local — the local truth-first browser study assistant. Its brain
    # (the local model) talks to the local Ollama daemon; the extension
    # itself is vendored in pkgs/delta-local and synced by
    # pkgs/delta-local/sync.sh.
    deltaLocal = true;
    # The delta-local solver: a loopback SymPy user service computing exact
    # answers for unreleased problems (tier 2), verified against the
    # platform's own released answers by a per-skill trust flywheel.
    deltaLocalSolver = true;
    # VRAM-aware model management: ai-vram CLI + automatic LRU eviction when the card is full.
    aiVram = true;
    # needle_shell: offline NL->CLI (lighter than opencode repair agent).
    needleShell = true;
    # Off: the Rust + iced build is a long pole in every rebuild. Re-enable
    # when the alarm clock is needed again.
    alarmClock = false;
    # omphoria: desktop chat client over the omp harness (live token/tool
    # streaming; interactive sibling of the headless repair agent).
    omphoria = false;
    # Strata: HIP-backend inference engine, built from source (docs/AMD_HIP.md).
    strata = false;
    # REA reverse-engineering stack: rea-agents MCP + Ghidra/JDK 21 +
    # Rea Studio (loopback web UI, desktop entry) using the local model
    # endpoint and opencode.
    rea = false;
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

  # Persistent terminal hub: server-side tmux + sshd so terminal work survives
  # closed windows and device switches (docs/PERSISTENT-SHELL.md).
  my.persistentShell.enable = true;

  # delta-local's brain is BUNDLED into the solver: no separate inference
  # stack (my.features.inference stays off). On its first model request the
  # solver spawns llama-server with this GGUF and serves /proxy/ollama*
  # itself; the extension reaches it through the loopback solver, and the
  # model can call the solver's exact SymPy engine back through math_solve.
  # The user service reads $HOME read-only, so the GGUF can live there.
  my.deltaLocal.solver.brain = {
    enable = true;
    # Resolved from the host identity, so the path follows the home directory
    # instead of naming this machine's user.
    model = "${config.ryoku.host.homeDirectory}/AI/models/saluki/Underdog-Saluki-27B-1.0-IQ2-mix.gguf";
  };

  my.spectrumBypass.warpKeepAlive = false;

  # English ngram data is already on disk (15G, /var/lib/languagetool/ngrams/en)
  # so this runs as a skip-if-present no-op; it only matters if the dir is
  # ever wiped. See modules/preflight.nix.
  my.preflight.languagetoolNgrams = true;

  # Skip-if-present headless `waydroid init`: guarantees the Android
  # system/vendor images exist (container usable on a fresh install)
  # without a manual init. No-op whenever /var/lib/waydroid/images is
  # already populated.
  my.preflight.waydroidImages = true;

  # Breeze TTS 2 checkpoint provisioning (modules/preflight.nix) — only
  # downloads when my.features.breezeTts is on (it is off: it kept the
  # inference python pinned in VRAM and pushed saluki off the GPU).
  my.preflight.breezeTtsModels = false;

  # TEMP: inference sidecars off — pkgs.llama-cpp-050 and
  # pkgs.llama-cpp-decision are multi-hour local C++ compiles and were the
  # long pole of every build. This one switch drops both from the closure
  # (every sidecar unit, including decision/classify, is gated on
  # myInference.sidecar.enable — modules/inference.nix:799-816), and the
  # platform degrades to its heuristic profiler by design
  # (modules/platform.nix:1053-1056). Delete this line to restore the
  # sidecar fleet (features.nix defaults it on with dramatis).
  myInference.sidecar.enable = false;

  # Distributed llama.cpp. llama-server runs here and offloads the whole
  # model to the second machine's GPU over the LAN (RPC, port 47613)
  # whenever that machine answers on that port. The local card is not used
  # at all in that mode (remoteOnly = true); the process here is only the
  # RPC client and the HTTP front door. See modules/llama-rpc.nix.
  #
  # The build is the upstream prebuilt release (pkgs/llama-cpp-rpc), not a
  # local C++ compile. Its RPC protocol is 8.0.1: the peer's
  # ggml-rpc-server must come from the same b12110 release.
  # Enabled by my.features.supportAi, not by my.features.dramatis.
  myLlamaRpc = {
    rpcHost = "192.168.1.108";
    rpcPort = 47613;
    port = 38417;
    # The model server listens on the loopback only -- the front door is what
    # faces the LAN -- so this does not have to be the public port + 1 (the
    # module default). It must NOT be 38418: the E-Comerence/VANTAGE stack
    # owns that. windows-model-tunnel.service runs
    # `ssh -L 127.0.0.1:38418:127.0.0.1:38418 win-pc` (enabled at login) and
    # model-gateway.service fronts it on 127.0.0.1:8010, so with the module
    # default llama-server died on every start with
    #   E srv start: couldn't bind HTTP server socket, hostname: 127.0.0.1, port: 38418
    # and restart-looped every 5s. Worse, it failed quietly: the front door
    # proxied the public port into that tunnel, so requests were answered by
    # the Windows llama-server (model path C:\AI\...) instead of by the RPC
    # client here, which looked like a working RPC setup. Verified free
    # (nothing else listens in 38400-38599 except 38417/38418).
    modelPort = 38419;
    # LiquidAI LFM3 1.7B, Q8_0 (~1.8GB). Small enough that the whole model
    # and its KV cache fit on the peer's 10GB card, which is why it is not
    # layer-split across both machines any more.
    model = "/var/lib/llama-rpc/LFM3-1.7B-Q8_0.gguf";
    modelUrl = "https://huggingface.co/LiquidAI/LFM3-1.7B-GGUF/resolve/main/LFM3-1.7B-Q8_0.gguf";
    # Backwards compatibility for an un-upgraded Windows peer (RPC protocol
    # 7.0.0) is a switch, not a negotiation: set rpcProtocol = "7" to use
    # pkgs/llama-cpp-rpc-legacy (b11429 / v0.6.0). That build predates LFM3
    # support, so the model has to change too, e.g.:
    #   rpcProtocol = "7";
    #   model = "/var/lib/llama-rpc/Qwen3-1.7B-Q8_0.gguf";
    #   modelUrl = "https://huggingface.co/Qwen/Qwen3-1.7B-GGUF/resolve/main/Qwen3-1.7B-Q8_0.gguf";
    # The clean fix is to upgrade the Windows ggml-rpc-server with
    # scripts/win-pc-upgrade-llama-rpc.ps1 and leave rpcProtocol at "8".
    # All layers off the local machine: --device RPC0 restricts llama.cpp
    # to the peer's GPU, so nothing is placed on this card.
    gpuLayers = "99";
    remoteOnly = true;
    # LFM3 ships its chat template in the GGUF; --jinja makes the server
    # apply it instead of the built-in default.
    extraFlags = [ "--jinja" ];
    # The API and web UI are served on the LAN, not to the whole world.
    openFirewall = true;
    # Current kernel names the wifi interface wlan0 (verified with
    # `ip -brief addr`); the old wlp8s0 name no longer exists.
    firewallInterface = "wlan0";
  };

  # my.features.supportAi owns the llama-rpc server and its authenticated
  # Tailscale Funnel gateway. The storefront (my.features.dramatis) stays off.

  # The RPC peer, so the address is readable in logs and the config.
  networking.hosts = {
    "192.168.1.108" = [ "win-pc" ];
  };

  # What `nixified switch/update` rebuilds by default (NIXIFIED_FLAKE).
  # parts/hosts.nix defaults it to the host file name ("nixos") even when
  # this machine is built through the `Dramatis` alias; name another attr
  # here (e.g. "Dramatis") if that is what you want to type.
  programs.nixified.flakeAttr = "nixos";
}
