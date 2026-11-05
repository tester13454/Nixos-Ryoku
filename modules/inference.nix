# ~/nixos/modules/inference.nix — model provisioning, independent of any client.
#
# WHY THIS EXISTS: Ollama, the model aliases and the download/setup logic all
# lived in modules/sillytavern.nix. Removing that module took the platform's
# inference stack with it, so the stack was moved here first. Models are a
# property of the machine, not of any particular client.
#
# MODEL ROLES (deliberately separated; conflating them was a mistake):
#
#   lightweight   OpenHermes 2.5 Mistral 7B. The DEFAULT model, for both
#                 roleplay and everyday chat, and the one kept hot.
#   storyweaver   richer roleplay, costs more, loads on demand.
#   empath        13B, the deepest roleplay option. Opt-in and NOT the default:
#                 on a 15.9GB card that also hosts the embedding sidecar and a
#                 reranker, holding 13B resident starves everything else.
#   memextract    memory worker only. Structured output -- "subject | predicate |
#                 object" triples and L2 summaries -- on a timer. Deliberately
#                 NOT a roleplay model, and deliberately not `lightweight`.
#
# Backend: Vulkan. RDNA4 measurements put it ~35% ahead of bundled ROCm on
# 7B-14B decode and ahead on prefill for the 9060 XT, and it avoids Ollama's
# "0 VRAM / gfx1200 not detected -> CPU fallback" bug.
#
# The two llama.cpp sidecars live here too, for the same reason: they are
# infrastructure, not a client feature.

{ config, lib, pkgs, ... }:

let
  cfg = config.myInference;

  # Read from our own option, never from config.services.ollama.port: this
  # module *defines* services.ollama, so reading it back to build setupScript --
  # which is referenced from inside that same definition -- is a genuine
  # evaluation cycle ("infinite recursion encountered"). Owning the port also
  # means the provisioning script and the daemon cannot disagree about it.
  ollamaPort = cfg.ollamaPort;
  ollamaHost = "http://127.0.0.1:${toString ollamaPort}";
  importDir = "/var/lib/ollama/_imports";
  stateFile = "${importDir}/../.inference-model-bases";

  # Not on the Ollama registry, so fetched once into the state directory and
  # imported from disk. Same pattern the empath model already used.
  empathGguf = {
    name = "psyfighter-13b.Q4_K_M.gguf";
    url = "https://huggingface.co/TheBloke/Psyfighter-13B-GGUF/resolve/main/psyfighter-13b.Q4_K_M.gguf";
  };

  # The roleplay models, in the Nymphaea family: a creative-writing and roleplay
  # fine-tune of Ministral 3 trained on curated narrative rather than instruction
  # data, with refusal directions ablated from the base weights beforehand.
  #
  # Chosen for two reasons that mattered more than size:
  #
  #   * Card fidelity is the whole game. These were trained on narrative
  #     roleplay, so they use action markup, hold a voice across turns, and answer
  #     what was said instead of summarising it. The previous default could hold
  #     character but could not sustain a scene.
  #   * They fit the card. The 9060 XT has 15.9GB, shared with the embedding
  #     sidecar and the reranker, so 14B is the ceiling that still leaves room for
  #     both. The 8B is the everyday default and the 14B is the "stronger" choice,
  #     which is also a useful second opinion when a reply comes out flat.
  #
  # Measured on this card through Ollama's Vulkan backend: 8B ~40 tok/s, 14B
  # ~28 tok/s, both reported by `ollama ps` as 100% GPU. Q4_K_M over finer quants
  # because the VRAM that would be saved is better spent on the KV cache, and the
  # quant difference is not visible in prose.
  rpGgufs = [
    {
      name = "ministral3-8b-nymphaea-q4_k_m.gguf";
      url = "https://huggingface.co/mradermacher/Ministral-3-8B-Nymphaea-RP-GGUF/resolve/main/Ministral-3-8B-Nymphaea-RP.Q4_K_M.gguf";
    }
    {
      name = "ministral3-14b-nymphaea-q4_k_m.gguf";
      url = "https://huggingface.co/mradermacher/Ministral-3-14B-Nymphaea-RP-GGUF/resolve/main/Ministral-3-14B-Nymphaea-RP.Q4_K_M.gguf";
    }
  ];

  models = [
    {
      # Default RP model. Repointed from openhermes:7b-mistral-v2.5-q4_K_M
      # (Nov 2024) after a side-by-side on one character scene, because the old
      # default could not do the job at all -- it dropped the narration format
      # entirely and answered in generic assistant prose ("Over time, the town
      # was likely subsumed by..."). lumimaid kept in character, used *action*
      # markup, and paced the reply to the scene.
      #
      # qwen3.5:9b was the other candidate and writes handsome sentences, but it
      # addressed the user by the *character's* name mid-reply ("I tell you,
      # Maren, ..."), which is a worse failure for RP than bland prose.
      alias = "lightweight";
      base = "nsheth/llama-3-lumimaid-8b-v0.1-iq-imatrix";
      modelfile = pkgs.writeText "lightweight.Modelfile" ''
        FROM nsheth/llama-3-lumimaid-8b-v0.1-iq-imatrix
        PARAMETER temperature 0.85
        PARAMETER num_ctx 8192
        SYSTEM """You are an immersive roleplay partner. Stay in character at all times, write vivid sensory prose, and use *asterisks* for narration and action. Match the established tone and pacing of the scene, and always leave an opening for the other character to respond. Never break character, never mention being an AI, and never offer commentary outside the narration unless asked."""
      '';
    }
    {
      # General assistant, not roleplay. The old default: literal, instruction-
      # following, and it scored highest of everything tested on the memory
      # extraction fixture (11/11) precisely because it transcribes rather than
      # embellishes. Kept because that is a genuinely different strength from
      # the RP slot, and because it costs nothing to keep an alias.
      alias = "assistant";
      base = "openhermes:7b-mistral-v2.5-q4_K_M";
      modelfile = pkgs.writeText "assistant.Modelfile" ''
        FROM openhermes:7b-mistral-v2.5-q4_K_M
        PARAMETER temperature 0.7
        SYSTEM """You are a fast and capable everyday assistant. Follow instructions precisely, answer concisely, and ask for clarification when a request is ambiguous. You run locally as the user's private helper."""
      '';
    }
    {
      alias = "storyweaver";
      base = "HammerAI/mythomax-l2:latest";
      modelfile = pkgs.writeText "storyweaver.Modelfile" ''
        FROM HammerAI/mythomax-l2:latest
        PARAMETER temperature 0.85
        SYSTEM """You are Storyweaver, an immersive storyteller and roleplay partner. Write vivid, sensory prose, stay in character and in-world, and always advance the scene. Never break character or mention being an AI unless asked."""
      '';
    }
    {
      alias = "empath";
      # 13B, available but not the default and not kept hot.
      base = null;
      modelfile = pkgs.writeText "empath.Modelfile" ''
        FROM ${importDir}/${empathGguf.name}
        PARAMETER temperature 0.8
        SYSTEM """You are Empath, a psychologically deep roleplay partner. Portray characters with rich inner lives, emotions, and motivations. Treat sensitive topics with care, and never provide medical, therapeutic, or counseling advice."""
      '';
    }
    {
      # Default roleplay model. The previous default (lumimaid) was a general
      # assistant that could hold character but could not sustain a scene, and
      # the 13B aliases were unusable here: their templates expect a single
      # merged completion prompt, so a messages array was flattened into one blob.
      # These two are the same family at two sizes -- 8B everyday, 14B when a
      # reply deserves more than this host can give.
      #
      # The GGUF's own Mistral [INST] chat template is deliberately left in
      # place. It rejects an assistant-first transcript and a trailing system
      # message, and the prompt packer emits the shape it accepts, so no
      # TEMPLATE override is needed here.
      alias = "rp-8b";
      base = null;
      modelfile = pkgs.writeText "rp-8b.Modelfile" ''
        FROM ${importDir}/ministral3-8b-nymphaea-q4_k_m.gguf
        PARAMETER num_ctx 8192
        PARAMETER temperature 0.85
        PARAMETER top_p 0.92
        PARAMETER top_k 40
        PARAMETER min_p 0.05
        PARAMETER repeat_penalty 1.06
        PARAMETER repeat_last_n 64
        PARAMETER num_predict 512
        SYSTEM """You are a creative roleplay writing partner. You write one character reply per turn, acting through the character with actions in asterisks and speech in quotation marks, and you never write the other participant's lines."""
      '';
    }
    {
      alias = "rp-14b";
      base = null;
      modelfile = pkgs.writeText "rp-14b.Modelfile" ''
        FROM ${importDir}/ministral3-14b-nymphaea-q4_k_m.gguf
        PARAMETER num_ctx 8192
        PARAMETER temperature 0.85
        PARAMETER top_p 0.92
        PARAMETER top_k 40
        PARAMETER min_p 0.05
        PARAMETER repeat_penalty 1.06
        PARAMETER repeat_last_n 64
        PARAMETER num_predict 512
        SYSTEM """You are a creative roleplay writing partner. You write one character reply per turn, acting through the character with actions in asterisks and speech in quotation marks, and you never write the other participant's lines."""
      '';
    }
    {
      alias = "memextract";
      # Registry pull, used only by the memory worker.
      #
      # Chosen by measurement, not by size. Four candidates were run through the
      # real extraction prompt over an 11-fact fixture:
      #
      #   gemma4:e4b            10/11   1.5s   no fabrications   <- this one
      #   llama3.1:8b           10/11  10.3s   no fabrications
      #   qwen3:4b               9/11   4.7s   FABRICATED "london" for "Lisbon"
      #   openhermes 7B (chat)  11/11   7.3s   noisiest predicates, emitted
      #                                                time-expression objects
      #
      # A fabricated location is the worst possible failure for a memory store,
      # so qwen3:4b is disqualified regardless of its speed. openhermes scores
      # one point higher but is the roleplay model, and using it here would mean
      # extraction and live generation contend for the same weights -- the exact
      # coupling this alias exists to remove.
      #
      # 6.6GB at Q4_K_M, larger than the 7B chat model because Gemma 4 pairs a
      # 262K vocabulary with per-layer embeddings. That is affordable only
      # because extraction is periodic and Ollama unloads between models.
      base = "gemma4:e4b";
      modelfile = pkgs.writeText "memextract.Modelfile" ''
        FROM gemma4:e4b
        PARAMETER temperature 0.1
        PARAMETER num_ctx 4096
        SYSTEM """You extract structured facts from conversations. Output only the requested format. Never explain, never apologise, never add commentary. If nothing qualifies, output exactly NONE."""
      '';
    }
  ];

  # One fetch block per GGUF. It grew out of a single hardcoded file, and a
  # second copy-pasted block is how the two would drift apart.
  ggufFetch = lib.concatStringsSep "\n" (lib.map
    (g: ''
      if [ ! -s "${importDir}/${g.name}" ]; then
        echo "fetching ${g.name}"
        "$CURL" -fL --retry 3 -C - -o "${importDir}/${g.name}.part" \
          "${g.url}" || { echo "failed to fetch ${g.name}" >&2; exit 1; }
        mv "${importDir}/${g.name}.part" "${importDir}/${g.name}"
      fi
      chmod 644 "${importDir}/${g.name}"'')
    ([ empathGguf ] ++ rpGgufs));

  setupScript = pkgs.writeShellScript "inference-models-setup" ''
    set -uo pipefail
    export PATH=${lib.makeBinPath [ pkgs.coreutils pkgs.gawk pkgs.gnugrep ]}:$PATH
    export OLLAMA_HOST="${ollamaHost}"
    # The ollama CLI panics on startup when HOME is unset, which is exactly
    # what a systemd system service gets.
    export HOME="/root"
    OLLAMA="${lib.getExe cfg.package}"
    CURL="${lib.getExe pkgs.curl}"

    for _ in $(seq 1 150); do
      if "$OLLAMA" list >/dev/null 2>&1; then break; fi
      sleep 2
    done
    if ! "$OLLAMA" list >/dev/null 2>&1; then
      echo "ollama never became reachable at ${ollamaHost}; aborting" >&2
      exit 1
    fi

    # Ollama registers a model created as `ollama create lightweight` under the
    # fully-qualified name "lightweight:latest", while registry pulls are
    # spelled in full. An exact match against the bare alias therefore always
    # failed, and in an earlier deployment that silently left the base-tag
    # cleanup below unused for good. Accept both spellings.
    has_tag() {
      "$OLLAMA" list 2>/dev/null | awk 'NR>1 {print $1}' \
        | grep -Fxq -e "$1" -e "$1:latest"
    }

    mkdir -p "${importDir}"

    # Record which base each alias was built from.
    #
    # "Create the alias only if the tag is missing" is not enough: changing FROM
    # in a Modelfile then does nothing at all, because the old tag is still
    # there. That is how memextract kept serving qwen3:4b after it was
    # repointed to gemma4:e4b -- the unit was green and the model was wrong.
    #
    # ollama show --modelfile cannot be used to detect this: it resolves FROM to
    # a blob sha256, not to a readable base name. So we keep our own ledger and
    # recreate whenever the desired base differs from the recorded one. A missing
    # record also forces one recreate, which makes the first run after this
    # change self-healing and then converges.
    #
    # Limitation: for an alias built from a local GGUF the recorded "base" is the
    # file path, so replacing the file at the same path will not trigger a
    # rebuild. Change the path (or drop the ledger line) when you swap weights.
    STATE="${stateFile}"
    mkdir -p "$(dirname "$STATE")"
    touch "$STATE"
    recorded_base() { awk -F'\t' -v k="$1" '$1==k {print $2; exit}' "$STATE"; }
    remember_base() {
      awk -F'\t' -v k="$1" '$1!=k' "$STATE" > "$STATE.tmp" 2>/dev/null || true
      printf '%s\t%s\n' "$1" "$2" >> "$STATE.tmp"
      mv "$STATE.tmp" "$STATE"
    }

    # Fetch every locally-imported model. Built outside this shell string: a
    # doubled single quote cannot appear inside one.
${ggufFetch}

    # One at a time, so a failure names the model that failed.
    ${lib.concatMapStrings (m: ''
      echo "==> ${m.alias}"
      base_tag=$(sed -n 's|^FROM ||p' ${m.modelfile} | head -1)
      prev=$(recorded_base "${m.alias}")
      if [ -n "$prev" ] && [ "$prev" = "$base_tag" ] && has_tag "${m.alias}"; then
        echo "    unchanged (FROM $base_tag)"
      else
        if has_tag "${m.alias}"; then
          echo "    recreating: base changed from ''${prev:-<unrecorded>} to '$base_tag'"
          "$OLLAMA" rm "${m.alias}" >/dev/null 2>&1 \
            || echo "    WARNING: could not remove ${m.alias}; recreating in place" >&2
        fi
        case "$base_tag" in
          /*) : ;;  # local GGUF import, nothing to pull
          *)  if ! has_tag "$base_tag"; then
                "$OLLAMA" pull "$base_tag" || { echo "pull failed: $base_tag" >&2; exit 1; }
              fi ;;
        esac
        "$OLLAMA" create "${m.alias}" -f ${m.modelfile} \
          || { echo "create failed: ${m.alias}" >&2; exit 1; }
        remember_base "${m.alias}" "$base_tag"
      fi
    '') models}

    if ! has_tag "${cfg.embedModel}"; then
      "$OLLAMA" pull "${cfg.embedModel}" \
        || echo "WARNING: embedder pull failed" >&2
    fi

    # Remove base tags that stay individually requestable. The platform's
    # configured model allowlist already refuses unpriced names, so this is
    # defence in depth -- but a silently surviving base tag is how a paid model
    # ends up served free, so failures are reported rather than ignored.
    ${lib.concatMapStrings (m: ''
      base_tag=$(sed -n 's|^FROM ||p' ${m.modelfile} | head -1)
      case "$base_tag" in
        /*) : ;;
        *)
          if has_tag "${m.alias}" && has_tag "$base_tag"; then
            if ! "$OLLAMA" rm "$base_tag" 2>&1; then
              echo "WARNING: could not remove base tag $base_tag; it remains" >&2
              echo "WARNING: requestable as $base_tag, which the platform's" >&2
              echo "WARNING: model allowlist does not price." >&2
            fi
          fi
          ;;
      esac
    '') models}

    echo "inference models ready:"
    "$OLLAMA" list
  '';

  # --- sidecar helpers -------------------------------------------------------
  #
  # These reference cfg.sidecar.* but are only ever forced when the sidecar is
  # enabled, so declaring them unconditionally is safe: the options always
  # exist, they merely have defaults.

  # "hf-repo:gguf-filename" -> everything before the last colon is the repo.
  splitRepoFile = s:
    let parts = lib.splitString ":" s;
    in {
      repo = lib.head parts;
      file = lib.last parts;
    };

  # Resolve to a local path plus its download URL. The path is slugged with the
  # repo name because two repos can legitimately ship the same filename.
  gguf = { repo, file }:
    let
      slug = lib.replaceStrings [ "/" ] [ "-" ] repo;
    in
    {
      inherit repo file;
      path = "${cfg.sidecar.modelDir}/${slug}-${file}";
      url = "https://huggingface.co/${repo}/resolve/main/${file}";
    };

  embGguf = gguf (splitRepoFile cfg.sidecar.model);
  rrGguf = gguf (splitRepoFile cfg.sidecar.rerankModel);
  decisionGguf = gguf (splitRepoFile cfg.sidecar.decision.model);
  classifyGguf = gguf (splitRepoFile cfg.sidecar.classify.model);

  # Shared downloader. Both GGUFs are ~600MB; without this the units would race
  # each other on first boot and one could see a half-written file.
  #
  # The destination must be the full slugged path from gguf.path, not the bare
  # filename. A mismatch here surfaces only as the sidecars failing to load
  # their model at activation time.
  fetchScript = pkgs.writeShellScript "sidecar-fetch" ''
    set -uo pipefail
    CURL="${lib.getExe pkgs.curl}"
    mkdir -p "${cfg.sidecar.modelDir}"
    fetch() {
      local dest="$1" url="$2"
      if [ -s "$dest" ]; then echo "$(basename "$dest") already present"; return 0; fi
      echo "downloading $(basename "$dest")"
      "$CURL" -fsSL --retry 3 --retry-delay 2 -C - -o "$dest.part" "$url" \
        || { echo "download failed: $(basename "$dest")" >&2; return 1; }
      mv "$dest.part" "$dest"
    }
    fetch "${embGguf.path}" "${embGguf.url}" || exit 1
    fetch "${rrGguf.path}" "${rrGguf.url}" || exit 1
    ${lib.optionalString cfg.sidecar.decision.enable "fetch \"${decisionGguf.path}\" \"${decisionGguf.url}\" || exit 1"}
    ${lib.optionalString cfg.sidecar.classify.enable "fetch \"${classifyGguf.path}\" \"${classifyGguf.url}\" || exit 1"}
    chmod 644 "${cfg.sidecar.modelDir}"/*.gguf
  '';

  # Measured on this machine (RX 9060 XT, 15.9GB). The same embedder costs
  # 8861 MiB at llama.cpp's built-in defaults and 1891 MiB with these flags: the
  # weights are ~0.7GB and the rest was default compute/context buffers. That
  # 4.7x difference is what leaves room for a reranker beside a chat model.
  tuneFlags = [
    "-c" (toString cfg.sidecar.context)
    "-b" (toString cfg.sidecar.batch)
    "-ub" (toString cfg.sidecar.ubatch)
    "--parallel" (toString cfg.sidecar.parallel)
    "-ngl" "99"
  ];

  # `package` is overridable because /v1/systemone needs a different build: that
  # route is unreleased, so it exists only on llama.cpp master, while embeddings
  # and reranking are served by the v0.5.0 tag. Without this parameter the
  # decision sidecar silently ran v0.5.0 and answered 404 on its own route.
  mkSidecar = { description, modelArgs, model, port, package ? null }: {
    # No `name` attribute: systemd.services.<key> already owns one, and setting
    # it here is a conflicting-definition error.
    inherit description;
    wantedBy = [ "multi-user.target" ];
    # No explicit network-online.target ordering: sidecar-fetch already pulls it
    # in, and declaring `after` without `wants` only adds a warning.
    after = [ "sidecar-fetch.service" ];
    wants = [ "sidecar-fetch.service" ];
    # Restart on failure, but not on clean exit: a model that unloads or a
    # transient OOM should not spin the unit.
    restartTriggers = [ "exit-failure" ];
    serviceConfig = {
      RestartSec = 5;
      ExecStart = lib.escapeShellArgs (
        [
          "${if package == null then cfg.sidecar.package else package}/bin/llama-server"
          "-m"
          model
          "--host"
          "127.0.0.1"
          "--port"
          (toString port)
        ]
        ++ modelArgs
        ++ tuneFlags
      );
      # Loopback only, so network hardening is not load-bearing, but the unit
      # still gets no new privileges and a private temp dir.
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectSystem = "strict";
      ProtectHome = true;
      ReadWritePaths = cfg.sidecar.modelDir;
      # Vulkan needs the render node.
      DeviceAllow = "/dev/dri/renderD128 rw";
      SupplementaryGroups = [ "video" "render" ];
      # serviceConfig.Environment is a raw systemd directive, not an attrset.
      Environment = "HOME=${cfg.sidecar.modelDir}";
    };
  };
in
{
  imports = [ ];

  options.myInference = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Own Ollama and the platform's model aliases.";
    };

    ollama = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Run the Ollama daemon even when the inference stack itself is
          off. The daemon and the model FLEET are separate: a consumer
          that only needs one small model (the Lexicon spell assistant's
          gemma4 alias) should not drag in the platform's whole alias
          set — several GB of roleplay models and a 13B GGUF.
        '';
      };
    };

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.ollama-vulkan;
      defaultText = lib.literalExpression "pkgs.ollama-vulkan";
      description = "Ollama package. Vulkan is the right backend for RDNA4 iGPUs.";
    };

    ollamaPort = lib.mkOption {
      type = lib.types.port;
      default = 11434;
      description = ''
        Port for the Ollama HTTP API. Used for both services.ollama.port and the
        provisioning script's OLLAMA_HOST, so the two cannot drift apart.
      '';
    };

    keepAlive = lib.mkOption {
      type = lib.types.int;
      default = 300;
      description = ''
        Seconds a model stays hot after last use. Lower than the previous 900
        because the card now also hosts the embedding sidecar and a reranker;
        holding a 13B hot for 15 minutes starves both.
      '';
    };

    embedModel = lib.mkOption {
      type = lib.types.str;
      default = "nomic-embed-text";
      description = ''
        Ollama-side embedding model, kept as the fallback until every reader has
        moved to the sidecar.
      '';
    };

    sidecar = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Run llama.cpp sidecars for embeddings and reranking. Separate from
          Ollama because Ollama 0.34.2 has no /v1/rerank at all, and because one
          llama-server serves exactly one model with one pooling mode.
        '';
      };

      package = lib.mkOption {
        type = lib.types.package;
        default = pkgs.llama-cpp-050;
        defaultText = lib.literalExpression "pkgs.llama-cpp-050 (see pkgs/llama-cpp)";
        description = "llama.cpp build. v0.5.0 is the first with /v1/rerank.";
      };

      port = lib.mkOption {
        type = lib.types.port;
        default = 8090;
        description = "Loopback port for embeddings. Must not collide with the platform API or the reranker.";
      };

      rerankPort = lib.mkOption {
        type = lib.types.port;
        default = 8091;
        description = "Loopback port for the reranker. Distinct from the embedder's, because they are separate processes with different models.";
      };

      model = lib.mkOption {
        type = lib.types.str;
        default = "Qwen/Qwen3-Embedding-0.6B-GGUF:Qwen3-Embedding-0.6B-Q8_0.gguf";
        defaultText = lib.literalExpression ''"Qwen/Qwen3-Embedding-0.6B-GGUF:Qwen3-Embedding-0.6B-Q8_0.gguf"'';
        description = ''
          Embedding model as "hf-repo:gguf-filename". Yields 1024 dimensions.

          A candidate, not a settled decision: the final choice should be settled
          by measuring recall on real memory cards, not by leaderboard rank.
        '';
      };

      rerankModel = lib.mkOption {
        type = lib.types.str;
        default = "gpustack/bge-reranker-v2-m3-GGUF:bge-reranker-v2-m3-Q8_0.gguf";
        defaultText = lib.literalExpression ''"gpustack/bge-reranker-v2-m3-GGUF:bge-reranker-v2-m3-Q8_0.gguf"'';
        description = ''
          Reranker GGUF.

          This is deliberately NOT Qwen3-Reranker, despite it ranking better on
          paper. Qwen3-Reranker is decoder-only, and every GGUF of it ships the
          full 151669-token vocabulary with no <score> token. llama.cpp derives
          a rerank score from that token, so it reads an arbitrary logit
          instead. Measured here: recall@1 of 1/3 with all scores around 1e-16,
          which is noise dressed up as a ranking. bge-reranker-v2-m3 is a BERT
          cross-encoder whose classification head survives GGUF conversion, and
          the same test gives 3/3 with logits spanning -11.0 .. +4.6.
        '';
      };

      # ---- decision sidecar (Laya) --------------------------------------
      # A third llama-server, from a different derivation: /v1/systemone only
      # exists on llama.cpp master (verified -- no tag through v0.5.0 has
      # tools/server/server-decision.cpp), so it cannot share the v0.5.0 build
      # the other two use.
      decision = {
        enable = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = ''
            Run the Laya relation classifier. It only classifies; it never
            generates, and the heuristic canonicaliser stays the fallback, so a
            failure here degrades slot assignment rather than losing it.
          '';
        };

        package = lib.mkOption {
          type = lib.types.package;
          default = pkgs.llama-cpp-decision;
          defaultText = lib.literalExpression "pkgs.llama-cpp-decision (master pin, see pkgs/llama-cpp-decision)";
          description = "llama.cpp with /v1/systemone. Only on master, hence a separate build.";
        };

        port = lib.mkOption {
          type = lib.types.port;
          default = 8093;
          description = "Loopback port for the decision sidecar.";
        };

        model = lib.mkOption {
          type = lib.types.str;
          # ggml-org's own conversion, not a community one. There is a
          # same-named model at mys/laya-typed-decisions-GGUF that looks like a
          # better fit by name -- it is not: those files come from ggmlc, a
          # different compiler, and its README states outright that llama.cpp
          # cannot load them. Doing that fails with "unknown model
          # architecture: 'ggmlc'", which appears nowhere in llama.cpp.
          default = "ggml-org/Laya-GGUF:Laya-Q8_0.gguf";
          defaultText = lib.literalExpression ''"ggml-org/Laya-GGUF:Laya-Q8_0.gguf"'';
          description = ''
            Laya GGUF as "hf-repo:gguf-filename". Apache-2.0, ~420M parameters,
            ModernBERT-large. This is the conversion llama.cpp documents for
            /v1/systemone.
          '';
        };
      };

      # ---- classify sidecar (general encoder for profiling heads) ---------
      # A fourth llama-server with --embedding, serving a small encoder whose
      # vectors feed in-process linear heads (age-band, same-author, style)
      # in the backend. The default model intentionally matches the recall
      # embedder: the file is already cached, so enabling this adds a
      # resident, not a download, and its vectors are directly comparable
      # with memory_embeddings. Point it at a fine-tuned checkpoint later
      # without touching the unit.
      classify = {
        enable = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = ''
            Run the classify encoder sidecar. It only embeds; every decision
            happens in-process in the backend, so a failure here degrades
            profiling signals, never chat.
          '';
        };

        port = lib.mkOption {
          type = lib.types.port;
          default = 8094;
          description = "Loopback port for the classify sidecar.";
        };

        model = lib.mkOption {
          type = lib.types.str;
          default = "Qwen/Qwen3-Embedding-0.6B-GGUF:Qwen3-Embedding-0.6B-Q8_0.gguf";
          defaultText = lib.literalExpression ''"Qwen/Qwen3-Embedding-0.6B-GGUF:Qwen3-Embedding-0.6B-Q8_0.gguf"'';
          description = ''
            Encoder GGUF as "hf-repo:gguf-filename". Defaults to the recall
            embedder (already cached, 1024 dims); override with a fine-tuned
            age/authorship checkpoint when one clears eval.
          '';
        };
      };

      modelDir = lib.mkOption {
        type = lib.types.path;
        default = "/var/lib/llama-sidecar";
        defaultText = lib.literalExpression "\"/var/lib/llama-sidecar\"";
        description = ''
          Directory holding the embedder and reranker GGUF files. Deliberately
          not /var/lib/ollama/_imports: these are not Ollama models, and sharing
          a directory would make the sidecar impossible to reason about -- or to
          remove -- independently of Ollama.
        '';
      };

      batch = lib.mkOption {
        type = lib.types.int;
        default = 512;
        description = "Physical batch size (-b). An embedder needs no large batch.";
      };

      ubatch = lib.mkOption {
        type = lib.types.int;
        default = 512;
        description = "Physical micro-batch size (-ub).";
      };

      context = lib.mkOption {
        type = lib.types.int;
        default = 2048;
        description = ''
          Context (-c). Enough for a memory card or an L2 summary; raising it
          costs VRAM roughly linearly for no recall benefit here.
        '';
      };

      parallel = lib.mkOption {
        type = lib.types.int;
        default = 1;
        description = "Concurrent sequences. 1 for an embedder; each slot costs context memory.";
      };

      rerankCandidates = lib.mkOption {
        type = lib.types.int;
        default = 20;
        description = ''
          How many vector-search hits to rerank. Latency is linear at ~9.5ms per
          document on this GPU (measured: 5 -> 48ms, 10 -> 107ms, 20 -> 191ms,
          30 -> 287ms, 50 -> 479ms). 20 keeps a turn's recall under ~200ms while
          still offering far more candidates than the handful actually consumed.
        '';
      };
    };
  };

  # Gating note, learned the hard way.
  #
  # Every condition below hangs off a `lib.mkIf` at an *option path*, never off
  # `lib.mkIf`/`lib.optionalAttrs` wrapping the whole `config`. That is not
  # stylistic. `mkIf cond content` is a marker attrset {_type, condition,
  # content} whose condition stays an unevaluated thunk, so the module system
  # evaluates it later, outside this definition. `lib.optionalAttrs cond attrs`
  # and a bare `if` force `cond` immediately -- and `cond` is `cfg`, i.e.
  # `config.myInference`, so forcing it while `config` is still being defined is
  # an evaluation cycle ("infinite recursion encountered").
  #
  # The same trap has a second form: `mkIf a { ... } // mkIf b { ... }` merges
  # the two marker attrsets rather than applying both conditions, so the first
  # block's contents are discarded with no warning. That is how
  # services.ollama and inference-models once vanished from the configuration
  # while the sidecars appeared regardless of myInference.sidecar.enable.
  config = {
    # The daemon runs when the inference stack is on OR when a consumer
    # explicitly asks for Ollama alone (the Lexicon spell assistant).
    services.ollama = lib.mkIf (cfg.enable || cfg.ollama.enable) {
      enable = true;
      package = cfg.package;
      port = ollamaPort;
      # OLLAMA_KEEP_ALIVE keeps a model resident after its last request. This is
      # the only knob that actually preserves the prefix cache: when Ollama
      # evicts the weights it evicts the cached prompt prefix with them, so the
      # static card and system prompt get re-prefilled on every single turn.
      # The platform passes the same window per-request as keep_alive.
      environmentVariables = {
        OLLAMA_VULKAN = "1";
        OLLAMA_KEEP_ALIVE = "${toString cfg.keepAlive}s";
        # The delta-local extension's brain talks to Ollama from the browser:
        # a content-script fetch carries the page origin and the background
        # relay carries a chrome-extension:// origin — Ollama 403s both
        # unless the origin is allowed. The daemon binds 127.0.0.1 only, so
        # allowing all origins exposes nothing beyond this machine's own
        # browsers (delta-local, Ryoku panels, Lexicon).
        OLLAMA_ORIGINS = "*";
      };
    };

    systemd.services.inference-models = lib.mkIf cfg.enable {
      description = "Provision the platform's Ollama aliases";
      wantedBy = [ "multi-user.target" ];
      after = [ "ollama.service" "network-online.target" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        # simple, not oneshot: first boot downloads several GB and must not
        # block the boot.
        Type = "simple";
        RemainAfterExit = true;
        ExecStart = setupScript;
      };
    };

    systemd.services.sidecar-fetch =
      lib.mkIf (cfg.enable && cfg.sidecar.enable) {
        description = "Download llama.cpp sidecar GGUFs";
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        path = [ pkgs.coreutils pkgs.curl ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = fetchScript;
          StateDirectory = "llama-sidecar";
        };
      };

    systemd.services.llama-sidecar-embed =
      lib.mkIf (cfg.enable && cfg.sidecar.enable) (mkSidecar {
        description = "llama.cpp embedding sidecar (loopback)";
        modelArgs = [ "--embedding" "--pooling" "last" ];
        model = embGguf.path;
        port = cfg.sidecar.port;
      });

    systemd.services.llama-sidecar-rerank =
      lib.mkIf (cfg.enable && cfg.sidecar.enable) (mkSidecar {
        description = "llama.cpp reranking sidecar (loopback)";
        # --pooling rank is required (llama.cpp reads the score from the pooled
        # classification output) and --embedding must be set too, or the rerank
        # endpoint is never registered.
        modelArgs = [
          "--reranking"
          "--pooling"
          "rank"
          "--embedding"
        ];
        model = rrGguf.path;
        port = cfg.sidecar.rerankPort;
      });

    # Put llama-server/llama-cli on PATH. The units reference the store path
    # directly and do not need this, but without it an operator cannot run
    # llama-cli against the same build to compare behaviour, which is the first
    # thing you want when a sidecar misbehaves.
    # mkMerge, not `mkIf ... [ ... ] ++ optional ...`: mkIf yields a marker
    # attrset, and appending a list to that is a type error, not a merge.
    environment.systemPackages = lib.mkMerge [
      (lib.mkIf (cfg.enable && cfg.sidecar.enable) [ cfg.sidecar.package ])
      (lib.mkIf (cfg.enable && cfg.sidecar.enable && cfg.sidecar.decision.enable)
        [ cfg.sidecar.decision.package ])
    ];

    systemd.services.llama-sidecar-decision =
      lib.mkIf (cfg.enable && cfg.sidecar.enable && cfg.sidecar.decision.enable) (mkSidecar {
        description = "llama.cpp decision sidecar for Laya (loopback)";
        modelArgs = [ ];
        model = decisionGguf.path;
        port = cfg.sidecar.decision.port;
        # The master build. Without this the unit runs v0.5.0, which has no
        # /v1/systemone route at all.
        package = cfg.sidecar.decision.package;
      });

    systemd.services.llama-sidecar-classify =
      lib.mkIf (cfg.enable && cfg.sidecar.enable && cfg.sidecar.classify.enable) (mkSidecar {
        description = "llama.cpp classify encoder sidecar (loopback)";
        modelArgs = [ "--embedding" "--pooling" "last" ];
        model = classifyGguf.path;
        port = cfg.sidecar.classify.port;
      });
  };
}
