{ lib
, stdenv
, python3
, makeWrapper
}:

let
  py = python3.withPackages (ps: [ ps.pydantic ps.pyyaml ps.requests ]);
in
stdenv.mkDerivation rec {
  pname = "needle-shell";
  version = "2.0.0";

  src = ./.;

  nativeBuildInputs = [ makeWrapper ];

  installPhase = ''
    runHook preInstall
    mkdir -p $out/share/needle-shell
    cp -r . $out/share/needle-shell/needle_shell
    mkdir -p $out/bin
    makeWrapper ${py}/bin/python3 $out/bin/needle-shell \
      --add-flags "-m needle_shell" \
      --prefix PYTHONPATH : $out/share/needle-shell
    runHook postInstall
  '';

  meta = with lib; {
    description = "Natural-language to CLI command layer (offline, deterministic routing)";
    homepage = "https://github.com/anomalyco/opencode";
    license = licenses.mit;
    mainProgram = "needle-shell";
    platforms = platforms.linux;
  };
}
