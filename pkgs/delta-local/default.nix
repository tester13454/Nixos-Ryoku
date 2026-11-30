# delta-local — the local, truth-first study assistant, packaged for Nix.
#
# The extension source is vendored under pkgs/delta-local/extension/ and the
# solver server under pkgs/delta-local/server/ (both kept in sync by
# pkgs/delta-local/sync.sh from the delta-local checkout). This derivation:
#
#   * patches the build-time brain defaults into the bundle, so a
#     declaratively configured machine starts with the right local model
#     endpoint (Ollama on 127.0.0.1:11434 by default),
#   * patches the build-time SOLVER defaults in too (v0.5): the loopback
#     SymPy engine that computes answers the platform has not released,
#     run as a systemd user service by modules/delta-local.nix
#     (my.features.deltaLocalSolver),
#   * installs the unpacked extension + a small CLI:
#       delta-local path    -> where the unpacked extension lives
#       delta-local pack    -> zip it for distribution
#       delta-local brain   -> probe the brain endpoint (/v1/models)
#       delta-local solver  -> run the local solver server (foreground)
#       delta-local launch  -> start the browser with the extension loaded
#
# The brain + solver defaults are DERIVATION ATTRIBUTES (not function
# arguments), so modules/delta-local.nix can override them with overrideAttrs.
{
  lib,
  stdenvNoCC,
  makeWrapper,
  coreutils,
  curl,
  jq,
  zip,
  chromium,
}:

let
  version = "0.7.12";
  # v0.7.7: the local Ollama daemon is the default brain — it needs no API
  # key, and the same model tags (gemma4:e2b / gemma4:e4b) are installed
  # there.
  defaultBrain = {
    provider = "ollama";
    baseUrl = "http://127.0.0.1:11434/v1";
    reasonerModel = "gemma4:e4b";
    classifierModel = "gemma4:e2b";
    defaultsVersion = 2;
  };
  defaultSolverPort = 20130;
  defaultSolver = {
    enabled = true;
    baseUrl = "http://127.0.0.1:${toString defaultSolverPort}";
  };
in
stdenvNoCC.mkDerivation {
  pname = "delta-local";
  inherit version;

  src = ./extension;

  dontBuild = true;

  nativeBuildInputs = [ makeWrapper ];

  # JSON strings:
  #   {"provider":"ollama","baseUrl":"...","reasonerModel":"...","classifierModel":"..."}
  #   {"enabled":true,"baseUrl":"http://127.0.0.1:20130"}
  brainDefaults = builtins.toJSON defaultBrain;
  # the CLI's `brain` probe talks to the endpoint directly — with ollama as
  # the default brain that is the local Ollama daemon, not the old gateway
  brainBaseUrl = defaultBrain.baseUrl;
  solverDefaults = builtins.toJSON defaultSolver;
  solverPort = defaultSolverPort;

  installPhase = ''
    runHook preInstall

    mkdir -p $out/share/delta-local/extension
    cp manifest.json background.js relay-core.js offscreen.html offscreen.js delta-local.js sniffer-main.js crypto-js.js $out/share/delta-local/extension/

    # bake the declaratively configured brain defaults into the bundle
    old='var BRAIN_DEFAULTS = {"provider":"ollama","baseUrl":"","reasonerModel":"","classifierModel":"","grade":"10th","defaultsVersion":2};'
    new="var BRAIN_DEFAULTS = $brainDefaults;"
    substituteInPlace $out/share/delta-local/extension/delta-local.js \
      --replace-fail "$old" "$new"

    # bake the declaratively configured solver defaults into the bundle
    oldSolver='var SOLVER_DEFAULTS = {"enabled":true,"baseUrl":"http://127.0.0.1:20130"};'
    newSolver="var SOLVER_DEFAULTS = $solverDefaults;"
    substituteInPlace $out/share/delta-local/extension/delta-local.js \
      --replace-fail "$oldSolver" "$newSolver"

    # the server script ships for reference/inspection; the runnable
    # service is the separate (python-bearing) pkgs.delta-local-solver
    mkdir -p $out/share/delta-local/server
    cp ${./server/solver_server.py} $out/share/delta-local/server/

    # keep a packed copy around for distribution
    mkdir -p $out/share/delta-local
    (cd $out/share/delta-local/extension && ${lib.getExe zip} -q -r ../delta-local-${version}.zip .)

    mkdir -p $out/bin
    cp ${./cli.sh} $out/bin/delta-local
    chmod +x $out/bin/delta-local

    runHook postInstall
  '';

  postFixup = ''
    wrapProgram $out/bin/delta-local \
      --set DELTA_LOCAL_EXTENSION_DIR "$out/share/delta-local/extension" \
      --set DELTA_LOCAL_BRAIN_BASE_URL "$brainBaseUrl" \
      --set DELTA_LOCAL_BRAIN_PROVIDER "$(echo "$brainDefaults" | ${lib.getExe jq} -r .provider)" \
      --set DELTA_LOCAL_BRAIN_REASONER "$(echo "$brainDefaults" | ${lib.getExe jq} -r .reasonerModel)" \
      --set DELTA_LOCAL_BRAIN_CLASSIFIER "$(echo "$brainDefaults" | ${lib.getExe jq} -r .classifierModel)" \
      --set DELTA_LOCAL_SOLVER_PORT "$solverPort" \
      --prefix PATH : ${lib.makeBinPath [ coreutils curl jq zip chromium ]}
  '';

  passthru = {
    extensionDir = "${placeholder "out"}/share/delta-local/extension";
  };

  meta = {
    description = "delta-local — local truth-first browser study assistant";
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
  };
}
