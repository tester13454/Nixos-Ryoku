{ lib
, stdenv
, go
, garble
, git
, backendSrc ? lib.cleanSource ../../platform
, version ? "0.1.1-dev"
}:

# Private source builder for the proprietary Dramatis backend.
#
# Builds with garble (-tiny -literals): symbols, file paths, and string
# literals are obfuscated and the Go buildinfo (module path, dependency
# list, toolchain version) is stripped, so the shipped release binary
# leaks neither attribution nor dependency-version intelligence.
# This derivation is only for operators with private source access;
# public configurations use ../charplatform-server (signed binary release).
stdenv.mkDerivation {
  pname = "charplatform-server-dev";
  inherit version;
  src = backendSrc;

  nativeBuildInputs = [
    go
    garble
    git
  ];

  env = {
    CGO_ENABLED = "0";
    GOTOOLCHAIN = "local";
    GOFLAGS = "-mod=vendor";
  };

  configurePhase = ''
    runHook preConfigure
    export HOME="$TMPDIR"
    export GOCACHE="$TMPDIR/go-cache"
    export GOPATH="$TMPDIR/go-path"
    runHook postConfigure
  '';

  buildPhase = ''
    runHook preBuild
    garble -tiny -literals build -trimpath -ldflags="-s -w" -o platform ./cmd/platform
    garble -tiny -literals build -trimpath -ldflags="-s -w" -o refresh-card-text ./cmd/refresh-card-text
    runHook postBuild
  '';

  doCheck = true;

  checkPhase = ''
    runHook preCheck
    garble test ./...
    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin
    install -m0755 platform $out/bin/platform
    install -m0755 refresh-card-text $out/bin/refresh-card-text
    runHook postInstall
  '';

  meta = with lib; {
    description = "Dramatis backend, garble-obfuscated build from private source (operator development only)";
    license = licenses.unfree;
    platforms = platforms.linux;
    mainProgram = "platform";
  };
}
