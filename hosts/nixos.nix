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
    inference = false;
    breezeTts = false;
    gaming = true;
    steam = true;
    obs = true;
    moonlightSunshine = true;
    spellChecker = false;
    wallpaperEngine = true;
    # This machine owns the Vader 3 Pro (MAC default in modules/vader3-pro.nix
    # — override `hardware.vader3-pro.mac` if the controller changes).
    vader3Pro = true;
    bedrock = true;
    # The Epic Games Store launcher (Epic's native Linux Preview build) and
    # the Easy Anti-Cheat Linux v2 readiness profile. The readiness profile
    # only adds a separate protected-game boot entry; the daily system is
    # unchanged. See docs/FORTNITE-LINUX.md.
    epicGamesLauncher = true;
    fortniteReady = true;
    waydroid = true;
    genymotion = true;
    blissos = true;    cobalt = true;
    flatpak = true;
    appImage = true;
    cloudflareWarp = false;
    spectrumBypass = true;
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
    # delta-local — the local truth-first browser study assistant. Its brain
    # (the local model) talks to the OmniRoute gateway above; the extension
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
    # omphoria: desktop chat client over the omp harness (live token/tool
    # streaming; interactive sibling of the headless repair agent).
    omphoria = true;
    # Strata: HIP-backend inference engine, built from source (docs/AMD_HIP.md).
    strata = true;
    # REA reverse-engineering stack: rea-agents MCP + Ghidra/JDK 21 +
    # Rea Studio (loopback web UI, desktop entry) using OmniRoute/opencode.
    rea = true;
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

  # Distributed llama.cpp. llama-server runs here and offloads layers to the
  # second machine's GPU over the LAN (RPC, port 47613) whenever that
  # machine answers on that port; otherwise it runs local-only. See
  # modules/llama-rpc.nix for why the launcher has to decide this at startup.
  #
  # TEMP: disabled — pkgs.llama-cpp-rpc (Vulkan+RPC) is a multi-hour C++
  # compile and the long pole of every build. Flip back to true when the
  # distributed model server is needed again (nothing else depends on it).
  myLlamaRpc = {
    enable = false;
    rpcHost = "192.168.1.108";
    rpcPort = 47613;
    port = 38417;
    # Ornith 1.5 35B-A3B, Q4_K_M: 20.4GB of weights, which fits on neither
    # card alone (16GB local, 10GB on the peer), so it runs split across the
    # two machines. Unsloth publishes no GGUF for the 1.5 35B, so bartowski's
    # imatrix-calibrated build is the mirror used.
    model = "/var/lib/llama-rpc/Ornith-1.5-35B-A3B-Q4_K_M.gguf";
    modelUrl = "https://huggingface.co/bartowski/Ornith-1.5-35B-A3B-GGUF/resolve/main/Ornith-1.5-35B-A3B-Q4_K_M.gguf";
    # "auto" lets llama.cpp fit the model to the memory that is actually
    # free on both cards, instead of being told to offload everything and
    # hoping. The fit fills the remote device first, so the peer gets the
    # larger share of the two -- as far as its 10GB of VRAM allows.
    gpuLayers = "auto";
    # Free VRAM to leave on each device, in the order llama.cpp enumerates
    # them: the remote GPU first, then the remote CPU (only present once
    # the peer exposes its RAM over RPC), then the local card. The local
    # card keeps the largest margin because it is shared with the other
    # models on this machine.
    extraFlags = [ "--fit-target" "512,1024,1024" ];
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
