{ lib
, buildNpmPackage
, fetchurl
, electron
, makeWrapper
, runCommand
, jq
, moreutils
}:

let
  version = "1.0.0";

  src = fetchurl {
    url = "https://gitlab.com/linuxbombay/tiktok/application/-/archive/${version}/application-${version}.tar.bz2";
    sha256 = "sha256-totW2tPN/gIQweTzeNs7gafC0Ior+XGZtioAgSxtX1A=";
  };

  # Upstream tarball has no package-lock.json. We provide a prod-only lock
  # (stripped devDependencies) at ./package-lock.json and patch src to include it.
  # To regenerate after version bump:
  #   1. nix run nixpkgs#prefetch-npm-deps -- ./package-lock.json
  #   2. Or: tar -xjf src; cp ./package-lock.json ./; jq 'del(.devDependencies)' package.json | sponge package.json; npm install --package-lock-only; prefetch-npm-deps package-lock.json
  patchedSrc = runCommand "tiktok-desktop-src-${version}" {} ''
    mkdir -p $out
    tar -xjf ${src} -C $out --strip-components=1
    cp ${./package-lock.json} $out/package-lock.json
    ${lib.getExe jq} 'del(.devDependencies)' $out/package.json | ${moreutils}/bin/sponge $out/package.json
  '';
in
buildNpmPackage {
  pname = "tiktok-desktop";
  inherit version;
  src = patchedSrc;

  # Hash of npmDeps produced from patchedSrc's package-lock.json (prod-only)
  # Update with: prefetch-npm-deps ./package-lock.json
  npmDepsHash = "sha256-Qh1EwO+1pi19GG/ldsaga6tZL/riDW+OvJ+p6GpsXKM=";

  # No build script (just electron main.js); npm install is enough
  dontNpmBuild = true;
  makeCacheWritable = true;

  nativeBuildInputs = [ makeWrapper moreutils ];

  # Avoid fetching electron binary via npm (we use nixpkgs electron)
  env.ELECTRON_SKIP_BINARY_DOWNLOAD = "1";

  installPhase = ''
    runHook preInstall

    # Copy only runtime files (avoid build artifacts / dev cruft)
    mkdir -p $out/opt/tiktok-desktop
    cp main.js preload.js package.json $out/opt/tiktok-desktop/
    cp -r libsplash libadblock node_modules serverhost.json $out/opt/tiktok-desktop/ || true
    cp -r tiktok.svg tiktok.desktop $out/opt/tiktok-desktop/ || true
    cp icon.png $out/opt/tiktok-desktop/ 2>/dev/null || true

    mkdir -p $out/share/pixmaps $out/share/applications
    cp $out/opt/tiktok-desktop/tiktok.svg $out/share/pixmaps/tiktok-desktop.svg 2>/dev/null || true
    cp $out/opt/tiktok-desktop/tiktok.desktop $out/share/applications/tiktok-desktop.desktop 2>/dev/null || true
    substituteInPlace $out/share/applications/tiktok-desktop.desktop \
      --replace "Exec=electron" "Exec=$out/bin/tiktok-desktop" \
      --replace "Exec=tiktok" "Exec=$out/bin/tiktok-desktop" \
      --replace "Icon=tiktok" "Icon=tiktok-desktop" \
      --replace "/usr/share" "$out/share"

    makeWrapper ${electron}/bin/electron $out/bin/tiktok-desktop \
      --add-flags $out/opt/tiktok-desktop

    runHook postInstall
  '';

  meta = with lib; {
    description = "Unofficial TikTok desktop application with built-in adblocker";
    homepage = "https://gitlab.com/linuxbombay/tiktok";
    license = licenses.gpl3;
    platforms = platforms.linux;
    maintainers = [];
    mainProgram = "tiktok-desktop";
  };
}
