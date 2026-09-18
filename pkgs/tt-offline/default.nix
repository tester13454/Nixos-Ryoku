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
  # Live checkout — wrapper reads it at *runtime*, so editing ~/TT-Offline
  # takes effect immediately with no rebuild. (A flawless Nix build would bake
  # the source into /nix/store, but pure evaluation forbids absolute paths
  # outside the flake; override with TT_OFFLINE_SRC if the checkout moves.)
  srcDir = "/home/mst/TT-Offline/TT-Offline";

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
    SRC="''${TT_OFFLINE_SRC:-${srcDir}}"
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
