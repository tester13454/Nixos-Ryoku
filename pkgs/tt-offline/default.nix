{ lib
, writeShellApplication
, python3
, yt-dlp
, ffmpeg
, mpv
, spotdl
, deno
}:

let
  # The application source ships with this flake (pkgs/tt-offline/app) —
  # no external checkout, no TT_OFFLINE_SRC, no fixed $HOME path. The tree
  # lands in the store read-only; every writable file (config, cookies,
  # queue, library) is resolved by tt_config.py under TT_OFFLINE_HOME,
  # which this wrapper defaults to ~/.local/share/tt-offline. Dev runs
  # work the same against the working tree: `python cli.py` from
  # pkgs/tt-offline/app with the env unset writes next to the checkout.
  appDir = ./app;

  pythonEnv = python3.withPackages (ps: with ps; [
    click
    rich
    httpx
    playwright
    playwright-stealth
  ]);
in
writeShellApplication {
  name = "tt";

  # Everything `tt` shells out to: Python deps ride along via pythonEnv,
  # media tools on PATH. No venv, no setup.py.
  runtimeInputs = [ pythonEnv yt-dlp ffmpeg mpv spotdl deno ];

  text = ''
    export TT_OFFLINE_HOME="''${TT_OFFLINE_HOME:-$HOME/.local/share/tt-offline}"
    if [ ! -f "$TT_OFFLINE_HOME/config.json" ]; then
      mkdir -p "$TT_OFFLINE_HOME/scraper"
      cp "${appDir}/config.json" "$TT_OFFLINE_HOME/config.json"
      echo "tt: seeded default config at $TT_OFFLINE_HOME/config.json" >&2
      echo "tt: export TikTok cookies to $TT_OFFLINE_HOME/scraper/cookies.json" >&2
    fi
    exec "${pythonEnv}/bin/python" "${appDir}/cli.py" "$@"
  '';

  meta = with lib; {
    description = "Offline TikTok FYP + YouTube/Spotify music downloader (yt-dlp/Cobalt)";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "tt";
  };
}
