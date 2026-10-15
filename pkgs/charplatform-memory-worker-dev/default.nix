{ lib
, stdenv
, python3
, makeWrapper
, zlib
, backendSrc ? lib.cleanSource ../../memory-worker
, version ? "0.0-dev"
}:

# Private source builder for the proprietary memory worker.
#
# Compiles worker.py + relations.py with Nuitka into a standalone native
# binary, so redistributed releases never contain the Python sources.
# Operator development only: public configurations use the compiled worker
# from the signed backend release tarball.
let
  pythonEnv = python3.withPackages (ps: [
    ps.nuitka
    ps.psycopg
    ps.httpx
  ]);
in
stdenv.mkDerivation {
  pname = "charplatform-memory-worker-dev";
  inherit version;
  src = backendSrc;

  nativeBuildInputs = [
    pythonEnv
    stdenv.cc
    makeWrapper
  ];

  buildPhase = ''
    runHook preBuild

    ${pythonEnv}/bin/python -m nuitka \
      --standalone \
      --lto=no \
      --jobs=4 \
      --assume-yes-for-downloads \
      --output-dir=nuitka-out \
      --output-filename=platform-memory-worker \
      worker.py

    runHook postBuild
  '';

  installPhase = ''
    runHook preInstall

    mkdir -p $out/lib/platform-memory-worker $out/bin
    cp -r nuitka-out/worker.dist/* $out/lib/platform-memory-worker/
    chmod +x $out/lib/platform-memory-worker/platform-memory-worker
    makeWrapper $out/lib/platform-memory-worker/platform-memory-worker \
      $out/bin/platform-memory-worker \
      --prefix LD_LIBRARY_PATH : "${lib.makeLibraryPath [ zlib stdenv.cc.cc ]}"

    runHook postInstall
  '';

  meta = with lib; {
    description = "Dramatis memory worker compiled from private source (operator development only)";
    license = licenses.unfree;
    platforms = platforms.linux;
    mainProgram = "platform-memory-worker";
  };
}
