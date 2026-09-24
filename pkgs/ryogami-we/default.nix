# ~/nixos/pkgs/ryogami-we — ryogami with the native Wallpaper Engine provider.
#
# Modeled on upstream nix/packages/ryoku-ryogami.nix (MIT, aethctl/Ryoku-on-NixOS)
# but building only daemon/ from a patched tree, and reusing upstream's
# wall-ui share + livewall binary via symlinks (no QML changes on our side).
# Patches live beside this file (ryogami-engine.patch); upstream input keeps
# tracking main, so a conflicting upstream change fails loudly at patch time.
{ pkgs, ryokuSrc, upstreamRyogami, livewall, waifu2x }:

let
  waifu2xModels =
    "${waifu2x}/share/waifu2x-ncnn-vulkan/models-cunet";

  runtimePath = pkgs.lib.makeBinPath [
    pkgs.coreutils
    pkgs.procps

    pkgs.ffmpeg
    pkgs.imagemagick
    pkgs.matugen

    pkgs.curl
    pkgs.inotify-tools

    pkgs.quickshell
    pkgs.linux-wallpaperengine

    waifu2x
  ];

  patchedSrc = pkgs.applyPatches {
    name = "ryogami-src-we";
    src = ryokuSrc + "/ryoku/shell/ryogami";
    patches = [ ./ryogami-engine.patch ];
  };
in

pkgs.stdenv.mkDerivation {
  pname = "ryoku-ryogami-we";
  version = "unstable+we1";

  src = patchedSrc;

  nativeBuildInputs = [
    pkgs.go
    pkgs.makeWrapper
    # engineStill/scan thumbs shell out to magick (also a runtime dep).
    pkgs.imagemagick
  ];

  postPatch = ''
    # Same NixOS path fixes as upstream (waifu2x models, radeonsi driver).
    substituteInPlace daemon/upscale.go \
      --replace-fail \
        '/usr/share/waifu2x-ncnn-vulkan/models-cunet' \
        '${waifu2xModels}'
    substituteInPlace daemon/livewall.go \
      --replace-fail \
        '/usr/lib/dri/radeonsi_drv_video.so' \
        '/run/opengl-driver/lib/dri/radeonsi_drv_video.so'
  '';

  buildPhase = ''
    runHook preBuild

    cd daemon

    export HOME="$TMPDIR"
    export GOCACHE="$TMPDIR/go-cache"
    export GOTOOLCHAIN=local
    export CGO_ENABLED=0

    go test ./...

    go build \
      -trimpath \
      -o ryogami \
      .

    cd ..

    runHook postBuild
  '';

  installPhase = ''
    runHook preInstall

    mkdir -p "$out/bin" "$out/share"

    install -Dm755 \
      daemon/ryogami \
      "$out/bin/ryogami"

    # Unchanged from upstream: wall-ui picker + livewall renderer.
    ln -s "${upstreamRyogami}/share/ryogami" "$out/share/ryogami"
    ln -s "${livewall}/bin/ryoku-livewall" "$out/bin/ryogami-live"

    wrapProgram "$out/bin/ryogami" \
      --set RYOGAMI_SHELL_QML "$out/share/ryogami/shell.qml" \
      --prefix PATH : "$out/bin:${runtimePath}"

    runHook postInstall
  '';

  meta = {
    description = "Ryogami wallpaper daemon with native Wallpaper Engine scenes";
    homepage = "https://github.com/aethctl/Ryoku-on-NixOS";
    license = pkgs.lib.licenses.mit;
    platforms = [ "x86_64-linux" ];
  };
}
