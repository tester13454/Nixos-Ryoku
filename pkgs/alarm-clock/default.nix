{ lib
, rustPlatform
, pkg-config
, makeWrapper
, wayland
, libxkbcommon
, vulkan-loader
, libGL
, alsa-lib
, jetbrains-mono
, ...
}:

rustPlatform.buildRustPackage {
  pname = "alarm-clock";
  version = "0.1.0";
  src = ./.;
  cargoLock.lockFile = ./Cargo.lock;

  nativeBuildInputs = [ pkg-config makeWrapper ];
  # winit/wayland-sys, xkbcommon-dl, wgpu and glow dlopen() these at runtime,
  # so they never show up in DT_NEEDED and patchelf cannot encode them as an
  # RPATH. Without them on LD_LIBRARY_PATH winit panics with
  # WaylandError(Connection(NoWaylandLib)) before the window is created.
  buildInputs = [ wayland libxkbcommon vulkan-loader alsa-lib libGL ];

  postPatch = ''
    mkdir -p assets
    cp ${jetbrains-mono}/share/fonts/truetype/JetBrainsMono-Regular.ttf assets/
    cp ${jetbrains-mono}/share/fonts/truetype/JetBrainsMono-Bold.ttf assets/
  '';

  # /run/opengl-driver/lib carries the Mesa Vulkan ICDs and the EGL/GL vendor
  # libraries that the loader resolves at runtime on NixOS.
  postFixup = ''
    for bin in alarmd alarm-gui; do
      wrapProgram $out/bin/$bin \
        --prefix LD_LIBRARY_PATH : "${lib.makeLibraryPath [ wayland libxkbcommon vulkan-loader alsa-lib libGL ]}" \
        --suffix LD_LIBRARY_PATH : "/run/opengl-driver/lib"
    done
  '';

  meta = {
    description = "Loud alarm clock with graphical UI (Rust + iced)";
    license = lib.licenses.mit;
    mainProgram = "alarm-gui";
  };
}
