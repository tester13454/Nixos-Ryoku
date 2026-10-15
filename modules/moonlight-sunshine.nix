# Sunshine streaming host + Moonlight client.
{ config, lib, pkgs, ... }:

{
  config = lib.mkIf config.my.features.moonlightSunshine {
    services.sunshine = {
      enable = true;
      openFirewall = true;
      capSysAdmin = true;
      settings = {
        encoder = "vaapi";
        adapter_name = "/dev/dri/renderD128";
        capture = "kms";
        output_name = "DP-2";
      };
    };

    programs.moonlight-qt = {
      enable = true;
      capSysNice = true;
    };

    environment.systemPackages = with pkgs; [
      libva-utils
    ];
  };
}
