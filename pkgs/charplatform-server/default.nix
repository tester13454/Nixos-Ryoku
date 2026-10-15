{ lib
, stdenv
, fetchurl
, minisign
, zlib
, version ? "0.0"
, url ? ""
, hash ? ""
, signatureUrl ? ""
, signatureHash ? ""
, publicKey ? ""
, srcTarball ? null
, signatureFile ? null
}:

let
  # Explicit local files are a test/air-gap escape hatch. Normal deployments
  # use the pinned URL + hash + signature fields above.
  fromLocalFiles = srcTarball != null && signatureFile != null;
in
# Closed-source runtime package for the proprietary Dramatis backend.
#
# The release tarball must contain only built artifacts:
#   bin/platform, bin/refresh-card-text (optional),
#   lib/platform-memory-worker/ (Nuitka-compiled worker bundle),
#   share/charplatform-server/VERSION.
# It must not contain Go sources, Python sources, tests, .git metadata, or
# release signing secrets. The accompanying .minisig authenticates the
# tarball; the SRI hash pins its exact contents.
stdenv.mkDerivation (finalAttrs: {
  pname = "charplatform-server";
  inherit version;

  src =
    if srcTarball != null then
      srcTarball
    else if url == "" then
      throw "charplatform-server: myPlatform.release.url is not configured"
    else if hash == "" then
      throw "charplatform-server: myPlatform.release.hash is not configured"
    else
      fetchurl {
        inherit url;
        sha256 = hash;
      };

  signature =
    if signatureFile != null then
      signatureFile
    else if signatureUrl == "" then
      throw "charplatform-server: myPlatform.release.signatureUrl is not configured"
    else if signatureHash == "" then
      throw "charplatform-server: myPlatform.release.signatureHash is not configured"
    else
      fetchurl {
        url = signatureUrl;
        sha256 = signatureHash;
      };

  nativeBuildInputs = [ minisign ];

  # The binary is already stripped and hardened by the private release build.
  # Do not attempt to strip or rewrite it here.
  dontStrip = true;
  dontPatchELF = true;

  unpackPhase = ''
    runHook preUnpack

    fromLocalFiles="${lib.boolToString fromLocalFiles}"
    if [ "$fromLocalFiles" != "true" ]; then
      if [ -z "${url}" ]; then
        echo "charplatform-server: myPlatform.release.url is not configured" >&2
        exit 1
      fi
      if [ -z "${hash}" ]; then
        echo "charplatform-server: myPlatform.release.hash is not configured" >&2
        exit 1
      fi
      if [ -z "${signatureUrl}" ]; then
        echo "charplatform-server: myPlatform.release.signatureUrl is not configured" >&2
        exit 1
      fi
      if [ -z "${signatureHash}" ]; then
        echo "charplatform-server: myPlatform.release.signatureHash is not configured" >&2
        exit 1
      fi
    fi
    if [ -z ${lib.escapeShellArg publicKey} ]; then
      echo "charplatform-server: myPlatform.release.publicKey is not configured" >&2
      exit 1
    fi

    minisign -Vm "$src" \
      -x "${finalAttrs.signature}" \
      -P ${lib.escapeShellArg publicKey} >/dev/null

    tar -xf "$src"

    # Fail closed before installing anything: a source file anywhere in the
    # release archive is a distribution bug, even if installPhase would not
    # have copied it into the output.
    if [ -n "$(find . -type f \( -name '*.go' -o -name '*.py' -o -name '*.git' \) -print -quit)" ]; then
      echo "charplatform-server: release archive contains source artifacts" >&2
      find . -type f \( -name '*.go' -o -name '*.py' -o -name '*.git' \) >&2
      exit 1
    fi

    runHook postUnpack
  '';

  installPhase = ''
    runHook preInstall

    if [ ! -x bin/platform ]; then
      echo "charplatform-server: release tarball must provide bin/platform" >&2
      exit 1
    fi
    if [ ! -x lib/platform-memory-worker/platform-memory-worker ]; then
      echo "charplatform-server: release tarball must provide lib/platform-memory-worker/platform-memory-worker" >&2
      exit 1
    fi

    mkdir -p $out/bin $out/lib $out/share/charplatform-server
    install -m0755 bin/platform $out/bin/platform
    if [ -x bin/refresh-card-text ]; then
      install -m0755 bin/refresh-card-text $out/bin/refresh-card-text
    fi
    cp -r lib/platform-memory-worker $out/lib/platform-memory-worker
    chmod +x $out/lib/platform-memory-worker/platform-memory-worker
    cat > $out/bin/platform-memory-worker <<EOF
    #!${stdenv.shell}
    export LD_LIBRARY_PATH="${lib.makeLibraryPath [ zlib stdenv.cc.cc ]}''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
    exec "$out/lib/platform-memory-worker/platform-memory-worker" "$@"
    EOF
    chmod +x $out/bin/platform-memory-worker
    printf '%s\n' "${version}" > $out/share/charplatform-server/VERSION

    runHook postInstall
  '';

  # A source leak in a binary release would most likely arrive as an extra
  # file in the tarball. Fail closed if any recognizable source artifact is
  # present in the installed output.
  preFixup = ''
    if [ -n "$(find $out -type f \( -name '*.go' -o -name '*.py' -o -name '*.git' \) -print -quit)" ]; then
      echo "charplatform-server: release output contains source artifacts" >&2
      find $out -type f \( -name '*.go' -o -name '*.py' -o -name '*.git' \) >&2
      exit 1
    fi
  '';

  meta = with lib; {
    description = "Dramatis backend, distributed as a signed binary release";
    license = licenses.unfree;
    sourceProvenance = [ sourceTypes.binaryNativeCode ];
    platforms = platforms.linux;
    mainProgram = "platform";
  };
})
