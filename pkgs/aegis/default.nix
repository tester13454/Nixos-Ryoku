{ lib
, stdenv
, python3
, makeWrapper
}:

# Aegis: the off-host security sensor, watcher, relay and trainer.
#
# Built from the in-repo Python sources under security/ (not a signed binary
# release): unlike the proprietary platform and memory worker, Aegis is our
# own code and its value is in being auditable. The package installs the
# package tree plus thin wrappers that run each entry point with a Python
# that already provides `cryptography`.
let
  pythonEnv = python3.withPackages (ps: [ ps.cryptography ]);
in
stdenv.mkDerivation {
  pname = "aegis";
  version = "0.1.0";

  src = lib.cleanSource ../../security;

  nativeBuildInputs = [ makeWrapper ];

  dontBuild = true;

  installPhase = ''
    runHook preInstall

    mkdir -p $out/lib/aegis $out/bin $out/share/aegis
    cp -r aegis $out/lib/aegis/aegis
    find $out/lib/aegis -name '__pycache__' -type d -prune -exec rm -rf {} +
    find $out/lib/aegis -name '*.pyc' -delete

    cp -r rules $out/share/aegis/rules

    makeEntry() {
      local name="$1" module="$2"
      makeWrapper ${pythonEnv}/bin/python "$out/bin/aegis-$name" \
        --add-flags "-m aegis.$module" \
        --prefix PYTHONPATH : "$out/lib/aegis"
    }
    makeEntry sensor sensor
    makeEntry watcher watcher
    makeEntry relay relaynode
    makeEntry train train

    runHook postInstall
  '';

  meta = with lib; {
    description = "Off-host compromise and insider-threat watcher for the Dramatis host";
    license = licenses.unfree;
    platforms = platforms.linux;
    mainProgram = "aegis-watcher";
  };
}
