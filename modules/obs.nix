# ~/nixos/modules/obs.nix — OBS Studio + v4l2loopback virtual camera +
# AI background removal filter.
#
# Goal: OBS processes the webcam (background removed via the
# obs-backgroundremoval filter) and republishes the result as a virtual webcam
# that Zoom / Meet / browsers / Discord can open as an ordinary camera.
#
# After rebuild:
#   v4l2-ctl --list-devices      # confirm "OBS Virtual Camera" -> /dev/video2
#   obs                         # Filters -> + -> Background Removal on a source
#
# Pipeline:
#   /dev/video0 (C920) -> OBS source -> [Background Removal filter]
#     -> Program output -> linux-v4l2 virtualcam output -> /dev/video2 -> Zoom etc.
#
# Verified against kernel 6.18.52 / nixpkgs 26.11 (obs-studio 32.2.2,
# obs-backgroundremoval 1.4.1, v4l2loopback 0.15.4).
#
# GPU inference: obs-backgroundremoval has no GPU code path enabled by
# default, and turning it on needs an onnxruntime carrying the AMD MIGraphX
# execution provider. nixpkgs CAN build that (`rocmSupport = true`) but never
# does in CI, so there is no cache hit and it is a multi-hour local compile.
# ./pkgs/onnxruntime-rocm-prebuilt wraps AMD's official prebuilt instead, so
# this is a ~10 MB fetch. See that package for the details and trade-offs.
#
# MEASURED MODEL/EP COMPATIBILITY (ORT 1.27.0 MIGraphX, RX 9060 XT / gfx1200).
# Verified by loading every bundled .ort and running real inference; the ORT
# profiler confirms MIGraphXExecutionProvider executed the kernel (whole graph
# fused into one MGXKernel, ~16 ms for SINet at 320x320).
#
#   GPU (MIGraphX) OK : SINet, MediaPipe, PPHumanSeg, Selfie Segmentation,
#                       Selfie Multiclass, TBEFN, URetinex-Net, TCMonoDepth,
#                       SGLLIE
#   CPU only           : Robust Video Matting  <-- see below
#
# RVM is the ONE model that cannot use MIGraphX:
#   parse_resize.cpp:491 handle_linear_mode:
#   PARSE_Resize: linear mode not supported for non-constant inputs
# RVM derives its resize sizes at runtime from the scalar `downsample_ratio`
# input, and MIGraphX requires Resize sizes to be compile-time constants.
# This is a hard limitation of the EP, not a config knob — selecting
# "GPU - MIGraphX" with RVM will fail and render black.
#
# => In the filter's "Inference device" dropdown, use GPU for the models above
#    and CPU for Robust Video Matting. It is a per-filter setting, so you can
#    mix them across sources in one OBS profile.
#
# MIGraphX JIT-compiles a program per model on first use: expect roughly a
# one-minute stall the first time each model runs on the GPU (observed ~72 s
# for SINet), cached afterwards.
{ config, pkgs, ... }:

let
  # AMD execution provider (ROCm runtime + MIGraphX graph compiler). Pairs with
  # the Navi 44 / gfx1200 in this machine — gfx1200 is in
  # rocmPackages.clr.gpuTargets, and AMD's ROCm 6.4.1 release notes list the
  # RX 9060 XT under New Product Support.
  onnxruntime-rocm = pkgs.onnxruntime-rocm-prebuilt;

  # obs-backgroundremoval's upstream CMakeLists never defines the
  # HAVE_ONNXRUNTIME_*_EP macros — it only ever *reads* them — so the nixpkgs
  # build silently ships a CPU-only plugin with no GPU options in the UI.
  # Defining HAVE_ONNXRUNTIME_MIGRAPHX_EP is what adds the "GPU - MIGraphX"
  # entry to the filter's Inference device dropdown and compiles in the
  # OrtSessionOptionsAppendExecutionProvider_MIGraphX call. That symbol is
  # declared in the public onnxruntime_c_api.h (which onnxruntime_cxx_api.h
  # pulls in), so no extra header is needed.
  #
  # The macro must reach the COMPILER, not cmake. Passing
  # -DHAVE_ONNXRUNTIME_MIGRAPHX_EP=ON in cmakeFlags only creates a cmake cache
  # variable, which cmake never forwards to gcc — the build then succeeds and
  # still produces a CPU-only plugin. NIX_CFLAGS_COMPILE is what the nix
  # cc-wrapper turns into a real -D flag.
  #
  # Match on drvPath, NOT `i == pkgs.onnxruntime`. The plugin's onnxruntime
  # resolves to the same drvPath, but `==` on two separately-evaluated
  # derivation thunks returns false — which silently leaves the CPU build in
  # place while looking correct.
  obs-backgroundremoval-gpu =
    pkgs.obs-studio-plugins.obs-backgroundremoval.overrideAttrs (old: {
      buildInputs =
        map (input: if (input.drvPath or "") == (pkgs.onnxruntime.drvPath) then onnxruntime-rocm else input)
          old.buildInputs;
      NIX_CFLAGS_COMPILE =
        (old.NIX_CFLAGS_COMPILE or "") + " -DHAVE_ONNXRUNTIME_MIGRAPHX_EP";
    });
in
{
  programs.obs-studio = {
    enable = true;

    # obs-backgroundremoval — AI person/portrait matting (SINet, MediaPipe,
    #   SelfieSegmentation, RobustVideoMatting, PPHumanSeg, + enhancement
    #   models TBEFN / URetinex / ZeroDCE / SGLLIE / TCMonoDepth).
    #   nixpkgs vendors all 10 .ort models into the store, so there is NO
    #   first-run model download that would fail on the read-only store path.
    #   Replaced with the MIGraphX-enabled build (see `let` above). Select
    #   "GPU - MIGraphX" under Inference device in the filter properties.
    # obs-vaapi — hardware H.264/H.265/AV1 encode+decode via VAAPI (Mesa).
    #   This offloads the *encoder*, which would otherwise be software x264
    #   and compete for the same cores. It does NOT accelerate the
    #   background-removal inference itself — only the ONNX runtime build
    #   does that. The filter's blur/mask compositing already runs on the GPU
    #   via OBS's own renderer and needed nothing extra.
    # obs-pipewire-audio-capture — application audio capture. OBS cannot grab
    #   desktop/app audio on Wayland without this, and we are on Hyprland.
    plugins = [
      obs-backgroundremoval-gpu
      pkgs.obs-studio-plugins.obs-vaapi
      pkgs.obs-studio-plugins.obs-pipewire-audio-capture
    ];

    # NOTE: deliberately NOT using `enableVirtualCamera = true`.
    # That option hardcodes `video_nr=1`, but this machine already has a
    # Logitech C920 occupying /dev/video0 (capture) AND /dev/video1 (metadata)
    # — both nodes belong to the same USB device. Loading the loopback on
    # video_nr=1 collides with the webcam's second node. v4l2loopback is wired
    # up by hand below instead, on video_nr=2.
    enableVirtualCamera = false;
  };

  # v4l2loopback — the virtual webcam itself. Hand-rolled to pick a
  # collision-free device number (see enableVirtualCamera note above).
  boot.kernelModules = [ "v4l2loopback" ];
  boot.extraModulePackages = [ config.boot.kernelPackages.v4l2loopback ];

  # video_nr=2      — deterministic: the C920 always grabs the two lowest free
  #                   indices, so index 2 is reliably ours (devices=1 => one node).
  # card_label       — cosmetic only. OBS 32.2.2 does NOT match on this: its
  #                   virtualcam output scandir()s all of /dev and just takes the
  #                   first node whose caps include V4L2_CAP_VIDEO_OUTPUT
  #                   (plugins/linux-v4l2/v4l2-output.c). Named to match what OBS
  #                   would have modprobed itself, so the label is familiar.
  # exclusive_caps=1 — advertise only the capability in use. Without it the node
  #                   claims capture+output and conferencing apps try to *read*
  #                   from it, showing a black/frozen image.
  boot.extraModprobeConfig = ''
    options v4l2loopback devices=1 video_nr=2 card_label="OBS Virtual Camera" exclusive_caps=1
  '';

  # Polkit: OBS shells out to `pkexec modprobe` if the module is somehow not
  # loaded yet. Already enabled in configuration.nix for the desktop session;
  # re-asserted here so this module stays self-contained.
  security.polkit.enable = true;

  # v4l2-ctl for verifying/inspecting the loopback device, plus ffmpeg for
  # poking at it by hand. ffmpeg is already in the system profile.
  environment.systemPackages = with pkgs; [
    v4l-utils
  ];
}
