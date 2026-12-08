# Out-of-tree rtw89 (morrownr/rtw89) built against the host kernel.
#
# Purpose: test whether a separately-built rtw89 fixes the RTL8852BE receive
# path (RX pinned at HE MCS3-4 while TX runs MCS8-11). Upstream mainline is the
# same source, so this is a best-effort experiment, not a known fix.
#
# The modules are named `<name>_git` (rtw89_core_git, rtw89_8852be_git, ...),
# so they coexist with the in-tree driver instead of colliding with it; the
# in-tree names are blacklisted where this is installed so the PCI alias
# resolves to this pair.
#
# This CANNOT be used on the `fortnite` specialisation: that boots the prebuilt
# CachyOS-signed kernel with `module.sig_enforce=1` and forces
# `boot.extraModulePackages = []`, so only CachyOS-signed modules ever load.
#
# `cmd_sign = kmodigest` is how nixpkgs makes out-of-tree modules acceptable to
# the merged, signed module tree: modules_install runs it for every module and
# it writes the `<module>.ko.cer` stamp that the tree's assembler expects.
# Without it the tree build fails on `cat: extra/*.ko.cer: No such file`.
{ lib
, stdenv
, fetchFromGitHub
, kernel
, kmodigest
}:

stdenv.mkDerivation {
  pname = "rtw89-morrownr";
  version = "unstable-2026-11-09";

  src = fetchFromGitHub {
    owner = "morrownr";
    repo = "rtw89";
    rev = "f2ce66eda6277e5505d5914a8a08454440518702";
    hash = "sha256-u2sJ/1tvDM6MloulU7l3w9eLCc2GZqOBebI7/eQbeC8=";
  };

  nativeBuildInputs = kernel.moduleBuildDependencies;

  buildPhase = ''
    runHook preBuild
    make -C ${kernel.dev}/lib/modules/${kernel.modDirVersion}/build \
      M=$PWD \
      KERNELRELEASE=${kernel.modDirVersion} \
      KBUILD_MODPOST_WARN=1 \
      modules
    runHook postBuild
  '';

  # Install by hand instead of via `modules_install`: kbuild's install target
  # resolves the signing command through its own `$(cmd_sign)` and does not
  # survive being driven from an out-of-tree M= build. kmodigest takes one
  # <module>.ko and writes <module>.ko.cer next to it, which is exactly the
  # stamp the merged module tree looks for.
  installPhase = ''
    runHook preInstall
    extra=$out/lib/modules/${kernel.modDirVersion}/extra
    mkdir -p "$extra"
    find . -name '*.ko' -type f -exec cp -v {} "$extra"/ \;
    for m in "$extra"/*.ko; do
      ${kmodigest}/bin/kmodigest "$m"
    done
    runHook postInstall
  '';

  # Kernel modules are not position independent and must keep their modinfo.
  hardeningDisable = [ "pic" "format" ];
  dontStrip = true;

  meta = {
    description = "Out-of-tree rtw89 driver for Realtek Wi-Fi 6/6E/7 (RTL8852BE test build)";
    platforms = lib.platforms.linux;
  };
}
