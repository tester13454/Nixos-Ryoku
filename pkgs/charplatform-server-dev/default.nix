{ lib
, buildGoModule
, backendSrc ? lib.cleanSource ../../platform
, version ? "0.0-dev"
}:

# Private source builder for the proprietary Dramatis backend.
#
# This derivation is only for operators with private source access. Public or
# redistributed configurations must use ../charplatform-server (a signed binary
# release) so the Go source tree is never part of the downloaded closure.
buildGoModule {
  pname = "charplatform-server-dev";
  inherit version;
  src = backendSrc;

  # Dependencies are vendored, so no network fetch is needed at build time.
  vendorHash = null;

  env = {
    # A static binary avoids leaking host C toolchain paths and keeps the
    # release runtime closure small.
    CGO_ENABLED = "0";
    GOFLAGS = "-trimpath";
  };

  ldflags = [
    "-s"
    "-w"
  ];

  meta = with lib; {
    description = "Dramatis backend built from private source (operator development only)";
    license = licenses.unfree;
    platforms = platforms.linux;
    mainProgram = "platform";
  };
}
