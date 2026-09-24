{ lib
, stdenv
, fetchFromGitHub
, kernel
, kernelModuleMakeFlags
}:

stdenv.mkDerivation (finalAttrs: {
  pname = "hid-vader3";
  version = "0.0.1-360cc09";

  src = fetchFromGitHub {
    owner = "ahungry";
    repo = "vader3";
    rev = "360cc0942337f42f2fcd92e796835a7d2ae92b47";
    hash = "sha256-dWbf8A4U2XgjxiM9xGU4bShYl75wiijj6OPv1yyUwoY=";
  };

  # Upstream layout: hid-vader3/src/{hid-vader3.c,Makefile,vader3.h}.
  # Build only the src subdir against the running kernel (same pattern as xpadneo).
  setSourceRoot = ''
    export sourceRoot=$(pwd)/${finalAttrs.src.name}/hid-vader3/src
  '';

  nativeBuildInputs = kernel.moduleBuildDependencies;

  makeFlags = kernelModuleMakeFlags ++ [
    "-C"
    "${kernel.dev}/lib/modules/${kernel.modDirVersion}/build"
    "M=$(sourceRoot)"
    "VERSION=${finalAttrs.version}"
  ];

  buildFlags = [ "modules" ];
  installFlags = [ "INSTALL_MOD_PATH=${placeholder "out"}" ];
  installTargets = [ "modules_install" ];

  # Vader 3 (upstream) advertises as Bluetooth D7D7:0041 in D-Input mode.
  # Vader 3 Pro over BLE advertises as 04B4:2412 (this machine: uhid/0005:04B4:2412,
  # evtest shows the same stray codes the driver remaps: BTN_0/ENTER/CHANNELUP/TV/
  # CHANNELDOWN/PROGRAM+EJECTCD/CAMERA/RED). Bind to both so Pro paddles work.
  postPatch = ''
    substituteInPlace "$sourceRoot/hid-vader3.c" \
      --replace-fail '#define VENDOR_FLYDIGI 0xD7D7' \
        '#define VENDOR_FLYDIGI 0xD7D7
#define VENDOR_FLYDIGI_PRO 0x04B4
#define DEV_VADER3_PRO 0x2412' \
      --replace-fail '  { HID_BLUETOOTH_DEVICE(VENDOR_FLYDIGI, DEV_VADER3) },' \
        '  { HID_BLUETOOTH_DEVICE(VENDOR_FLYDIGI, DEV_VADER3) },
  { HID_BLUETOOTH_DEVICE(VENDOR_FLYDIGI_PRO, DEV_VADER3_PRO) },'
    grep -n "VENDOR_FLYDIGI_PRO" "$sourceRoot/hid-vader3.c"
  '';

  meta = {
    description = "Out-of-tree HID driver exposing Flydigi Vader 3/3 Pro back paddles, C/Z, circle/home over Bluetooth D-Input (patched for Pro 04B4:2412)";
    homepage = "https://github.com/ahungry/vader3";
    license = with lib.licenses; [ gpl3Plus ];
    maintainers = [ ];
    platforms = lib.platforms.linux;
  };
})
