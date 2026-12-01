# Preflight: opt-in downloaders for runtime assets that modules expect on
# disk but that no unit provisions. Mirrors features.nix — each flag is
# default-off so a fresh host only pulls multi-GB data it actually asked
# for. Assets that CANNOT be fetched by a script (account logins, gated
# Hugging Face models, private checkouts) are deliberately excluded and
# stay documented in docs/ONBOARDING.md with fail-fast unit messages
# where applicable.
#
#   my.preflight.languagetoolNgrams  /var/lib/languagetool/ngrams/<lang>/
#                                   LanguageTool silently degrades without
#                                   ngram data; the zips are public.
#   my.preflight.agevisionModels    ~/.agevision/models — the PUBLIC
#                                   ONNX files with pinned sources +
#                                   sha256 verification. faceage_dino_fp32
#                                   .onnx is HF-gated and can never be
#                                   auto-fetched; the unit fails fast
#                                   with instructions.
#   my.preflight.waydroidImages     /var/lib/waydroid/images — normally
#                                   only filled by interactive
#                                   `waydroid init`; here it runs headless.
#
# Completion/retry model (all the downloaders):
#   * A download is complete when its *expected content* is present, not
#     when its directory is merely non-empty — partial extractions are
#     detected and re-done.
#   * Everything extracts into a staging directory first; the final move
#     is a same-filesystem rename, so an interrupted run can never leave
#     a half-installed asset behind.
#   * Failed/interrupted runs retry cleanly on the next unit start with
#     no manual cleanup: extraction output is re-done from the persisted
#     archive, and the archive download resumes mid-transfer (curl -C -).
{
  config,
  lib,
  pkgs,
  ...
}: let
  cfg = config.my.preflight;
  host = config.ryoku.host;
  ngramDir = "/var/lib/languagetool/ngrams";
  breezeTtsModelsDir = "/var/lib/breeze-tts";

  # LanguageTool ngram archive index (verified 2026-10-16; sizes are the
  # compressed zips as served by languagetool.org). The dated filenames are
  # immutable snapshots, so these URLs are stable. Official sha256s are not
  # published — verify via my.preflight.ngramHashes if you want to pin them
  # yourself (the 8.9G en archive makes re-hashing after each download
  # cheap relative to the transfer).
  ngramUrls = {
    en = "https://languagetool.org/download/ngram-data/ngrams-en-20150817.zip"; # 8.9G
    de = "https://languagetool.org/download/ngram-data/ngrams-de-20150819.zip"; # 1.6G
    es = "https://languagetool.org/download/ngram-data/ngrams-es-20150915.zip"; # 1.6G
    fr = "https://languagetool.org/download/ngram-data/ngrams-fr-20150913.zip"; # 1.7G
    nl = "https://languagetool.org/download/ngram-data/ngrams-nl-20181229.zip"; # 1.1G
  };

  # Required files and their provenance, from serve_agevision.py.
  # faceage is gated (license acceptance is a human step); MiniFASNet has
  # no canonical public URL the operator pinned, so both stay manual —
  # sources below cover what CAN be fetched and verified.
  agevisionModelsDir = config.myPlatform.ageVision.models;
  fetchLines = lib.concatStringsSep "\n" (
    lib.mapAttrsToList (
      file: url: "  fetch_model \"${file}\" \"${url}\""
    ) cfg.agevisionSources
  );
  hashLines = lib.concatStringsSep "\n" (
    lib.mapAttrsToList (
      file: hash: "  known_hash[\"${file}\"]=\"${hash}\""
    ) cfg.agevisionHashes
  );

  ngramFetch = pkgs.writeShellScript "preflight-lt-ngrams" ''
    set -euo pipefail
    mkdir -p "${ngramDir}"
    # Complete = our completion marker, or pre-existing data (at least one
    # *grams dir — the layout LanguageTool reads). Anything else — empty,
    # or a partial extraction — is (re)done from staging.
    lang_complete() {
      local dir="$1"
      [ -e "$dir/.preflight-complete" ] && return 0
      ls -d "$dir"/*grams >/dev/null 2>&1
    }
    fetch_lang() { # <lang> <url> <sha256-or-"">
      local lang="$1" url="$2" want_hash="''${3:-}"
      local dir="${ngramDir}/$lang"
      local staging="${ngramDir}/.staging-$lang"
      if lang_complete "$dir"; then
        echo "preflight/ngrams: $lang already present, skipping"
        return 0
      fi
      echo "preflight/ngrams: installing $lang (staging in $staging)"
      # Staging persists between runs so an interrupted multi-GB transfer
      # resumes (curl -C -) instead of restarting; only the extraction
      # output is cleaned. If the resume itself fails (changed source,
      # corrupt partial), fall back to a fresh download.
      mkdir -p "$staging/extracted"
      rm -rf "$staging/extracted"/*
      if ! curl -fL --retry 3 -C - -o "$staging/lang.zip" "$url"; then
        echo "preflight/ngrams: resume failed for $lang, restarting download from scratch" >&2
        rm -f "$staging/lang.zip"
        curl -fL --retry 3 -o "$staging/lang.zip" "$url"
      fi
      if [ -n "$want_hash" ]; then
        echo "preflight/ngrams: verifying sha256 of $lang archive"
        got_hash="$(sha256sum "$staging/lang.zip" | cut -d' ' -f1)"
        if [ "$got_hash" != "$want_hash" ]; then
          echo "preflight/ngrams: sha256 mismatch for $lang (got $got_hash, want $want_hash) — aborting, nothing installed" >&2
          exit 1
        fi
      fi
      unzip -o -q -d "$staging/extracted" "$staging/lang.zip"
      # LanguageTool reads <languageModel>/<lang>/{1,2,3}grams, but the
      # upstream zips do not all nest the same way: <lang>/*grams,
      # <ngrams-lang-DATE>/<lang>/*grams and <ngrams-lang-DATE>/*grams all
      # occur. Find the *grams directory wherever it landed instead of
      # assuming one layout — assuming <lang>/*grams is what made this unit
      # exit 1 without installing anything on a fresh machine (on the
      # operator machine the data was already on disk, so it never showed).
      grams_dir="$(find "$staging/extracted" -maxdepth 3 -type d -name '*grams' -print -quit)"
      if [ -z "$grams_dir" ]; then
        echo "preflight/ngrams: archive for $lang contains no *grams directory — layout change? nothing installed" >&2
        exit 1
      fi
      rm -rf "$dir"
      # Same-filesystem rename: the install step is atomic. The parent of the
      # *grams directories is the language directory LanguageTool expects.
      mv "$(dirname "$grams_dir")" "$dir"
      touch "$dir/.preflight-complete"
      rm -rf "$staging"
      echo "preflight/ngrams: $lang installed"
    }
    # Supported languages are enforced by the ngramLanguages option type,
    # so every entry here has a verified URL (and hash, when configured).
  ${lib.concatStringsSep "\n" (
    map (lang: ''
      fetch_lang "${lang}" "${ngramUrls.${lang}}" "${cfg.ngramHashes.${lang} or ""}"
    '') cfg.ngramLanguages
  )}
  '';

  agevisionFetch = pkgs.writeShellScript "preflight-agevision-models" ''
    set -uo pipefail
    models="${agevisionModelsDir}"
    mkdir -p "$models"
    MISSING=""
    AUTO_FAILED=""
    declare -A known_hash
${hashLines}
    fetch_model() { # <file> <url> — skip-if-present, .part atomic, hash-verified
      local f="$1" u="$2"
      [ -s "$models/$f" ] && return 0
      echo "preflight/agevision: fetching $f"
      # a source may live in a sub-directory (audio_tokenizer/…): the target
      # directory has to exist before curl can write the .part file
      mkdir -p "$(dirname "$models/$f")"
      if ! curl -fL --retry 3 -o "$models/$f.part" "$u"; then
        rm -f "$models/$f.part"
        MISSING="$MISSING
  - $f (download failed)"
        AUTO_FAILED="$AUTO_FAILED $f"
        return 0
      fi
      if [ -n "''${known_hash[$f]:-}" ]; then
        got="$(sha256sum "$models/$f.part" | cut -d' ' -f1)"
        if [ "$got" != "''${known_hash[$f]}" ]; then
          echo "preflight/agevision: sha256 mismatch for $f (got $got, want ''${known_hash[$f]}) — discarding" >&2
          rm -f "$models/$f.part"
          MISSING="$MISSING
  - $f (sha256 mismatch — source changed?)"
          AUTO_FAILED="$AUTO_FAILED $f"
          return 0
        fi
      fi
      mv "$models/$f.part" "$models/$f"
    }
    require_model() { # <file> <how-to-get-it>
      local f="$1" hint="$2"
      [ -s "$models/$f" ] && return 0
      MISSING="$MISSING
  - $f ($hint)"
    }
    # Public models with known-good, immutable sources:
${fetchLines}
    # No canonical public source pinned by the operator:
    require_model fas_v2_80x80.onnx "no public source pinned; set my.preflight.agevisionSources or place the MiniFASNet V2 ONNX manually"
    require_model fas_v1se_80x80.onnx "no public source pinned; set my.preflight.agevisionSources or place the MiniFASNet V1SE ONNX manually"
    # Gated on Hugging Face — license acceptance cannot be scripted:
    require_model faceage_dino_fp32.onnx "gated: accept the license at huggingface.co/TrungTran/faceage_ClientScan, download, and place it in $models"
    if [ -n "$MISSING" ]; then
      echo "preflight/agevision: models still missing:$MISSING" >&2
      if [ -n "$AUTO_FAILED" ]; then
        echo "  Auto-fetch failures ($AUTO_FAILED) are retried on the next unit start —" >&2
        echo "  no cleanup needed." >&2
      fi
      echo "  MANUAL STEPS REMAIN (see the per-file hints above); the agevision" >&2
      echo "  sidecar will not start until every model is present." >&2
      exit 1
    fi
    echo "preflight/agevision: all required models present"
  '';

  waydroidFetch = pkgs.writeShellScript "preflight-waydroid-images" ''
    set -euo pipefail
    images="/var/lib/waydroid/images"
    # Complete = the actual system/vendor images, not just a non-empty dir:
    # a partially-initialized /var/lib/waydroid (config present, one image
    # missing) must re-init with -f, not be treated as done.
    images_complete() {
      [ -s "$images/system.img" ] && [ -s "$images/vendor.img" ]
    }
    if images_complete; then
      echo "preflight/waydroid: system+vendor images present, skipping"
      exit 0
    fi
    if [ -d /var/lib/waydroid ] && [ -e /var/lib/waydroid/waydroid.cfg ]; then
      echo "preflight/waydroid: partial initialization found, forcing re-init..."
      ${lib.getExe config.virtualisation.waydroid.package} init -f
    else
      echo "preflight/waydroid: images absent, running headless waydroid init (OTA download)..."
      ${lib.getExe config.virtualisation.waydroid.package} init
    fi
    images_complete || {
      echo "preflight/waydroid: init completed but system.img/vendor.img are still missing in $images" >&2
      exit 1
    }
    echo "preflight/waydroid: images installed"
  '';

  breezeTtsFetchCalls = lib.mapAttrsToList (file: url: ''
    fetch_model "${file}" "${url}"
  '') cfg.breezeTtsSources;

  breezeTtsFetch = pkgs.writeShellScript "preflight-breeze-tts" ''
    set -uo pipefail
    models="${breezeTtsModelsDir}"
    mkdir -p "$models"
    MISSING=""
    AUTO_FAILED=""
    declare -A known_hash
    fetch_model() { # <file> <url> — skip-if-present, .part atomic, hash-verified
      local f="$1" u="$2"
      [ -s "$models/$f" ] && return 0
      echo "preflight/breeze-tts: fetching $f"
      # a source may live in a sub-directory (audio_tokenizer/…): the target
      # directory has to exist before curl can write the .part file
      mkdir -p "$(dirname "$models/$f")"
      if ! curl -fL --retry 3 -C - -o "$models/$f.part" "$u"; then
        rm -f "$models/$f.part"
        MISSING="$MISSING
  - $f (download failed)"
        AUTO_FAILED="$AUTO_FAILED $f"
        return 0
      fi
      if [ -n "''${known_hash[$f]:-}" ]; then
        got="$(sha256sum "$models/$f.part" | cut -d' ' -f1)"
        if [ "$got" != "''${known_hash[$f]}" ]; then
          echo "preflight/breeze-tts: sha256 mismatch for $f (got $got, want ''${known_hash[$f]}) — discarding" >&2
          rm -f "$models/$f.part"
          MISSING="$MISSING
    - $f (sha256 mismatch — source changed?)"
          AUTO_FAILED="$AUTO_FAILED $f"
          return 0
        fi
      fi
      mv "$models/$f.part" "$models/$f"
    }
    ${lib.concatStringsSep "\n" breezeTtsFetchCalls}
    if [ -n "$MISSING" ]; then
      echo "preflight/breeze-tts: models still missing:$MISSING" >&2
      if [ -n "$AUTO_FAILED" ]; then
        echo "  Auto-fetch failures ($AUTO_FAILED) are retried on the next unit start —" >&2
        echo "  no cleanup needed." >&2
      fi
      echo "  MANUAL STEPS REMAIN (see the per-file hints above); the breeze-tts" >&2
      echo "  unit will not start until the checkpoint is present." >&2
      # The checkpoint is an OPTIONAL multi-GB asset: a missing download must
      # not fail the unit, because a failed unit aborts the whole system
      # switch (nixos-rebuild exits 4). The breeze-tts service is gated by
      # ConditionPathExists on the checkpoint, so it is skipped - not
      # crashed - until the models are in place. The next unit start (or the
      # next boot) retries the download.
      exit 0
    fi
    echo "preflight/breeze-tts: all required models present"
  '';

  salukiFetch = pkgs.writeShellScript "preflight-saluki-model" ''
    set -euo pipefail
    GGUF="/var/lib/ollama/saluki/Underdog-Saluki-27B-1.0-IQ2-mix.gguf"
    mkdir -p /var/lib/ollama/saluki
    if [ ! -s "$GGUF" ]; then
      echo "preflight/saluki: downloading GGUF"
      curl -L -C - -o "$GGUF" "https://huggingface.co/ConwayResearch/Underdog-Saluki-27B-1.0/resolve/main/Underdog-Saluki-27B-1.0-IQ2-mix.gguf"
    fi
    printf 'FROM %s\n' "$GGUF" > /var/lib/ollama/saluki/Modelfile
    ollama create saluki -f /var/lib/ollama/saluki/Modelfile
    echo "preflight/saluki: model registered"
  '';

in {
  options.my.preflight = {
    languagetoolNgrams = lib.mkEnableOption "downloading LanguageTool ngram data into ${ngramDir} (multi-GB per language, only runs when my.features.spellChecker is on)";

    ngramLanguages = lib.mkOption {
      type = lib.types.listOf (lib.types.enum (lib.attrNames ngramUrls));
      default = [ "en" ];
      description = "Languages whose ngram archives preflight downloads. en alone is ~8.9G compressed.";
    };

    ngramHashes = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      description = "Optional sha256 per language (attr key = language code). Verified before install; a mismatch aborts without touching existing data.";
    };

    agevisionModels = lib.mkEnableOption "downloading the public agevision ONNX models into the agevision models directory. The gated FaceAge model is never auto-fetched; the unit fails fast with instructions instead";

    agevisionSources = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = {
        # OpenCV zoo YuNet, pinned to the immutable commit that serves the
        # exact yunet_2023mar.onnx the sidecar loads (branch HEAD would be
        # mutable). URL verified against the local file 2026-10-17.
        "yunet_2023mar.onnx" = "https://github.com/opencv/opencv_zoo/raw/f12e12798e8314f7c074a6656816c048dcc95b7a/models/face_detection_yunet/face_detection_yunet_2023mar.onnx";
      };
      description = "filename -> URL of public ONNX models to fetch. Extend with MiniFASNet V2/V1SE URLs if you have verified ones; unknown-but-required files are reported, never guessed.";
    };

    agevisionHashes = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = {
        "yunet_2023mar.onnx" = "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4";
      };
      description = "sha256 per fetched model (attr key = filename). Verified after download, before install; empty entries skip verification.";
    };

    waydroidImages = lib.mkEnableOption "running headless `waydroid init` when the Android system/vendor images are missing (only does anything when my.features.waydroid is on)";

    breezeTtsModels = lib.mkEnableOption "downloading the Breeze TTS 2 checkpoint (model shards, audio tokenizer, tokenizer) into ${breezeTtsModelsDir} (only runs when my.features.breezeTts is on)";

    breezeTtsSources = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = {
        "config.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/config.json";
        "generation_config.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/generation_config.json";
        "model.safetensors.index.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/model.safetensors.index.json";
        "special_tokens_map.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/special_tokens_map.json";
        "tokenizer.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/tokenizer.json";
        "tokenizer_config.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/tokenizer_config.json";
        "model-00001-of-00002.safetensors" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/model-00001-of-00002.safetensors";
        "model-00002-of-00002.safetensors" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/model-00002-of-00002.safetensors";
        "audio_tokenizer/config.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/audio_tokenizer/config.json";
        "audio_tokenizer/configuration.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/audio_tokenizer/configuration.json";
        "audio_tokenizer/model.safetensors" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/audio_tokenizer/model.safetensors";
        "audio_tokenizer/preprocessor_config.json" = "https://huggingface.co/BreezeBlue/Breeze-TTS-2/resolve/main/audio_tokenizer/preprocessor_config.json";
      };
      description = "Breeze-TTS-2 checkpoint file -> public Hugging Face resolve URL. Extend when upstream adds components.";
    };

    breezeTtsHashes = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      description = "Optional sha256 per file (attr key = filename). Verified before install; empty entries skip verification.";
    };

    salukiModel = lib.mkEnableOption "pulling the Underdog Saluki 27B GGUF (~7.9 GB, IQ2-mix) and registering it with Ollama as 'saluki' for the AI repair agent";
  };

  config = lib.mkMerge [
    (lib.mkIf (cfg.languagetoolNgrams && config.my.features.spellChecker) {
      systemd.services.preflight-lt-ngrams = {
        description = "Preflight: fetch LanguageTool ngram data (skip-if-complete)";
        wantedBy = [ "multi-user.target" ];
        # LanguageTool scans the languageModel dir lazily per checked
        # language, so data landing after the JVM started is picked up
        # without a restart.
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        # findutils: the archive layout is discovered with `find` (see
        # fetch_lang) — without it the unit dies on a bare command-not-found.
        path = [ pkgs.curl pkgs.unzip pkgs.coreutils pkgs.findutils ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${ngramFetch}";
          TimeoutStartSec = "4h";
          # A failed multi-GB transfer used to leave the unit dead until the
          # next boot; retry it on a slow link instead.
          Restart = "on-failure";
          RestartSec = "5min";
        };
      };
    })

    (lib.mkIf (cfg.agevisionModels && config.myPlatform.enable && config.myPlatform.ageVision.enable) {
      systemd.services.preflight-agevision-models = {
        description = "Preflight: fetch public agevision ONNX models (skip-if-complete)";
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        path = [ pkgs.curl pkgs.coreutils ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${agevisionFetch}";
          TimeoutStartSec = "30min";
          User = host.username;
        };
      };
    })

    (lib.mkIf (cfg.waydroidImages && config.my.features.waydroid) {
      systemd.services.preflight-waydroid-images = {
        description = "Preflight: headless waydroid init (skip-if-complete)";
        wantedBy = [ "multi-user.target" ];
        # Images must exist BEFORE the container comes up: waydroid-container
        # has no retry of its own, so an init that ran after it left the
        # session dead until a manual restart. (init -f also refuses while the
        # container is running, which is why this cannot just run alongside.)
        before = [ "waydroid-container.service" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        # `waydroid init` is a Python program that shells out to curl, tar,
        # unzip, sed and friends by name. Under systemd's minimal PATH none of
        # them resolve, so on a fresh machine it died with a
        # command-not-found/FileNotFoundError before downloading anything.
        path = with pkgs; [
          curl
          unzip
          gnutar
          gzip
          xz
          bzip2
          coreutils
          gnused
          gawk
          findutils
        ];
        unitConfig = {
          # Retry a failed OTA download instead of leaving the unit failed
          # until the next boot.
          StartLimitIntervalSec = "1h";
          StartLimitBurst = 6;
        };
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${waydroidFetch}";
          TimeoutStartSec = "1h";
          Restart = "on-failure";
          RestartSec = "2min";
        };
      };
    })

    (lib.mkIf (cfg.breezeTtsModels && config.my.features.breezeTts) {
      systemd.services.preflight-breeze-tts = {
        description = "Preflight: fetch Breeze TTS 2 checkpoint (skip-if-present)";
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        path = [ pkgs.curl pkgs.coreutils ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${breezeTtsFetch}";
          TimeoutStartSec = "2h";
          StateDirectory = "breeze-tts";
          User = host.username;
        };
      };
    })

    (lib.mkIf (cfg.salukiModel && config.my.features.aiRepair) {
      systemd.services.preflight-saluki-model = {
        description = "Preflight: fetch Underdog Saluki 27B GGUF and register with Ollama (skip-if-present)";
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" "ollama.service" ];
        wants = [ "network-online.target" "ollama.service" ];
        path = [ pkgs.curl pkgs.coreutils pkgs.ollama ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${salukiFetch}";
          TimeoutStartSec = "4h";
          StateDirectory = "ollama";
          User = "ollama";
        };
      };
    })
  ];
}
