# ~/nixos/modules/platform.nix — AI Character Platform backend (proprietary).
#
# Runs the Go service from ~/platform against a local Postgres, wired to the
# existing Ollama instance for inference. External vendors (ads, payments,
# geo-IP) run through mock adapters during development; the seam lives in
# ~/platform/internal/adapters.
#
# Architecture: the backend is fully proprietary and the first-party web app is
# talks to it over the OpenAI-compatible endpoint /v1/chat/completions, so all
# usage gating, coins and memory stay server-side and no platform logic is
# published. Tailscale is dev-only; a public launch puts TLS in front of
# this service rather than exposing the raw port.
#
# After rebuild:
#   systemctl status platform postgresql
#   curl -s localhost:8088/healthz
#   journalctl -u platform -f
{ config, lib, pkgs, ... }:

let
  cfg = config.myPlatform;

  # The signed-release installer comes from the repository overlay. A
  # redistributed configuration that imports only modules/ without the
  # overlay gets a clear message instead of a missing-attribute error.
  charplatformServer = pkgs.charplatform-server or null;

  platformPkg =
    if cfg.package != null then cfg.package
    else if cfg.usePrivateSource then cfg.sourcePackage
    else if charplatformServer == null then
      throw "pkgs.charplatform-server is missing: import this repository's flake overlay (flake.nix) or set myPlatform.package."
    else charplatformServer.override {
      inherit (cfg.release) version url hash signatureUrl signatureHash publicKey;
    };

  dbName = "platform";
  dbUser = "platform";
  # The training store (WS13 §4) is a *separate database*, not a schema on the
  # account one. The plan asks for no join keys to the account database, and that
  # is only enforceable if the two are not reachable from each other: a schema in
  # the same database shares its connections, its backup and its roles, so any
  # query that can read a training row can reach the join that re-identifies it.
  #
  # Provisioning is not done here. Capture is off by default, and creating a
  # database nobody writes to is speculative -- it also needs its own role and a
  # revocation of that role's access to the account database, which is
  # activation-time work rather than something to leave half-done.
  trainingDbName = "platform_training";
  trainingDbUser = "platform_training";
  # The anti-abuse device store. Same isolation rationale as training: a
  # separate database and role so fingerprint reads can never reach the
  # join that identifies an account. Unlike training, this one is always
  # provisioned: attestation and strike enforcement query it on hot paths
  # and must not depend on an operator remembering to create it.
  devicesDbName = "platform_devices";
  devicesDbUser = "platform_devices";
  # The human-review copy store. Same isolation rationale as devices: a
  # separate database and role so snapshot reads can never reach the join
  # that identifies an account. Always provisioned like devices: every
  # automated suspension writes a receipt, and a missing drawer must be a
  # deployment choice, not an accident.
  reviewDbName = "platform_review";
  reviewDbUser = "platform_review";
  port = 8088;

  # Memory worker runtime: psycopg3 + httpx, nothing else. The script is
  # wrapped rather than installed as a package so the source stays readable.
  memoryPython = pkgs.python3.withPackages (ps: [
    ps.psycopg
    ps.httpx
  ]);
  # The worker and its relation module must land in the SAME store directory
  # under their plain names: worker.py does `from relations import ...`, and
  # sys.path[0] is the script's own directory. Interpolating worker.py alone
  # would copy it in as <hash>-worker.py and leave relations.py behind, so the
  # import would fail at runtime.
  memoryWorkerFiles = pkgs.runCommand "memory-worker-files" { } ''
    mkdir -p $out
    cp ${../memory-worker/worker.py} $out/worker.py
    cp ${../memory-worker/relations.py} $out/relations.py
  '';

  memoryWorker = pkgs.writeShellScript "memory-worker" ''
    exec ${memoryPython}/bin/python3 ${memoryWorkerFiles}/worker.py "$@"
  '';

  memoryWorkerPkg =
    if cfg.memoryWorker.package != null then cfg.memoryWorker.package
    else if cfg.usePrivateSource then memoryWorker
    else "${platformPkg}/bin/platform-memory-worker";
in
{
  options.myPlatform = {
    enable = lib.mkEnableOption "AI Character Platform backend (Go + Postgres + Ollama)";

    package = lib.mkOption {
      type = lib.types.nullOr lib.types.package;
      default = null;
      description = ''
        Explicit backend package override. Intended for testing a locally
        staged release candidate without changing the configured release.
      '';
    };

    usePrivateSource = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Build the backend from private source instead of using the signed
        binary release. Only operators with private source access may enable
        this. Redistributed configurations must leave it disabled.
      '';
    };

    sourcePackage = lib.mkOption {
      type = lib.types.nullOr lib.types.package;
      default = pkgs.charplatform-server-dev;
      description = ''
        Private source builder used only when usePrivateSource is enabled.
        It is never used for public/binary distribution.
      '';
    };

    release = {
      version = lib.mkOption {
        type = lib.types.str;
        default = "0.0";
        description = "Signed backend release version deployed by this configuration.";
      };

      url = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = "URL of the private signed backend release tarball.";
      };

      hash = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = "SRI hash of the backend release tarball.";
      };

      signatureUrl = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = "URL of the release tarball's minisign signature.";
      };

      signatureHash = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = "SRI hash of the release tarball's minisign signature.";
      };

      publicKey = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = ''
          Minisign public key used to authenticate the backend release.
          This is verification material, not a secret, but it must be the
          release-signing key controlled by the backend operator.
        '';
      };
    };

    bindAddress = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1";
      description = "Interface to bind. Loopback by default; a TLS proxy should front this for public use.";
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = port;
      description = "Platform API port. Loopback by default; the browser reaches it through tailscale serve.";
    };

    publicBaseUrl = lib.mkOption {
      type = lib.types.str;
      default = "https://nixos.unicorn-mixolydian.ts.net";
      description = "Public URL used in verification emails and other externally reachable links.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open the platform port in the firewall. Off by default (Tailnet only).";
    };

    tokenSecretFile = lib.mkOption {
      type = lib.types.path;
      default = "/etc/secrets/platform.env";
      description = ''
        Environment file holding PLATFORM_TOKEN_SECRET (0400 root:root).
        Auto-generated on first activation; never present in the nix store.
      '';
    };

    trainingPepperFile = lib.mkOption {
      type = lib.types.path;
      default = "/etc/secrets/platform-training-pepper";
      description = ''
        Key for the training store's rotating pseudonymous subject HMAC
        (WS13 §4). Auto-generated on first activation; never present in the nix
        store, and never overwritten, because replacing it unlinks every subject
        across the change.
      '';
    };

    training = lib.mkOption {
      type = lib.types.attrs;
      default = { enable = false; };
      description = ''
        Model-training capture (WS13). Off by default. Enabling creates a separate
        training database and turns on thumbs up/down capture for eligible free
        accounts; it never affects chat serving.
      '';
    };

    dailyTurnCap = lib.mkOption {
      type = lib.types.int;
      default = 60;
      description = "Free-tier daily soft cap in turns (WS4 §2).";
    };

    checkpointEvery = lib.mkOption {
      type = lib.types.int;
      default = 15;
      description = "Ad checkpoint interval in turns (WS4 §2).";
    };

    heavyTurnCost = lib.mkOption {
      type = lib.types.int;
      default = 2;
      description = "Coin cost of a heavy-model turn (WS4 §3.1).";
    };

    groupTurnCost = lib.mkOption {
      type = lib.types.int;
      default = 5;
      description = "Coin cost of a group-chat turn. Was hardcoded in the gate.";
    };

    checkpointRewardCoins = lib.mkOption {
      type = lib.types.int;
      default = 10;
      description = ''
        Coins granted for completing a verified ad checkpoint. Kept separate from
        the ad payout so the reward for watching stays under our control rather
        than tracking whatever a network pays this week.
      '';
    };

    checkpointRewardTurns = lib.mkOption {
      type = lib.types.int;
      default = 0;
      description = "Session-budget turns granted per completed checkpoint. 0 means coins only.";
    };

    streakBonus = lib.mkOption {
      type = lib.types.int;
      default = 5;
      description = "Coins for the daily streak claim (once per day).";
    };

    shareBonus = lib.mkOption {
      type = lib.types.int;
      default = 15;
      description = "Coins per share bonus claim.";
    };

    shareEarnLimit = lib.mkOption {
      type = lib.types.int;
      default = 3;
      description = ''
        Share claims allowed per day. Without a cap the earn endpoint was an
        unlimited mint button, since coins buy the heavy-model bypass.
      '';
    };

    adEarnLimit = lib.mkOption {
      type = lib.types.int;
      default = 3;
      description = ''
        Verified rewarded ad views allowed per day. Token single-use is not a
        rate limit: ad tokens are cheap to mint and each redeems once, so an
        uncapped ad path is a coin faucet, and coins buy the heavy-model bypass.
      '';
    };

    memoryQuotaBytes = lib.mkOption {
      type = lib.types.int;
      default = 52428800;
      description = ''
        Free stored-memory allowance per account in bytes (50MB). Past it,
        memoryOverageBlock-sized blocks cost memoryOveragePrice coins each;
        writes the balance cannot cover are deferred, never dropped.
      '';
    };

    memoryOverageBlock = lib.mkOption {
      type = lib.types.int;
      default = 52428800;
      description = ''
        Overage block size in bytes (50MB). Each started block past the
        free quota costs memoryOveragePrice coins.
      '';
    };

    memoryOveragePrice = lib.mkOption {
      type = lib.types.int;
      default = 15;
      description = ''
        Coins charged per 50MB overage block per 30-day window. 15 is
        ~one casual earning day (one share bonus or 1.5 ad watches):
        premium but reachable, and partial balances buy partial
        coverage rather than failing outright.
      '';
    };

    quietHoursVerdictFile = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/inference-load/verdict.json";
      description = ''
        Load verdict published by myInference.loadDetect. Empty disables
        load-based detection and leaves the quiet window on the flag alone.
      '';
    };

    quietHoursMaxAgeSeconds = lib.mkOption {
      type = lib.types.int;
      default = 300;
      description = ''
        How stale the load verdict may be before the quiet window closes. A
        detector that stops running must not leave the raised cap in place.
      '';
    };

    modelKeepAlive = lib.mkOption {
      type = lib.types.str;
      default = "10m";
      description = ''
        How long the model backend holds a model resident after a request.
        Unloading discards the cached prompt prefix, so a short window makes
        every turn re-pay prefill for the static card and system prompt.
      '';
    };

    importDailyLimit = lib.mkOption {
      type = lib.types.int;
      default = 50;
      description = ''
        Card imports allowed per user per day. Imports are authenticated but
        otherwise unthrottled, which is a cost, a way to fill the catalog with
        copies, and a way to pull provider APIs hard enough to get the whole
        deployment blocked. Zero disables the cap.
      '';
    };

    adEarnEnabled = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Enable watch-an-ad-to-earn. Requires a rewarded-video network that
        reports a completed view and can have it verified server-side. A display
        network (AdSense) cannot, and rewarding views of one violates the
        network's incentivised-traffic policy.
      '';
    };

    adCheckpointsEnabled = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Enable the mid-session ad checkpoint. Depends on the same completable
        rewarded format; without one it can only lock a user's input for nothing.
      '';
    };

    adsTxt = lib.mkOption {
      type = lib.types.str;
      default = "";
      description = ''
        Contents of /ads.txt. Copy the line from the AdSense dashboard verbatim;
        an incorrect seller declaration blocks monetisation. Empty means 404.
      '';
    };

    roleplaySampling = lib.mkOption {
      type = lib.types.attrs;
      default = {
        temperature = 0.9;
        topP = 0.92;
        topK = 40;
        minP = 0.05;
        repeatPenalty = 1.12;
        repeatLastN = 160;
        maxTokens = 1024;
      };
      description = ''
        Generation parameters for roleplay models. Lowering the temperature makes
        replies *less* varied, not more -- these run hot on purpose, and the
        repetition penalty is what stops a turn looping or drifting into lists.
      '';
    };

    subscriptionsEnabled = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Allow paid tier upgrades. Off by default, and refused while the payment
        adapter is mock regardless of this flag.
      '';
    };

    coinsEnabled = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Enable buying coins. Off until a real payment processor is wired up --
        the mock adapter takes no money and would hand out coins for free.
      '';
    };

    linkvertise = {
      enable = lib.mkOption { type = lib.types.bool; default = false; description = "Enable Linkvertise free coins"; };
      apiKey = lib.mkOption { type = lib.types.str; default = ""; description = "Linkvertise anti-bypass auth token from the publisher dashboard (literal fallback; prefer apiKeyFile)"; };
      apiKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        description = "File holding the Linkvertise anti-bypass auth token. Not auto-generated: paste the token from the Linkvertise dashboard.";
      };
      verifyUrl = lib.mkOption { type = lib.types.str; default = "https://publisher.linkvertise.com/api/v1/anti_bypassing"; description = "Linkvertise anti-bypass verification endpoint"; };
      callbackSecret = lib.mkOption { type = lib.types.str; default = ""; description = "HMAC secret for callback verification (literal fallback; prefer callbackSecretFile)"; };
      callbackSecretFile = lib.mkOption {
        type = lib.types.path;
        default = "/etc/secrets/platform-lv-callback-secret";
        description = ''
          HMAC secret for Linkvertise callback verification. Auto-generated on
          first activation; never present in the nix store.
        '';
      };
      baseUrl = lib.mkOption { type = lib.types.str; default = "https://link-target.net"; description = "Linkvertise link host (links live on link-target.net)"; };
      minDwellSeconds = lib.mkOption { type = lib.types.int; default = 30; description = "Minimum seconds on Linkvertise page"; };
      powBits = lib.mkOption { type = lib.types.int; default = 21; description = "Proof-of-work difficulty (leading zero bits) for the claim challenge page"; };
      powBitsFast = lib.mkOption { type = lib.types.int; default = 24; description = "PoW difficulty for instant landings (adblock instant-pass signature)"; };
      fastLandingSecs = lib.mkOption { type = lib.types.int; default = 15; description = "Start-to-landing interval below which the expensive proof applies"; };
      landDwellSeconds = lib.mkOption { type = lib.types.int; default = 20; description = "Minimum seconds between first callback landing and completion"; };
      powAttemptsMax = lib.mkOption { type = lib.types.int; default = 10; description = "Failed proof submissions allowed per session before it dies"; };
      requireHash = lib.mkOption { type = lib.types.bool; default = true; description = "Strict mode: only a verified Linkvertise anti-bypass hash credits (disables the PoW fallback). Enable only with the API token configured."; };
      sessionTTLMinutes = lib.mkOption { type = lib.types.int; default = 10; description = "Session TTL in minutes"; };
      rateLimitHour = lib.mkOption { type = lib.types.int; default = 3; description = "Max sessions per hour per user"; };
      rateLimitDay = lib.mkOption { type = lib.types.int; default = 10; description = "Max sessions per day per user"; };
      allowedCountries = lib.mkOption { type = lib.types.listOf lib.types.str; default = [ ]; description = "ISO alpha-2 allowed countries; empty = all"; };
      anubisEnabled = lib.mkOption { type = lib.types.bool; default = false; description = "Require an Anubis challenge token on session creation (off: the Anubis reverse proxy in front is the bot defense; no token issuer exists client-side)"; };
      anubisEndpoint = lib.mkOption { type = lib.types.str; default = "http://127.0.0.1:8092"; description = "Anubis internal endpoint"; };
      coinPacks = lib.mkOption {
        type = lib.types.listOf (lib.types.attrsOf lib.types.str);
        default = [
          { id = "pack_5"; coins = "5"; lvLinkId = "9959415/hIU8NBYlLqCq"; label = "Complete the link to earn 5 coins"; minAds = "1"; }
        ];
      };
    };

    authRateLimit = lib.mkOption {
      type = lib.types.int;
      default = 10;
      description = ''
        Credential requests (register/login) allowed per peer address per
        window. These run PBKDF2, so unthrottled they are a CPU-exhaustion
        vector. 0 disables limiting.
      '';
    };

    # --- Message bus (Redis jobs, RabbitMQ events) -------------------------
    # Both brokers run loopback-only; both are optional at runtime (empty
    # URLs degrade to database-only operation). They are on by default
    # because the quarantine worker's wake-up latency and the enforcement
    # audit tail are worth two small local services.
    redisUrl = lib.mkOption {
      type = lib.types.str;
      default = "redis://127.0.0.1:6380/0";
      description = "Redis URL for inspection job wake-ups. Empty disables the stream; the hourly database sweep remains the backstop.";
    };

    rabbitmqUrl = lib.mkOption {
      type = lib.types.str;
      default = "amqp://guest:guest@127.0.0.1:5672/";
      description = ''
        RabbitMQ URL for enforcement event notifications (holds, releases,
        waves, verdicts). Empty disables notifications; the database
        receipts are unaffected. The default guest credential is
        loopback-restricted by RabbitMQ itself -- never expose the broker
        past loopback with it.
      '';
    };

    # --- SMTP relay for account-address mail --------------------------------
    # Verification links and appeal-outcome notices go through an
    # operator relay. Host empty (the default) disables sending: the
    # outbox queues but never drains, and verdicts stay in-app only.
    # Password arrives via file, never the Nix store -- same pattern as
    # the Linkvertise callback secret.
    smtpHost = lib.mkOption {
      type = lib.types.str;
      default = "";
      description = "SMTP relay hostname. Empty disables outbound mail.";
    };

    smtpPort = lib.mkOption {
      type = lib.types.port;
      default = 587;
      description = "SMTP relay port (587 submission with STARTTLS, or 465 for direct TLS).";
    };

    smtpUser = lib.mkOption {
      type = lib.types.str;
      default = "";
      description = "SMTP username. Empty means no authentication.";
    };

    smtpPassFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = "File holding the SMTP password. Kept out of the Nix store.";
    };

    smtpFrom = lib.mkOption {
      type = lib.types.str;
      default = "";
      description = "Envelope sender address (must be deliverable on the relay).";
    };

    # --- TLS termination for JA3/JA4 ----------------------------------------
    # The platform terminates TLS itself by default (self-signed pair
    # generated on first activation, see platform-tls-init below), so it
    # can fingerprint ClientHellos for the quarantine worker. One port
    # serves both: TLS handshakes terminate, plaintext passes through
    # byte-identical, so loopback curl, health checks, and the tailnet
    # funnel keep working unchanged. Browsers will warn on the
    # self-signed chain until the operator installs a real certificate
    # here; fingerprints behind a terminating edge proxy describe the
    # proxy, not the client, regardless. Set either to null to serve
    # plaintext only.
    tlsCertFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = "/var/lib/platform/tls/platform.crt";
      description = "PEM certificate for native TLS termination (JA3/JA4 capture). Auto-generated self-signed on first activation.";
    };

    tlsKeyFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = "/var/lib/platform/tls/platform.key";
      description = "PEM key for native TLS termination (JA3/JA4 capture). Auto-generated with the certificate.";
    };

    # --- ASN range data for Tier-2 velocity ----------------------------------
    # Path to a CSV (cidr,asn,org,country,lat,lon,datacenter,proxy) used
    # to resolve login IPs to network identity. Null (the default)
    # disables lookups: velocity analysis abstains everywhere and
    # quarantine rows keep zero coordinates.
    geoAsnCsv = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = "ASN range CSV for quarantine Tier-2 velocity analysis.";
    };

    apiRateLimit = lib.mkOption {
      type = lib.types.int;
      default = 120;
      description = "Authenticated requests allowed per session per window. 0 disables limiting.";
    };

    enforceModelAllowlist = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = ''
        Reject models the backend does not advertise. Required for the coin
        gate to mean anything: without it a caller can name the base Ollama tag
        behind a paid alias and get identical heavy inference for free.
      '';
    };

    corsOrigins = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = ''
        Browser origins allowed to call the API (CORS). Empty by default, which
        is correct for loopback-only: curl and any server-side fetch
        send no Origin header. Add e.g. "https://<host>.ts.net" when a
        browser-side client is in use.
      '';
    };

    quietHours = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Enable the quiet-hours fair-use window (WS9). Load-based detection lands later.";
    };

    modelBackend = lib.mkOption {
      type = lib.types.str;
      default = "ollama";
      description = ''
        Model adapter: "ollama" (local), "openai" (an OpenAI-compatible endpoint
        such as a GPU box or a hosted provider), or "mock".
      '';
    };

    remoteModel = {
      url = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = ''
          Base URL of an OpenAI-compatible model server, used when
          `modelBackend` is "openai". Point this at a GPU box running
          `llama serve` or vLLM, or at a hosted provider.
        '';
      };
      apiKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        description = "File holding the API key for a hosted model server (0400 root:root).";
      };
      model = lib.mkOption {
        type = lib.types.str;
        default = "";
        description = ''
          Model id to request from the remote server. Leave empty to pass the
          caller's own choice through, which is what a self-hosted llama.cpp
          server wants.
        '';
      };
    };

    modelDefault = lib.mkOption {
      type = lib.types.str;
      default = "rp-8b";
      description = ''
        Model a chat uses until someone pins another one.

        This must be a roleplay-tuned model. A general assistant model reaches
        the same prompt and answers it like an assistant, which is the failure
        this option exists to prevent.
      '';
    };

    modelAllow = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ "rp-8b" "rp-14b" ];
      description = ''
        Models a chat may be pinned to. This is deliberately configuration and
        not whatever the backend advertises: the backend will happily serve the
        base tag behind a paid alias, so deriving the list from it would let a
        caller pick heavy inference and be billed as if they had not.

        The second entry is the one to point at a GPU box when one is available.
      '';
    };

    adminEmails = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = ''
        Bootstrap admin accounts for the reviewer portal. When no admin
        exists yet, one of these addresses may perform the first
        promotion through the portal itself; afterwards promotion is
        admin-only. Empty disables bootstrap (promote the first admin
        by direct SQL instead).
      '';
    };

    modelHeavy = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ "rp-14b" ];
      description = "Models billed as the pricier tier, and labelled as such in the picker.";
    };

    modelContextTokens = lib.mkOption {
      type = lib.types.int;
      default = 8192;
      description = ''
        Context window the prompt budget assumes when trimming a transcript.

        Undershooting costs a little history; overshooting overflows the window
        and loses the opening message, which is the one part of a transcript a
        reader notices missing.
      '';
    };

    memoryWorker = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Run the WS2 memory worker (L2 summary + L3 triples) on a timer.";
      };
      package = lib.mkOption {
        type = lib.types.nullOr lib.types.package;
        default = null;
        description = ''
          Explicit memory-worker runtime. Defaults to the compiled worker
          bundled in the signed backend release (or the private source
          wrapper when usePrivateSource is enabled).
        '';
      };
      model = lib.mkOption {
        type = lib.types.str;
        default = "memextract";
        description = ''
          Local model used for extraction: "memextract" (gemma4:e4b), defined in
          modules/inference.nix.

          This must not be the roleplay default. Extraction wants a model that
          follows a structured-output instruction exactly, and the RP slot is
          deliberately the *worst* model tested at that (it dropped occupation
          and allergy facts and emitted a time expression as an object).
          Keeping them separate also stops extraction from contending with live
          generation: with two Ollama models resident, Ollama silently offloads
          one to CPU at 52%/48%, which is slow enough to look like a hang.
        '';
      };
      triggerEvery = lib.mkOption {
        type = lib.types.int;
        # The plan asks for an extraction pass "every 30 turns", which is 60
        # messages. At the old 6 the worker ran on almost every exchange, so the
        # summariser was called far more than the content warranted and each pass
        # rewrote a summary that barely needed it. 30 new messages keeps a pass
        # worth its model call while still refreshing a summary within a
        # conversation of ordinary length.
        default = 30;
        description = "New messages in a conversation before an extraction pass runs.";
      };
      intervalMinutes = lib.mkOption {
        type = lib.types.int;
        default = 15;
        description = "How often the memory worker scans for due conversations.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = !cfg.memoryWorker.enable || memoryWorkerPkg != null;
        message = "myPlatform.memoryWorker is proprietary: enable myPlatform.usePrivateSource on a private checkout or set myPlatform.memoryWorker.package to a private worker release.";
      }
      {
        assertion =
          !cfg.enable
          || cfg.package != null
          || cfg.usePrivateSource
          || (
            cfg.release.url != ""
            && cfg.release.hash != ""
            && cfg.release.signatureUrl != ""
            && cfg.release.signatureHash != ""
            && cfg.release.publicKey != ""
          );
        message = "myPlatform backend is proprietary: enable myPlatform.usePrivateSource on a private checkout, set myPlatform.package to a staged release, or configure every myPlatform.release field.";
      }
    ];
    # --- Postgres -----------------------------------------------------------
    # The service connects as its own least-privilege role rather than the
    # superuser. ensureUsers only ALTERs an existing role, so the role is
    # created in initialScript (first startup), which runs before
    # ensureDatabases creates the database; ensureDBOwnership then assigns it.
    services.postgresql = {
      enable = true;
      initialScript = pkgs.writeText "platform-init.sql" ''
        CREATE ROLE ${dbUser} WITH LOGIN;
      '';
      ensureDatabases = [ dbName ];
      ensureUsers = [
        {
          name = dbUser;
          ensureDBOwnership = true;
        }
      ];
      # pgvector for L3 semantic recall (WS3). It backs retrieval only, never
      # contradiction detection: cosine similarity separates a contradiction
      # from a restatement at roughly chance, because a value flip is a
      # minimal edit. Supersession is deterministic (see memory-worker
      # relations.py); these vectors are for finding relevant memories.
      extensions = [ pkgs.postgresql17Packages.pgvector ];
      authentication = ''
        # Local unix socket and loopback only. The service reaches Postgres
        # over the socket, so no network password material is needed.
        local   all   all                 trust
        host    all   all   127.0.0.1/32  trust
        host    all   all   ::1/128       trust
      '';
    };

    # pgvector's control file has no `trusted = true`, so only a superuser may
    # install the extension, and dbUser is deliberately not one. This oneshot
    # runs as postgres after the cluster is up but before platform.service
    # applies migrations; the migration's CREATE EXTENSION IF NOT EXISTS then
    # short-circuits on existence and never reaches the privilege check.
    systemd.services.platform-pgvector-init = {
      description = "Install the pgvector extension as the postgres superuser";
      after = [ "postgresql.service" ];
      before = [ "platform.service" ];
      wantedBy = [ "platform.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "postgres";
        ExecStart = "${pkgs.postgresql_17}/bin/psql -d ${dbName} -tAc " +
          "\"CREATE EXTENSION IF NOT EXISTS vector;\"";
      };
    };

    # Devices database provisioning. Idempotent by construction (every
    # statement is IF NOT EXISTS / ON CONFLICT-free), so it runs on every
    # activation, including long-initialized clusters where initialScript
    # never runs again. Least privilege, mirroring the training rationale:
    # the devices role connects only to its own database, owns only its
    # own objects, and PUBLIC cannot even connect.
    systemd.services.platform-devices-init = {
      description = "Provision the anti-abuse devices database and role";
      after = [ "postgresql.service" ];
      before = [ "platform.service" ];
      wantedBy = [ "platform.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "postgres";
        ExecStart = pkgs.writeShellScript "platform-devices-init" ''
          set -euo pipefail
          PSQL="${pkgs.postgresql_17}/bin/psql -tA"
          # No dollar-quoting anywhere here: $$ would expand to the shell
          # PID. Existence checks run first as plain SELECTs (psql -c does
          # not process \gexec), keeping the unit idempotent.
          if [ -z "$($PSQL -d postgres -c "SELECT 1 FROM pg_roles WHERE rolname = '${devicesDbUser}'")" ]; then
            $PSQL -d postgres -c "CREATE ROLE ${devicesDbUser} WITH LOGIN"
          fi
          if [ -z "$($PSQL -d postgres -c "SELECT 1 FROM pg_database WHERE datname = '${devicesDbName}'")" ]; then
            $PSQL -d postgres -c "CREATE DATABASE ${devicesDbName} OWNER ${devicesDbUser}"
          fi
          $PSQL -d ${devicesDbName} -c "REVOKE ALL ON DATABASE ${devicesDbName} FROM PUBLIC"
          $PSQL -d ${devicesDbName} -c "GRANT CONNECT ON DATABASE ${devicesDbName} TO ${devicesDbUser}"
          $PSQL -d ${devicesDbName} -c "GRANT CREATE, USAGE ON SCHEMA public TO ${devicesDbUser}"
        '';
      };
    };

    systemd.services.platform-review-init = {
      description = "Provision the human-review copy database and role";
      after = [ "postgresql.service" ];
      before = [ "platform.service" ];
      wantedBy = [ "platform.service" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "postgres";
        ExecStart = pkgs.writeShellScript "platform-review-init" ''
          set -euo pipefail
          PSQL="${pkgs.postgresql_17}/bin/psql -tA"
          # No dollar-quoting anywhere here: $$ would expand to the shell
          # PID. Existence checks run first as plain SELECTs (psql -c does
          # not process \gexec), keeping the unit idempotent.
          if [ -z "$($PSQL -d postgres -c "SELECT 1 FROM pg_roles WHERE rolname = '${reviewDbUser}'")" ]; then
            $PSQL -d postgres -c "CREATE ROLE ${reviewDbUser} WITH LOGIN"
          fi
          if [ -z "$($PSQL -d postgres -c "SELECT 1 FROM pg_database WHERE datname = '${reviewDbName}'")" ]; then
            $PSQL -d postgres -c "CREATE DATABASE ${reviewDbName} OWNER ${reviewDbUser}"
          fi
          $PSQL -d ${reviewDbName} -c "REVOKE ALL ON DATABASE ${reviewDbName} FROM PUBLIC"
          $PSQL -d ${reviewDbName} -c "GRANT CONNECT ON DATABASE ${reviewDbName} TO ${reviewDbUser}"
          $PSQL -d ${reviewDbName} -c "GRANT CREATE, USAGE ON SCHEMA public TO ${reviewDbUser}"
        '';
      };
    };

    # --- Message bus services -------------------------------------------
    # Redis: inspection job wake-ups (Streams). RabbitMQ: enforcement
    # event notifications (topic exchange). Both loopback-only; both
    # optional at runtime (the service degrades to database-only when
    # unreachable), so neither is on any critical startup path.
    services.redis.servers."platform" = {
      enable = true;
      # 6379 on loopback is held by a QEMU guest forward on this host;
      # use 6380 so the platform instance can bind. Matches redisUrl above.
      port = 6380;
      bind = "127.0.0.1";
    };

    services.rabbitmq = {
      enable = true;
    };

    # --- TLS identity (self-signed, first boot) ---------------------------
    # Generated once and kept out of the Nix store. The pair exists so
    # TLS termination (and JA3/JA4 capture) is on from the first boot
    # without operator action; replace both paths with a real
    # certificate to silence client warnings. Written only if either
    # half is missing, like the token secret below, and never
    # overwritten on a rebuild.
    systemd.services.platform-tls-init = {
      description = "Create the platform TLS certificate and key if missing";
      before = [ "platform.service" ];
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = pkgs.writeShellScript "platform-tls-init" ''
          set -euo pipefail
          # Service-owned directory, not /etc/secrets: the platform
          # process reads both files directly as user `platform`, and
          # /etc/secrets is root-traversal-only.
          install -d -m 0750 -o platform -g platform /var/lib/platform/tls
          CRT=/var/lib/platform/tls/platform.crt
          KEY=/var/lib/platform/tls/platform.key
          if [ -f "$CRT" ] && [ -f "$KEY" ]; then
            exit 0
          fi
          umask 0077
          # openssl with native -out/-keyout flags rather than shell
          # redirects: systemd does not run ExecStart through a shell.
          ${pkgs.openssl}/bin/openssl req -x509 -newkey rsa:2048 -nodes \
            -keyout "$KEY" -out "$CRT" -days 825 \
            -subj "/CN=platform.local" \
            -addext "subjectAltName=DNS:localhost,DNS:platform.local,IP:127.0.0.1"
          chown platform:platform "$CRT" "$KEY"
          chmod 0400 "$CRT" "$KEY"
        '';
      };
    };

    systemd.tmpfiles.rules = [
      "d /etc/secrets 0750 root root -"
      "d /var/lib/platform 0750 platform platform -"
      "d /var/lib/platform/tls 0750 platform platform -"
    ];

    # --- Training-subject pepper (WS13 §4) ---------------------------------
    # Generated once, kept out of the Nix store, and shared with the Go service
    # and the memory worker. Regenerating it deliberately breaks the ability to
    # link a subject's rows across the change, which is the behaviour a rotation
    # is supposed to have -- so it is written only if absent, like the session
    # token below, and never overwritten on a rebuild.
    systemd.services."platform-training-pepper-init" = lib.mkIf cfg.training.enable {
      description = "Create the training subject pepper if missing";
      before = [ "platform.service" ];
      wantedBy = [ "multi-user.target" ];
      unitConfig.ConditionPathExists = "!${cfg.trainingPepperFile}";
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        # openssl with its native -out flag rather than a shell redirect:
        # systemd does not run ExecStart through a shell, so `>` would be
        # passed to openssl as literal arguments (observed in
        # platform-training-pepper-init failing with "rand: Extra option").
        # No pipeline, so no umask-survival concern either.
        ExecStart = "${pkgs.openssl}/bin/openssl rand -hex -out ${cfg.trainingPepperFile} 32";
      };
    };

    # --- Linkvertise callback secret (HMAC) ----------------------------------
    # Generated once and kept out of the Nix store: anyone holding it can
    # forge callback signatures, so it must never be world-readable in
    # /nix/store. Written only if absent, like the training pepper.
    systemd.services."platform-lv-secret-init" = lib.mkIf cfg.linkvertise.enable {
      description = "Create the Linkvertise callback secret if missing";
      before = [ "platform.service" ];
      wantedBy = [ "multi-user.target" ];
      unitConfig.ConditionPathExists = "!${cfg.linkvertise.callbackSecretFile}";
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = pkgs.writeShellScript "platform-lv-secret-init" ''
          set -euo pipefail
          install -d -m 0750 /etc/secrets
          umask 0077
          ${pkgs.openssl}/bin/openssl rand -hex 32 > ${cfg.linkvertise.callbackSecretFile}
          # The platform process (user `platform`) reads this path directly,
          # so it must be group-readable, unlike the token secret which
          # systemd itself consumes via EnvironmentFile.
          chgrp platform ${cfg.linkvertise.callbackSecretFile}
          chmod 0440 ${cfg.linkvertise.callbackSecretFile}
        '';
      };
    };

    # --- Session-token secret ----------------------------------------------
    # A real EnvironmentFile (KEY=value) so systemd can source it directly.
    systemd.services.platform-secret-init = {
      description = "Create the platform token secret if missing";
      before = [ "platform.service" ];
      wantedBy = [ "multi-user.target" ];
      unitConfig.ConditionPathExists = "!${cfg.tokenSecretFile}";
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        # `script` is not a valid serviceConfig key; it must be an ExecStart.
        ExecStart = pkgs.writeShellScript "platform-secret-init" ''
          set -euo pipefail
          install -d -m 0750 /etc/secrets
          umask 0077
          printf 'PLATFORM_TOKEN_SECRET=%s\n' "$(${pkgs.openssl}/bin/openssl rand -hex 32)" \
            > ${cfg.tokenSecretFile}
          chmod 0400 ${cfg.tokenSecretFile}
        '';
      };
    };

    users.users.platform = {
      isSystemUser = true;
      group = "platform";
      description = "AI Character Platform service";
    };
    users.groups.platform = { };

    # --- Platform service ---------------------------------------------------
    systemd.services.platform = {
      description = "AI Character Platform backend";
      wantedBy = [ "multi-user.target" ];
      after = [ "postgresql.service" "platform-secret-init.service" "platform-lv-secret-init.service" "network.target" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "simple";
        User = "platform";
        Group = "platform";
        ExecStart = "${platformPkg}/bin/platform";
        Restart = "on-failure";
        RestartSec = 5;
        WorkingDirectory = "/var/lib/platform";
        EnvironmentFile = [ cfg.tokenSecretFile ]
          ++ lib.optional (cfg.remoteModel.apiKeyFile != null) cfg.remoteModel.apiKeyFile;
        Environment = [
          "PLATFORM_ADDR=${cfg.bindAddress}:${toString cfg.port}"
          "PLATFORM_BASE_URL=${cfg.publicBaseUrl}"
          "PLATFORM_DB_URL=postgres:///${dbName}?host=/run/postgresql&user=${dbUser}"
          "PLATFORM_ADAPTER_ADS=mock"
          "PLATFORM_ADAPTER_PAYMENTS=mock"
          # Real geo tiering over the operator ASN CSV (WS-D). The CSV
          # is loaded for quarantine velocity already; geoasn reads the
          # same table. Unmapped IPs fail open to tier B, never A.
          "PLATFORM_ADAPTER_GEO=geoasn"
          "PLATFORM_ADAPTER_MODEL=${cfg.modelBackend}"
          "PLATFORM_MODEL_URL=${if cfg.modelBackend == "openai" then cfg.remoteModel.url else "http://127.0.0.1:11434"}"
          # Per-request model residency, so the backend keeps the cached prefix
          # rather than unloading between turns. Only meaningful for a local
          # Ollama-style backend; a remote OpenAI-compatible endpoint ignores it.
          "PLATFORM_MODEL_KEEP_ALIVE=${cfg.modelKeepAlive}"
          "PLATFORM_MODEL_PROVIDER_NAME=${cfg.remoteModel.model}"
          # llama.cpp and vLLM accept the repetition penalty and min_p that stop a
          # roleplay turn from looping; OpenAI's own API rejects unknown fields.
          "PLATFORM_MODEL_EXTENDED_SAMPLER=1"
          # Memory recall. Both stages now come from the llama.cpp sidecars:
          # embeddings from Qwen3-Embedding-0.6B (1024 dims) and reranking from
          # bge-reranker-v2-m3. The embedder must agree with the width stored in
          # memory_embeddings, which migration 0006 set to 1024 -- so backend and
          # dimension are switched together, never one without the other.
          "PLATFORM_EMBED_BACKEND=sidecar"
          "PLATFORM_EMBED_URL=http://127.0.0.1:8090"
          "PLATFORM_RERANK_URL=http://127.0.0.1:8091"
          # Laya decision sidecar (shadow mode) and classify encoder sidecar
          # (profiling heads). Both optional at runtime: empty/unreachable
          # disables the shadow log and the model-backed heads, leaving the
          # heuristic profiler running.
          "PLATFORM_DECISION_URL=http://127.0.0.1:8093"
          "PLATFORM_CLASSIFY_URL=http://127.0.0.1:8094"
          # Shadow laya-age classifier (log-only; age_shadow_verdicts).
          # Unreachable service degrades to heuristic-only profiling.
          "PLATFORM_AGECLASS_URL=http://127.0.0.1:8095"
          # Age-assurance sidecar (express minor appeals). Unreachable
          # service degrades to human-lane routing, never to failed
          # appeals.
          "PLATFORM_AGEVISION_URL=http://127.0.0.1:8096"
          # Bootstrap admins for the reviewer portal (see adminEmails).
          "PLATFORM_ADMIN_EMAILS=${lib.concatStringsSep "," cfg.adminEmails}"
          "PLATFORM_RECALL_CANDIDATES=20"
          "PLATFORM_RECALL_FINAL=5"
          "PLATFORM_MODEL_DEFAULT=${cfg.modelDefault}"
          # What a chat may be pinned to, and what counts as the pricier tier.
          "PLATFORM_MODEL_ALLOW=${lib.concatStringsSep "," cfg.modelAllow}"
          "PLATFORM_MODEL_HEAVY=${lib.concatStringsSep "," cfg.modelHeavy}"
          "PLATFORM_MODEL_CONTEXT=${toString cfg.modelContextTokens}"
          "PLATFORM_DAILY_TURN_CAP=${toString cfg.dailyTurnCap}"
          "PLATFORM_CHECKPOINT_EVERY=${toString cfg.checkpointEvery}"
          "PLATFORM_HEAVY_TURN_COST=${toString cfg.heavyTurnCost}"
          "PLATFORM_GROUP_TURN_COST=${toString cfg.groupTurnCost}"
          "PLATFORM_CHECKPOINT_REWARD_COINS=${toString cfg.checkpointRewardCoins}"
          "PLATFORM_CHECKPOINT_REWARD_TURNS=${toString cfg.checkpointRewardTurns}"
          "PLATFORM_STREAK_BONUS=${toString cfg.streakBonus}"
          "PLATFORM_SHARE_BONUS=${toString cfg.shareBonus}"
          "PLATFORM_SHARE_EARN_LIMIT=${toString cfg.shareEarnLimit}"
          "PLATFORM_AD_EARN_LIMIT=${toString cfg.adEarnLimit}"
          "PLATFORM_MEMORY_QUOTA_BYTES=${toString cfg.memoryQuotaBytes}"
          "PLATFORM_MEMORY_OVERAGE_BLOCK_BYTES=${toString cfg.memoryOverageBlock}"
          "PLATFORM_MEMORY_OVERAGE_PRICE=${toString cfg.memoryOveragePrice}"
          "PLATFORM_IMPORT_DAILY_LIMIT=${toString cfg.importDailyLimit}"
          # Watch-an-ad-to-earn and the mid-session ad checkpoint both need a
          # rewarded-video network with a verifiable completion event. AdSense is
          # a display network and has neither, so both stay off: there is no
          # reward path for coins, and the checkpoint has nothing to play.
          # Flip these only when a network that can actually verify a completed
          # view is configured.
          "PLATFORM_AD_EARN_ENABLED=${if cfg.adEarnEnabled then "1" else "0"}"
          "PLATFORM_AD_CHECKPOINTS_ENABLED=${if cfg.adCheckpointsEnabled then "1" else "0"}"
          # Coin purchases stay off until a real payment processor is configured;
          # the mock adapter would mint coins for free.
          "PLATFORM_COINS_ENABLED=${if cfg.coinsEnabled then "1" else "0"}"
          "PLATFORM_LV_ENABLED=${if cfg.linkvertise.enable then "1" else "0"}"
          "PLATFORM_LV_API_KEY=${cfg.linkvertise.apiKey}"
          "PLATFORM_LV_VERIFY_URL=${cfg.linkvertise.verifyUrl}"
        ] ++ lib.optional (cfg.linkvertise.apiKeyFile != null) "PLATFORM_LV_API_KEY_FILE=${cfg.linkvertise.apiKeyFile}" ++ [
          "PLATFORM_LV_CALLBACK_SECRET=${cfg.linkvertise.callbackSecret}"
          "PLATFORM_LV_CALLBACK_SECRET_FILE=${cfg.linkvertise.callbackSecretFile}"
          "PLATFORM_LV_BASE_URL=${cfg.linkvertise.baseUrl}"
          "PLATFORM_LV_MIN_DWELL=${toString cfg.linkvertise.minDwellSeconds}"
          "PLATFORM_LV_POW_BITS=${toString cfg.linkvertise.powBits}"
          "PLATFORM_LV_POW_BITS_FAST=${toString cfg.linkvertise.powBitsFast}"
          "PLATFORM_LV_FAST_LANDING_SECS=${toString cfg.linkvertise.fastLandingSecs}"
          "PLATFORM_LV_LAND_DWELL=${toString cfg.linkvertise.landDwellSeconds}"
          "PLATFORM_LV_POW_ATTEMPTS=${toString cfg.linkvertise.powAttemptsMax}"
          "PLATFORM_LV_REQUIRE_HASH=${if cfg.linkvertise.requireHash then "1" else "0"}"
          "PLATFORM_LV_SESSION_TTL_MIN=${toString cfg.linkvertise.sessionTTLMinutes}"
          "PLATFORM_LV_RATE_HOUR=${toString cfg.linkvertise.rateLimitHour}"
          "PLATFORM_LV_RATE_DAY=${toString cfg.linkvertise.rateLimitDay}"
          "PLATFORM_LV_ALLOWED_COUNTRIES=${lib.concatStringsSep "," cfg.linkvertise.allowedCountries}"
          "PLATFORM_LV_ANUBIS_ENABLED=${if cfg.linkvertise.anubisEnabled then "1" else "0"}"
          "PLATFORM_LV_ANUBIS_ENDPOINT=${cfg.linkvertise.anubisEndpoint}"
          "PLATFORM_LV_PACK_5_LINK=${(lib.findFirst (p: p.id == "pack_5") { lvLinkId = "9959415/hIU8NBYlLqCq"; } cfg.linkvertise.coinPacks).lvLinkId}"
          # Paid tier upgrades. Off, and refused outright while the payment
          # adapter is mock: with no real adapter the handler could be made to
          # grant Temporal Memory -- unlimited turns and heavy models at no coin
          # cost -- for the price of one POST.
          "PLATFORM_SUBSCRIPTIONS_ENABLED=${if cfg.subscriptionsEnabled then "1" else "0"}"
          # Roleplay sampling. Set any of these to retune generation without a code
          # change; an unset variable leaves the per-model preset in
          # internal/api/sampling.go alone. Note that a *lower* temperature is less
          # creative, not more -- the presets run hot (0.9) deliberately, and the
          # repetition penalty is the lever that actually improves a roleplay turn.
          "PLATFORM_RP_TEMPERATURE=${toString cfg.roleplaySampling.temperature}"
          "PLATFORM_RP_TOP_P=${toString cfg.roleplaySampling.topP}"
          "PLATFORM_RP_TOP_K=${toString cfg.roleplaySampling.topK}"
          "PLATFORM_RP_MIN_P=${toString cfg.roleplaySampling.minP}"
          "PLATFORM_RP_REPEAT_PENALTY=${toString cfg.roleplaySampling.repeatPenalty}"
          "PLATFORM_RP_REPEAT_LAST_N=${toString cfg.roleplaySampling.repeatLastN}"
          "PLATFORM_RP_MAX_TOKENS=${toString cfg.roleplaySampling.maxTokens}"
          # ads.txt is fetched by ad networks from the site root. Paste the exact
          # line from the AdSense dashboard's ads.txt snippet; a wrong value here
          # makes the site unmonetisable, so it is empty by default.
          "PLATFORM_ADS_TXT=${cfg.adsTxt}"
          "PLATFORM_AUTH_RATE_LIMIT=${toString cfg.authRateLimit}"
          "PLATFORM_API_RATE_LIMIT=${toString cfg.apiRateLimit}"
          "PLATFORM_MODEL_ALLOW_ENFORCE=${if cfg.enforceModelAllowlist then "1" else "0"}"
          # Browser origins allowed to call the API. Empty (the default) is the
          # right posture for loopback-only: the only legitimate clients are
          # curl and any server-side fetch, neither of which
          # sends an Origin header. Add the tailnet origin here only if a
          # browser-side client (the ST panel, the web app) is in use.
          "PLATFORM_CORS_ORIGINS=${lib.concatStringsSep "," cfg.corsOrigins}"
          "PLATFORM_QUIET_HOURS=${if cfg.quietHours then "1" else "0"}"
          # Read the load detector's published verdict so the window is driven
          # by measured load rather than the flag alone. The flag still forces it
          # open, which is the manual override.
          "PLATFORM_QUIET_HOURS_FILE=${cfg.quietHoursVerdictFile}"
          "PLATFORM_QUIET_HOURS_MAX_AGE_SEC=${toString cfg.quietHoursMaxAgeSeconds}"
          "PLATFORM_DEV_INSECURE_SECRET=false"
          "HOME=/var/lib/platform"
          # Anti-abuse device store (always provisioned; the service carries
          # on without correlation if it is unreachable).
          "PLATFORM_DEVICES_DB_URL=postgres:///${devicesDbName}?host=/run/postgresql&user=${devicesDbUser}"
          # Human-review copy store (always provisioned; suspensions still
          # execute if it is unreachable, minus the receipt).
          "PLATFORM_REVIEW_DB_URL=postgres:///${reviewDbName}?host=/run/postgresql&user=${reviewDbUser}"
          # Message bus. Empty either URL to degrade that half to
          # database-only operation; the service never blocks on either.
          "PLATFORM_REDIS_URL=${cfg.redisUrl}"
          "PLATFORM_RABBITMQ_URL=${cfg.rabbitmqUrl}"
          # SMTP relay. Host empty disables outbound mail; the outbox
          # queues but never drains.
          "PLATFORM_SMTP_HOST=${cfg.smtpHost}"
          "PLATFORM_SMTP_PORT=${toString cfg.smtpPort}"
          "PLATFORM_SMTP_USER=${cfg.smtpUser}"
          "PLATFORM_SMTP_FROM=${cfg.smtpFrom}"
          # Enforcement is live on both lanes. PLATFORM_SUSPEND_DRYRUN
          # remains only as an emergency kill-switch for the legacy
          # immediate lane; the appeal lifecycle (not a pre-fire gate) is
          # the remedy for a wrong call.
          "PLATFORM_SUSPEND_DRYRUN=0"
          # Enforcement v2: delayed wave bans. Waves are auto-approved by
          # design; review copies plus appeals are the safety net.
          "PLATFORM_ENFORCEMENT_MODE=enforce"
          # Escalated underage holds: reviewer SLA in hours before an
          # untouched hold suspends (appealable like any suspension).
          "PLATFORM_AGE_HOLD_SLA_HOURS=168"
          # laya-age released from shadow (Privacy v2026.8 §44, published
          # before enabling): high-confidence minor verdicts place the
          # reversible hold; mid band emits flags; rest log-only.
          "PLATFORM_AGE_MODEL_ENFORCE=1"
          # Training store (WS13). Both settings are required together: an empty
          # DSN means capture is off, and the service refuses to open the store
          # without the pepper rather than writing rows keyed by a guessable
          # value. The pepper arrives as a file path so the secret never appears
          # in the process environment.
        ]
        ++ lib.optionals (cfg.tlsCertFile != null && cfg.tlsKeyFile != null) [
          # Native TLS termination for JA3/JA4 capture. Both or neither:
          # a lone cert with no key (or vice versa) fails closed at
          # startup rather than serving half a handshake.
          "PLATFORM_TLS_CERT_FILE=${cfg.tlsCertFile}"
          "PLATFORM_TLS_KEY_FILE=${cfg.tlsKeyFile}"
        ]
        ++ lib.optional (cfg.geoAsnCsv != null) "PLATFORM_GEOASN_CSV=${cfg.geoAsnCsv}"
        ++ lib.optional (cfg.smtpPassFile != null) "PLATFORM_SMTP_PASS_FILE=${cfg.smtpPassFile}"
        ++ lib.optional cfg.training.enable [
          "PLATFORM_TRAINING_DB_URL=postgres:///${trainingDbName}?host=/run/postgresql&user=${trainingDbUser}"
          # The pepper lives under /etc/secrets (0700 root:root), which the
          # service account cannot traverse. Bind it read-only into PrivateTmp
          # space and point the file env at the bind: the secret is exposed to
          # this unit alone, not to the directory containing every other
          # secret.
          "PLATFORM_TRAINING_PEPPER_FILE=/run/platform-training-pepper"
          "PLATFORM_TRAINING_ENABLED=1"
        ];
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ReadWritePaths = [ "/var/lib/platform" ];
        BindReadOnlyPaths = lib.optional cfg.training.enable
          "${cfg.trainingPepperFile}:/run/platform-training-pepper";
      };
    };

    # --- Memory worker (WS2 L2/L3) -----------------------------------------
    # Python, because extraction is the ML/offline layer. It runs as a
    # periodic job rather than a resident daemon: a missed cycle costs
    # nothing, and there is no long-lived state to supervise.
    systemd.services.platform-memory-worker = lib.mkIf cfg.memoryWorker.enable {
      description = "Extract L2 summaries and L3 fact triples (WS2)";
      after = [ "postgresql.service" "platform.service" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "oneshot";
        User = "platform";
        Group = "platform";
        WorkingDirectory = "/var/lib/platform";
        Environment = [
          "MEM_DB_URL=postgres:///${dbName}?host=/run/postgresql&user=${dbUser}"
          "MEM_OLLAMA_URL=http://127.0.0.1:11434"
          # Embeddings come from the sidecar, matching memory_embeddings' 1024
          # columns. Unset MEM_EMBED_URL would fall back to Ollama/nomic at 768
          # and every write would fail the dimension check.
          "MEM_EMBED_URL=http://127.0.0.1:8090"
          "MEM_EMBED_DIM=1024"
          # Overage pricing, kept in step with PLATFORM_MEMORY_* above:
          # unaffordable embeds defer to a later pass, never drop.
          "MEM_QUOTA_BYTES=${toString cfg.memoryQuotaBytes}"
          "MEM_OVERAGE_BLOCK_BYTES=${toString cfg.memoryOverageBlock}"
          "MEM_OVERAGE_PRICE=${toString cfg.memoryOveragePrice}"
          # Laya decision sidecar for the relation shadow log. Unset/empty
          # disables shadow queries; slot assignment never depends on it.
          "MEM_DECISION_URL=http://127.0.0.1:8093"
          "MEM_MODEL=${cfg.memoryWorker.model}"
          "MEM_TRIGGER_EVERY=${toString cfg.memoryWorker.triggerEvery}"
          "MEM_ONCE=1"
          "HOME=/var/lib/platform"
        ];
        ExecStart = "${memoryWorkerPkg}";
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ReadWritePaths = [ "/var/lib/platform" ];
      };
    };

    systemd.timers.platform-memory-worker = lib.mkIf cfg.memoryWorker.enable {
      description = "Periodic WS2 memory extraction";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnBootSec = "10min";
        OnUnitActiveSec = "${toString cfg.memoryWorker.intervalMinutes}min";
        Persistent = true;
      };
    };

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ cfg.port ];

    environment.systemPackages = [ platformPkg ];
  };
}
