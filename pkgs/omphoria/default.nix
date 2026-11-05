# pkgs/omphoria — a desktop chat client over the omp harness.
#
# The backend (app/omphoria.py) spawns one `omp --mode rpc-ui` child per
# browser session — the user picks a workspace and model, streams text /
# thinking / tool-call deltas live, and answers any extension UI
# requests from the frames. The front-end is a tiny static page served
# from the same loopback port; the runner opens it as an app-style
# window in a Chromium-based browser (--app), falling back to xdg-open.
#
# Interactive sibling of the repair harness, not its replacement:
# nix-repair runs headless with deny patterns; omphoria is user-driven
# (approvals arrive as answerable frames). The generated config denies
# the ambient desktop/browser tools (computer, browser, eval, tts,
# share, generate_image): in an RPC child nothing answers their
# permission prompts, and a passive chat client has no business
# capturing the desktop or opening tabs in the user's browser.
{
  lib,
  stdenvNoCC,
  python3,
  python3Packages,
  callPackage,
  coreutils,
  substituteAll,
  makeDesktopItem,
  copyDesktopItems,
  writeText,
  bash,
}: let
  ompPkg = callPackage ../omp { };
  pythonEnv = python3.withPackages (ps: [ ps.aiohttp ]);
in
stdenvNoCC.mkDerivation {
  pname = "omphoria";
  version = "1.0.0";

  nativeBuildInputs = [ copyDesktopItems ];
  dontUnpack = true;

  omphoriaConfig = writeText "omphoria.yml" ''
    # omphoria session overlay, passed to omp with --config.
    # Headless RPC children cannot answer permission prompts, so the
    # ambient desktop/browser tools are denied instead of silently
    # running; web search and file tools stay usable.
    tools:
      approval:
        computer: deny
        browser: deny
        eval: deny
        tts: deny
        share: deny
        generate_image: deny
  '';

  desktopItems = [
    (makeDesktopItem {
      name = "omphoria";
      desktopName = "Omphoria";
      comment = "Chat with the omp harness live (local models)";
      exec = "omphoria";
      icon = "utilities-terminal";
      categories = [ "Development" "Utility" ];
    })
  ];

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin $out/share/omphoria
    cp -r ${./app/ui} $out/share/omphoria/ui
    cp ${./app/omphoria.py} $out/share/omphoria/omphoria.py
    install -Dm0444 "$omphoriaConfig" $out/share/omphoria/omphoria.yml
    substituteAll ${./app/omphoria-runner.sh} $out/bin/omphoria
    chmod 0555 $out/bin/omphoria
    patchShebangs $out/bin/omphoria
    runHook postInstall
  '';

  inherit pythonEnv coreutils bash;
  omp = ompPkg;

  appRoot = "${placeholder "out"}/share/omphoria";

  meta = with lib; {
    description = "omphoria: live chat client over the omp agent harness (local ollama models)";
    license = licenses.mit;
    mainProgram = "omphoria";
    platforms = [ "x86_64-linux" ];
  };
}
