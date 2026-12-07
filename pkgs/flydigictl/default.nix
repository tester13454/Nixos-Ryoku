# flydigictl — configure Flydigi controllers from Linux (pipe01/flydigictl).
#
# The only maintained userspace tool that speaks the Vader 3 Pro's vendor
# protocol over USB. It reaches the pad through libusb by unbinding `xpad`
# for the duration of a command, so it works in XInput mode (045e:028e,
# what this controller enumerates as) without a kernel driver.
#
# What it can set: LED mode/colour/brightness and per-stick deadzones, plus
# `info` (battery, connection, CPU) and `dump`. Key/paddle remapping is NOT
# implemented upstream — no Linux tool has it; the paddles are remapped on
# the controller (Space Station) or exposed natively in DInput mode, which
# SDL/Steam already understand.
#
# The CLI is a thin D-Bus client: `flydigid` must be running as root. The
# module (modules/vader3-pro.nix) provides that service.
{
  lib,
  buildGoModule,
  fetchFromGitHub,
  pkg-config,
  libusb1,
  kmod,
  makeWrapper,
}:

buildGoModule (finalAttrs: {
  pname = "flydigictl";
  version = "0.0.1-3e6c72f";

  src = fetchFromGitHub {
    owner = "pipe01";
    repo = "flydigictl";
    rev = "3e6c72f121b9f0a40af757911385f7208090314b";
    hash = "sha256-Po2CD0DPUradcHqry1D7/vvD754yo1OKXJNzqdKNixs=";
  };

  vendorHash = "sha256-HPkLEAVPw+DH9IQTRfruwaPsGwFdf4OpV1PFzpxi6fo=";

  nativeBuildInputs = [
    pkg-config
    makeWrapper
  ];

  # gousb is cgo over libusb-1.0.
  buildInputs = [ libusb1 ];

  subPackages = [
    "cmd/flydigid"
    "cmd/flydigictl"
  ];

  # Upstream bug at this rev: cmd/flydigid imports pkg/flydigi but never uses
  # it, so a current Go toolchain refuses to build the daemon.
  postPatch = ''
    substituteInPlace cmd/flydigid/main.go \
      --replace-fail '"github.com/pipe01/flydigictl/pkg/flydigi"' ""
  '';

  ldflags = [
    "-s"
    "-w"
    "-X github.com/pipe01/flydigictl/pkg/version.Version=${finalAttrs.version}"
  ];

  postInstall = ''
    # The daemon unloads xpad (so libusb can claim the interface) and puts it
    # back afterwards; kmod has to be on its PATH for that to work.
    wrapProgram $out/bin/flydigid --prefix PATH : ${lib.makeBinPath [ kmod ]}

    # D-Bus system-bus policy: root owns the name, everyone may talk to it.
    mkdir -p $out/share/dbus-1/system.d
    cat > $out/share/dbus-1/system.d/flydigid.conf <<EOF
    <!DOCTYPE busconfig PUBLIC
              "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
              "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
    <busconfig>
      <policy user="root">
        <allow own="com.pipe01.flydigi.Gamepad" />
      </policy>
      <policy context="default">
        <allow send_destination="com.pipe01.flydigi.Gamepad" />
        <allow receive_sender="com.pipe01.flydigi.Gamepad" />
      </policy>
    </busconfig>
    EOF
  '';

  meta = {
    description = "Configure Flydigi controllers (LEDs, deadzones) on Linux over USB";
    homepage = "https://github.com/pipe01/flydigictl";
    license = lib.licenses.gpl3Only;
    maintainers = [ ];
    platforms = lib.platforms.linux;
    mainProgram = "flydigictl";
  };
})
