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
#   my.preflight.agevisionModels    ~/.agevision/models — the three PUBLIC
#                                   ONNX files. faceage_dino_fp32.onnx is
#                                   HF-gated and can never be auto-fetched;
#                                   the unit fails fast with instructions.
#   my.preflight.waydroidImages     /var/lib/waydroid/images — normally
#                                   only filled by interactive
#                                   `waydroid init`; here it runs headless.
#
# All fetch units are skip-if-present and RemainAfterExit, so re-enabling
# or re-booting never re-downloads what is already there.
{
  config,
  lib,
  pkgs,
  ...
}: let
  cfg = config.my.preflight;
  host = config.ryoku.host;
  ngramDir = "/var/lib/languagetool/ngrams";

  # LanguageTool ngram archive index (verified 2026-10-16; sizes are the
  # compressed zips as served by languagetool.org). Supported languages
  # only — an unsupported one fails the unit rather than downloading junk.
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
  # sources below cover what CAN be fetched.
  agevisionModelsDir = config.myPlatform.ageVision.models;
  fetchLines = lib.concatStringsSep "\n" (
    lib.mapAttrsToList (
      file: url: "  fetch_model \"${file}\" \"${url}\""
    ) cfg.agevisionSources
  );

  ngramFetch = pkgs.writeShellScript "preflight-lt-ngrams" ''
    set -euo pipefail
    mkdir -p "${ngramDir}"
    fetch_lang() {
      local lang="$1" url="$2"
      local dir="${ngramDir}/$lang"
      if [ -n "$(ls -A "$dir" 2>/dev/null)" ]; then
        echo "preflight/ngrams: $lang already present, skipping"
        return 0
      fi
      echo "preflight/ngrams: downloading $lang archive (this can take a while)..."
      local zip="${ngramDir}/.$lang.zip.part"
      curl -fL --retry 3 -C - -o "$zip" "$url"
      # Archives unpack to <lang>/{1,2,3}grams at the top level; the
      # post-unzip check catches any upstream layout change.
      unzip -o -d "${ngramDir}" "$zip"
      rm -f "$zip"
      if [ -z "$(ls -A "$dir" 2>/dev/null)" ]; then
        echo "preflight/ngrams: archive for $lang did not produce $dir — check the zip layout" >&2
        exit 1
      fi
      echo "preflight/ngrams: $lang installed"
    }
    # Supported languages are enforced by the ngramLanguages option type,
    # so every entry here has a verified URL.
  ${lib.concatStringsSep "\n" (
    map (lang: ''
      fetch_lang "${lang}" "${ngramUrls.${lang}}"
    '') cfg.ngramLanguages
  )}
  '';

  agevisionFetch = pkgs.writeShellScript "preflight-agevision-models" ''
    set -uo pipefail
    models="${agevisionModelsDir}"
    mkdir -p "$models"
    MISSING=""
    fetch_model() { # <file> <url> — skip-if-present, .part atomic move
      local f="$1" u="$2"
      [ -s "$models/$f" ] && return 0
      echo "preflight/agevision: fetching $f"
      if ! curl -fL --retry 3 -o "$models/$f.part" "$u"; then
        rm -f "$models/$f.part"
        MISSING="$MISSING
  - $f (download failed)"
        return 0
      fi
      mv "$models/$f.part" "$models/$f"
    }
    require_model() { # <file> <how-to-get-it>
      local f="$1" hint="$2"
      [ -s "$models/$f" ] && return 0
      MISSING="$MISSING
  - $f ($hint)"
    }
    # Public models with known-good sources:
${fetchLines}
    # No canonical public source pinned by the operator:
    require_model fas_v2_80x80.onnx "no public source pinned; set my.preflight.agevisionSources or place the MiniFASNet V2 ONNX manually"
    require_model fas_v1se_80x80.onnx "no public source pinned; set my.preflight.agevisionSources or place the MiniFASNet V1SE ONNX manually"
    # Gated on Hugging Face — license acceptance cannot be scripted:
    require_model faceage_dino_fp32.onnx "gated: accept the license at huggingface.co/TrungTran/faceage_ClientScan, download, and place it in $models"
    if [ -n "$MISSING" ]; then
      echo "preflight/agevision: models still missing:$MISSING" >&2
      echo "  The agevision sidecar will not start until they are present." >&2
      exit 1
    fi
    echo "preflight/agevision: all required models present"
  '';

  waydroidFetch = pkgs.writeShellScript "preflight-waydroid-images" ''
    set -euo pipefail
    images="/var/lib/waydroid/images"
    if [ -n "$(ls -A "$images" 2>/dev/null)" ]; then
      echo "preflight/waydroid: images already present, skipping"
      exit 0
    fi
    echo "preflight/waydroid: images absent, running waydroid init (headless OTA download)..."
    ${lib.getExe config.virtualisation.waydroid.package} init
    [ -n "$(ls -A "$images" 2>/dev/null)" ] || {
      echo "preflight/waydroid: waydroid init completed but $images is still empty" >&2
      exit 1
    }
    echo "preflight/waydroid: images installed"
  '';
in {
  options.my.preflight = {
    languagetoolNgrams = lib.mkEnableOption "downloading LanguageTool ngram data into ${ngramDir} (multi-GB per language, only runs when my.features.languagetool is on)";

    ngramLanguages = lib.mkOption {
      type = lib.types.listOf (lib.types.enum (lib.attrNames ngramUrls));
      default = [ "en" ];
      description = "Languages whose ngram archives preflight downloads. en alone is ~8.9G compressed.";
    };

    agevisionModels = lib.mkEnableOption "downloading the public agevision ONNX models (YuNet + operator-pinned sources) into the agevision models directory. The gated FaceAge model is never auto-fetched; the unit fails fast with instructions instead";

    agevisionSources = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = {
        # Canonical OpenCV zoo YuNet (verified serving the exact
        # yunet_2023mar.onnx the sidecar loads).
        "yunet_2023mar.onnx" = "https://github.com/opencv/opencv_zoo/raw/main/models/face_detection_yunet/face_detection_yunet_2023mar.onnx";
      };
      description = "filename -> URL of public ONNX models to fetch. Extend with MiniFASNet V2/V1SE URLs if you have verified ones; unknown-but-required files are reported, never guessed.";
    };

    waydroidImages = lib.mkEnableOption "running headless `waydroid init` when /var/lib/waydroid/images is empty (only does anything when my.features.waydroid is on)";
  };

  config = lib.mkMerge [
    (lib.mkIf (cfg.languagetoolNgrams && config.my.features.languagetool) {
      systemd.services.preflight-lt-ngrams = {
        description = "Preflight: fetch LanguageTool ngram data (skip-if-present)";
        wantedBy = [ "multi-user.target" ];
        # LanguageTool scans the languageModel dir lazily per checked
        # language, so data landing after the JVM started is picked up
        # without a restart.
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        path = [ pkgs.curl pkgs.unzip pkgs.coreutils ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${ngramFetch}";
          TimeoutStartSec = "4h";
        };
      };
    })

    (lib.mkIf (cfg.agevisionModels && config.myPlatform.enable && config.myPlatform.ageVision.enable) {
      systemd.services.preflight-agevision-models = {
        description = "Preflight: fetch public agevision ONNX models (skip-if-present)";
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
        description = "Preflight: headless waydroid init (skip-if-present)";
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" "waydroid-container.service" ];
        wants = [ "network-online.target" ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${waydroidFetch}";
          TimeoutStartSec = "1h";
        };
      };
    })
  ];
}
