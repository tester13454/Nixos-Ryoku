{ stdenv
, lib
, fetchurl
, makeWrapper
, which
, patchelf
, patchelfUnstable
, zlib
, libGL
, glib
, libx11
, libxkbcommon
, xdg-utils
, libxrender
, fontconfig
, freetype
, systemd
, libpulseaudio
, cairo
, gdk-pixbuf
, gtk3
, pixman
, pango
, harfbuzz
, libxmu
, libxi
, libxext
, nss
, nspr
, expat
, dbus
, cups
, libdrm
, mesa
, alsa-lib
, at-spi2-core
, at-spi2-atk
, atk
, wayland
, libxcb
, libxcomposite
, libxdamage
, libxfixes
, libxrandr
, libxcursor
, libxinerama
, libxscrnsaver
, libxtst
, libxshmfence
, libxkbfile
, libxft
}:

let
  packages = [
    stdenv.cc.cc
    zlib
    glib
    libx11
    libxkbcommon
    libxmu
    libxi
    libxext
    libGL
    mesa # for libGL + DRI
    libxrender
    fontconfig
    freetype
    systemd
    libpulseaudio
    alsa-lib
    cairo
    gdk-pixbuf
    gtk3
    pixman
    pango
    harfbuzz
    nss
    nspr
    expat
    dbus
    cups
    libdrm
    at-spi2-core
    at-spi2-atk
    atk
    wayland
    libxcb
    libxcomposite
    libxdamage
    libxfixes
    libxrandr
    libxcursor
    libxinerama
    libxscrnsaver
    libxtst
    libxshmfence
    libxkbfile
    libxft
  ];
  libPath = lib.makeLibraryPath packages;
in
stdenv.mkDerivation rec {
  pname = "genymotion";
  version = "3.10.0";
  src = fetchurl {
    url = "https://dl.genymotion.com/releases/genymotion-${version}/genymotion-${version}-linux_x64.run";
    hash = "sha256-y5kkAJpRt9EOYAmgos0+X6XFPgd2z2XEtCq76vAVt8c=";
  };

  nativeBuildInputs = [
    makeWrapper
    which
    xdg-utils
    patchelfUnstable
  ];

  unpackPhase = ''
    mkdir -p phony-home $out/share/applications
    export HOME=$TMP/phony-home

    mkdir ${pname}
    echo "y" | sh $src -d ${pname}
    sourceRoot=${pname}

    # 3.10+ ships two .desktop files (genymotion-launchpad.desktop + genymotion-player.desktop)
    # 3.8 shipped genymobile-genymotion.desktop. Be tolerant of either layout.
    for desk in phony-home/.local/share/applications/*.desktop; do
      [ -e "$desk" ] || continue
      base=$(basename "$desk")
      substitute "$desk" "$out/share/applications/$base" --replace "$TMP/${pname}" "$out/libexec"
    done
    # Fallback: if for some reason no desktop was found, don't fail the build hard — just warn
    if ! ls $out/share/applications/*.desktop >/dev/null 2>&1; then
      echo "warning: no .desktop files found after substitute; listing phony-home:"
      find phony-home -type f | head -n 20 || true
    fi
  '';

  installPhase = ''
    mkdir -p $out/bin $out/libexec
    # Robustly locate the extracted genymotion dir regardless of pwd/sourceRoot nesting
    # After unpackPhase, the installer leaves the payload under $TMP/${pname}/genymotion
    # but sourceRoot makes pwd = $TMP/${pname}, so handle both.
    geny_dir=""
    if [ -d "genymotion" ] && [ -f "genymotion/genymotion" ]; then
      geny_dir="$PWD/genymotion"
    elif [ -d "$TMP/${pname}/genymotion" ] && [ -f "$TMP/${pname}/genymotion/genymotion" ]; then
      geny_dir="$TMP/${pname}/genymotion"
    elif [ -d "${pname}/genymotion" ]; then
      geny_dir="$PWD/${pname}/genymotion"
    else
      geny_dir=$(find "$TMP" -type f -name genymotion -executable 2>/dev/null | head -n1 | xargs dirname 2>/dev/null || true)
    fi

    if [ -z "$geny_dir" ] || [ ! -d "$geny_dir" ]; then
      echo "error: could not locate genymotion install dir"
      echo "pwd=$PWD TMP=$TMP pname=${pname}"
      find "$TMP" -maxdepth 4 -type d | head -n 30 || true
      ls -R "$TMP/${pname}" 2>&1 | head -n 100 || true
      ls -R . 2>&1 | head -n 100 || true
      exit 1
    fi
    echo "found genymotion dir: $geny_dir"
    mv "$geny_dir" $out/libexec/genymotion

    ln -sf $out/libexec/genymotion/genymotion $out/bin/genymotion || true
    ln -sf $out/libexec/genymotion/player $out/bin/player || true
    if [ -x $out/libexec/genymotion/gmtool ]; then
      ln -sf $out/libexec/genymotion/gmtool $out/bin/gmtool
    fi
    if [ -x $out/libexec/genymotion/genymotion-shell ]; then
      ln -sf $out/libexec/genymotion/genymotion-shell $out/bin/genymotion-shell
    fi
    if [ -x $out/libexec/genymotion/genyshell ]; then
      ln -sf $out/libexec/genymotion/genyshell $out/bin/genyshell
    fi
  '';

  fixupPhase = ''
    # Use patchelfUnstable (0.18+) which handles non-contiguous NOTE sections (qemu 3.10)
    PATCHELF=${patchelfUnstable}/bin/patchelf
    patchInterpreter() {
      $PATCHELF --set-interpreter "$(cat $NIX_CC/nix-support/dynamic-linker)" \
        "$out/libexec/genymotion/$1"
    }

    patchExecutable() {
      patchInterpreter "$1"
      wrapProgram "$out/libexec/genymotion/$1" \
        --set "LD_LIBRARY_PATH" "${libPath}" \
        --unset "QML2_IMPORT_PATH" \
        --unset "QT_PLUGIN_PATH"
    }

    patchTool() {
      $PATCHELF --set-interpreter "$(cat $NIX_CC/nix-support/dynamic-linker)" \
        "$out/libexec/genymotion/tools/$1"
      wrapProgram "$out/libexec/genymotion/tools/$1" \
        --set "LD_LIBRARY_PATH" "${libPath}"
    }

    patchExecutable genymotion
    patchExecutable player
    patchInterpreter qemu/x86_64/bin/qemu-img
    patchInterpreter qemu/x86_64/bin/qemu-system-x86_64

    patchTool adb
    patchTool aapt
    patchTool glewinfo

    rm -f $out/libexec/genymotion/libxkbcommon*
  '';

  meta = {
    description = "Fast and easy Android emulation";
    longDescription = ''
      Genymotion is a relatively fast Android emulator which comes with
      pre-configured Android (x86 with OpenGL hardware acceleration) images,
      suitable for application testing.
    '';
    homepage = "https://www.genymotion.com/";
    sourceProvenance = with lib.sourceTypes; [ binaryNativeCode ];
    license = lib.licenses.unfree;
    platforms = [ "x86_64-linux" ];
    maintainers = [ lib.maintainers.puffnfresh ];
  };
}
