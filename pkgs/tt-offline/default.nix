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
    SRC="''${TT_OFFLINE_SRC:-$HOME/TT-Offline/TT-Offline}"
    if [ ! -f "$SRC/cli.py" ]; then
      echo "tt: source not found at $SRC (set TT_OFFLINE_SRC)" >&2
      exit 1
    fi
    if [ ! -f "$TT_OFFLINE_HOME/config.json" ]; then
      mkdir -p "$TT_OFFLINE_HOME/scraper"
      cp "$SRC/config.json" "$TT_OFFLINE_HOME/config.json"
      echo "tt: seeded default config at $TT_OFFLINE_HOME/config.json" >&2
      echo "tt: export TikTok cookies to $TT_OFFLINE_HOME/scraper/cookies.json" >&2
    fi
    exec python "$SRC/cli.py" "$@"
  '';

  meta = with lib; {
    description = "Offline TikTok FYP + YouTube/Spotify music downloader (yt-dlp/Cobalt)";
    license = licenses.mit;
    platforms = platforms.linux;
    maintainers = [ ];
    mainProgram = "tt";
  };
}
