# OBS Studio with v4l2loopback virtual camera and GPU background removal.
{ config, lib, pkgs, ... }:

let
  # AMD prebuilt ORT with MIGraphX; avoids a multi-hour local ROCm build.
  onnxruntime-rocm = pkgs.onnxruntime-rocm-prebuilt;

  # Upstream CMake reads but never defines the EP macros, so the nixpkgs
  # build ships CPU-only. This flag is what enables the GPU backend.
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
  config = lib.mkIf config.my.features.obs {
    programs.obs-studio = {
      enable = true;
      plugins = [
        obs-backgroundremoval-gpu
        pkgs.obs-studio-plugins.obs-vaapi
        pkgs.obs-studio-plugins.obs-pipewire-audio-capture
      ];
      # Hand-wired below to avoid colliding with the C920's second node.
      enableVirtualCamera = false;
    };

    boot.kernelModules = [ "v4l2loopback" ];
    boot.extraModulePackages = [ config.boot.kernelPackages.v4l2loopback ];
    boot.extraModprobeConfig = ''
      options v4l2loopback devices=1 video_nr=2 card_label="OBS Virtual Camera" exclusive_caps=1
    '';

    security.polkit.enable = true;
    environment.systemPackages = with pkgs; [
      v4l-utils
    ];
  };
}
