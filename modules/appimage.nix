# AppImage support: FHS wrappers plus binfmt for raw AppImages.
{
  config,
  lib,
  ...
}: {
  config = lib.mkIf config.my.features.appImage {
    programs.appimage = {
      enable = true;
      binfmt = true;
    };
  };
}
