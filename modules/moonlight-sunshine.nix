# ~/nixos/modules/moonlight-sunshine.nix — Sunshine (stream host) + Moonlight (client).
# Imported from configuration.nix. After rebuild:
#   systemctl --user status sunshine     # host side
#   https://localhost:47990              # web UI (creds: user "sunshine", pw "sunshine")
#   moonlight                            # client side
#
# GPU: AMD Navi 44 (RX 9060 XT). Encoding therefore goes through VA-API, not
# nvenc. See the encoder note below for why amdvce is NOT used.
#
# Ports (all offset from the base 47989; opened by openFirewall = true):
#   47989/udp 47890  47990/tcp (web UI)  48010/tcp (HTTPS pairing)
#
# NOTE: "moonshine" is a *different* nixpkgs package (a headless streaming
# server for Moonlight clients). It is a competitor to Sunshine, not a
# companion, so it is deliberately not installed here.
{ config, pkgs, ... }:

{
  # ---------------------------------------------------------------------
  # Sunshine — the host. Runs as a *user* service tied to
  # graphical-session.target (the nixpkgs module does this), which is what
  # makes it able to reach the Wayland session's DRM devices.
  # ---------------------------------------------------------------------
  services.sunshine = {
    enable = true;

    # LAN only. Moonlight clients on the same network pair automatically
    # without this. For internet streaming you additionally need
    # `upnp = enabled` (below) plus a port forward or VPN — and note
    # wan_encryption_mode is on by default.
    openFirewall = true;

    # DRM/KMS screen capture (see the `capture` note below) requires
    # CAP_SYS_ADMIN to open the DRM master and mmap the framebuffer. This
    # renders a setuid security wrapper rather than running the whole
    # service as root.
    capSysAdmin = true;

    # Pinning any setting here means Sunshine is started with a generated
    # config file in the read-only nix store, so the web UI can no longer
    # *write* settings. It still works for credentials, PIN, and apps —
    # only the keys listed below are locked. Keep this list minimal: add a
    # key only where this machine genuinely needs a specific value.
    settings = {
      # --- Video encode ---
      # vaapi, not amdvce: amdvce is Sunshine's native AMD AMF path and is
      # generally faster, but it is not built with AMF support here and
      # VA-API is what libdrm/libva expose reliably for Navi 44. Navi 44
      # has no AV1 encode, so VAAPI's H.264/HEVC is the ceiling anyway.
      encoder = "vaapi";

      # /dev/dri/renderD128 is the only render node (the RX 9060 XT).
      # VA-API is happy to encode on a different device than the one that
      # is scanned out, and renderD128 is the correct choice for it.
      adapter_name = "/dev/dri/renderD128";

      # --- Screen capture ---
      # kms = DRM/KMS grab straight from the kernel. This is what
      # capSysAdmin above exists for.
      #
      # CAVEAT ON HYPRLAND: KMS reads the DRM plane, so on a compositor
      # doing direct scanout (Hyprland does this whenever the output can
      # be passed straight to the monitor) there is no intermediate
      # buffer to grab and you get a frozen or black stream. If that
      # happens, switch this single value to:
      #
      #     capture = "wlr";
      #
      # Hyprland implements wlr-screencopy-unstable-v1, which is the
      # path Sunshine documents as the way to capture a Hyprland
      # session (and the only one that can capture a virtual display).
      # That path does not need capSysAdmin, so you can then set
      # capSysAdmin = false above.
      capture = "kms";

      # Connector name rather than numeric id, as upstream recommends —
      # ids shift as monitors come and go, names do not.
      # DP-2 is the LG ULTRAGEAR that Hyprland has focused.
      output_name = "DP-2";

      # Optional: let Sunshine punch through NAT for internet streaming.
      # Off by default; the module's openFirewall only covers local ports.
      # upnp = "enabled";
    };
  };

  # ---------------------------------------------------------------------
  # Moonlight — the client. Installed here so the same box can act as a
  # client too (useful for testing a stream end-to-end, and for pulling
  # the stream back onto a second monitor).
  # ---------------------------------------------------------------------
  programs.moonlight-qt = {
    enable = true;

    # Raise scheduler priority so the client does not get preempted by the
    # game it is displaying. Mirrors programs.gamemode.capSysNice in
    # modules/gaming.nix.
    capSysNice = true;
  };

  # ---------------------------------------------------------------------
  # Audio. Sunshine captures loopback over the PulseAudio protocol, and
  # PipeWire's pulse server provides it. The sinks in
  # `pactl list sinks short` that show `module-loopback` are the ones to
  # put in `audio_sink` if the default sink does not carry the right
  # audio. No config is pinned for this — it is usually the default.
  # services.pipewire is already enabled in configuration.nix.
  # ---------------------------------------------------------------------

  # vainfo: verifies the VA-API encoder really advertises the profiles
  # Sunshine needs. Sunshine's own docs say it requires at minimum
  # VAProfileH264High : VAEntrypointEncSlice. Run it after rebuilding if
  # the encoder ever fails to initialise.
  environment.systemPackages = with pkgs; [
    libva-utils
  ];
}
