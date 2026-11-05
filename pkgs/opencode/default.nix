{ lib
, stdenv
, fetchurl
, autoPatchelfHook
, makeWrapper
, ripgrep
, installShellFiles
}:

stdenv.mkDerivation rec {
  pname = "opencode";
  version = "2.2.5";

  src = fetchurl {
    url = "https://github.com/anomalyco/opencode/releases/download/v${version}/opencode-linux-x64.tar.gz";
    hash = "sha256-CfRDAsEP0DaRL1nIH9Gu9d9F3Qb2SRl/nfybvip5YU4=";
  };

  sourceRoot = ".";

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
    installShellFiles
  ];

  buildInputs = [
    stdenv.cc.cc.lib
  ];

  dontStrip = true;

  installPhase = ''
    runHook preInstall

    patchelf --set-interpreter "$(cat $NIX_CC/nix-support/dynamic-linker)" opencode

    install -Dm755 opencode $out/bin/opencode
    rm opencode

    wrapProgram $out/bin/opencode \
      --prefix PATH : ${lib.makeBinPath [ ripgrep ]} \
      --set OPENCODE_DISABLE_AUTOUPDATE true

    export HOME=$(mktemp -d)
    installShellCompletion --cmd opencode \
      --bash <($out/bin/opencode --completions bash) \
      --zsh <(SHELL=/bin/zsh $out/bin/opencode --completions zsh)

    runHook postInstall
  '';

  meta = with lib; {
    description = "AI coding agent built for the terminal";
    homepage = "https://github.com/anomalyco/opencode";
    license = licenses.mit;
    platforms = [ "x86_64-linux" ];
    mainProgram = "opencode";
  };
}
