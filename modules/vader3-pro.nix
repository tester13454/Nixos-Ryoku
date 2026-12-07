# Flydigi Vader 3 Pro on this machine.
#
# WHAT THE HARDWARE ACTUALLY PRESENTS
# -----------------------------------
# Over USB (cable or the 2.4 GHz dongle) the controller is in XInput mode
# unless it is switched: it enumerates as 045e:028e, product string
# "Flydigi VADER3", one vendor-specific interface (class ff / sub 5d /
# proto 01), and the kernel's `xpad` claims it and exposes a normal
# "Microsoft X-Box 360 pad" (evdev + js). SDL, and therefore Wine/Proton,
# see a standard Xbox 360 pad — verified with sdl-jstest on this machine.
#
# CONSEQUENCE: XInput mode does not expose C, Z or the four back paddles as
# separate buttons. xpad has no Flydigi mapping in mainline (the Vader
# flavour patch was never merged), so those bits are dropped. The paddles
# only reach a game as whatever they were bound to *on the controller*.
#
# PADDLES, AND WHY THERE IS NO DRIVER HERE
# ----------------------------------------
# This kernel is `linux-cachyos-eac`: a prebuilt, CachyOS-signed binary with
# no build tree, and the machine runs with lockdown=integrity. Out-of-tree
# modules (the old hid-vader3, a patched xpad, xpadneo) therefore cannot be
# built against it and would be refused at load. The previous revision of
# this file installed exactly those; `modprobe hid-vader3` on the running
# system answers "Module hid-vader3 not found", because it was built for a
# different kernelPackages.
#
# The two paths that do work:
#   * DInput mode — hold O + A until the LED turns blue. The pad then
#     reports C, Z, M1-M4 and Home as real HID buttons (and Steam Input has
#     supported them since its 2024-06 beta). No driver needed; map them
#     with input-remapper or in-game.
#   * XInput mode — bind the paddles on the controller itself with Space
#     Station (Windows/Android). The binding is stored on the pad, so it
#     then works everywhere, Linux included, with full XInput compatibility.
#
# `flydigictl` is the one Linux-side configuration tool that works in
# XInput mode: LEDs, brightness and per-stick deadzones over the vendor
# protocol (it unbinds xpad for the duration of a command). Key remapping
# is not implemented upstream, so it is not a Space Station replacement for
# paddles.
{ config, lib, pkgs, ... }:

let
  cfg = config.hardware.vader3-pro;
  vaderMac = "A4:C1:38:30:E4:3B";
in
{
  options.hardware.vader3-pro = {
    # Default off: features.nix (my.features.vader3Pro, default false) drives
    # this via `hardware.vader3-pro.enable = lib.mkDefault cfg.vader3Pro`
    # (see modules/features.nix).
    enable = lib.mkEnableOption "Flydigi Vader 3 Pro support (USB XInput gamepad, flydigictl, DInput remapping, Bluetooth pairing)";

    mac = lib.mkOption {
      type = lib.types.str;
      default = vaderMac;
      description = "Bluetooth MAC of the Vader 3 Pro (BLE name Flydigi VADER3P). Update if yours differs (see `bluetoothctl devices`).";
    };

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.flydigictl;
      defaultText = lib.literalExpression "pkgs.flydigictl";
      description = "flydigictl package providing the `flydigictl` CLI and the `flydigid` daemon.";
    };
  };

  config = lib.mkIf cfg.enable {
    # --- Bluetooth (kept for the wireless/DInput-over-BT path) -----------
    # BlueZ defaults are usually fine, but a manual `pairable off` sticks and
    # then `pair`/`connect` can never succeed.
    hardware.bluetooth = {
      enable = lib.mkDefault true;
      powerOnBoot = lib.mkDefault true;
      settings.General = {
        Experimental = lib.mkDefault true;
        FastConnectable = lib.mkDefault true;
        JustWorksRepairing = lib.mkDefault "always";
      };
      input.General = {
        ClassicBondedOnly = lib.mkDefault false;
        UserspaceHID = lib.mkDefault true;
        IdleTimeout = lib.mkDefault 0;
      };
    };

    # The Vader advertises as BLE HID "Flydigi VADER3P" and as BR/EDR "Xbox
    # Wireless Controller" in XInput mode. Xbox-compat over BT needs ERTM
    # disabled, else the link drops instantly with "ACL packet for unknown
    # connection handle".
    boot.extraModprobeConfig = lib.mkAfter ''
      options bluetooth disable_ertm=1
      options btusb enable_autosuspend=0
    '';

    hardware.steam-hardware.enable = lib.mkDefault true;
    hardware.enableRedistributableFirmware = lib.mkDefault true;

    # Steam's rules cover Flydigi USB (04b4) but not the Bluetooth hidraw
    # path (04B4:2412) nor the D-Input VID (D7D7:0041); grant the session
    # access to both so Steam and input-remapper work without root.
    services.udev.extraRules = ''
      # A controller that keeps disappearing from the bus ("not detected") is
      # usually USB autosuspend, not a missing driver: keep the pad and the
      # Flydigi dongle powered. 045e:028e is how the pad itself enumerates in
      # XInput mode; 37d7 is Flydigi's own vendor id.
      ACTION=="add|change", SUBSYSTEM=="usb", ATTR{idVendor}=="045e", ATTR{idProduct}=="028e", ATTR{power/control}="on"
      ACTION=="add|change", SUBSYSTEM=="usb", ATTR{idVendor}=="37d7", ATTR{power/control}="on"
      KERNEL=="hidraw*", KERNELS=="*04B4:2412*", MODE="0660", TAG+="uaccess"
      KERNEL=="hidraw*", KERNELS=="*D7D7:0041*", MODE="0660", TAG+="uaccess"
      KERNEL=="hidraw*", KERNELS=="*37D7:*", MODE="0660", TAG+="uaccess"
      KERNEL=="hidraw*", KERNELS=="*045E:028E*", MODE="0660", TAG+="uaccess"
    '';

    # DInput-mode paddles arrive as spare key codes (BTN_TRIGGER_HAPPY /
    # KEY_*), so a remapper is how they become game bindings.
    services.input-remapper.enable = lib.mkDefault true;

    # --- flydigictl: LEDs, brightness, deadzones -------------------------
    # Root daemon on the system bus; the CLI is a thin client. libusb needs
    # the device exclusively, so the daemon unbinds xpad, sends the command
    # and rebinds it.
    services.dbus.packages = [ cfg.package ];

    systemd.services.flydigid = {
      description = "flydigictl daemon (Flydigi controller configuration)";
      wantedBy = [ "multi-user.target" ];
      after = [ "dbus.service" ];
      requires = [ "dbus.service" ];
      serviceConfig = {
        Type = "dbus";
        BusName = "com.pipe01.flydigi.Gamepad";
        ExecStart = "${cfg.package}/bin/flydigid";
        Restart = "on-failure";
        RestartSec = 2;
      };
    };

    environment.systemPackages = [
      cfg.package
      pkgs.evtest
      pkgs.input-remapper
      pkgs.antimicrox
    ];

    # Enforce pairable/connectable after bluetoothd is up (btmgmt cannot be
    # used while bluetoothd holds the mgmt socket).
    systemd.services.bluetooth-pairable = {
      description = "Ensure Bluetooth controller stays pairable/connectable (Vader 3 Pro)";
      wantedBy = [ "multi-user.target" ];
      after = [ "bluetooth.service" ];
      requires = [ "bluetooth.service" ];
      serviceConfig.Type = "oneshot";
      script = ''
        ${pkgs.bluez}/bin/bluetoothctl pairable on || true
      '';
    };

    # Auto-trust + auto-connect the known Vader 3 Pro after boot. `connect`
    # (not just `pair`) is what succeeds for this LE HID device.
    systemd.services.vader3-pro-autoconnect = {
      description = "Auto-trust and auto-connect Flydigi Vader 3 Pro (${cfg.mac})";
      wantedBy = [ "multi-user.target" ];
      after = [ "bluetooth.service" "bluetooth-pairable.service" "network-online.target" ];
      requires = [ "bluetooth.service" ];
      startLimitBurst = 3;
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        # Don't block boot/switch for minutes when the controller is off.
        TimeoutStartSec = "25s";
      };
      script = ''
        MAC="${cfg.mac}"
        CTL="${pkgs.bluez}/bin/bluetoothctl"
        TIMEOUT="${pkgs.coreutils}/bin/timeout"
        for i in $(seq 1 10); do $CTL show >/dev/null 2>&1 && break; sleep 1; done
        $CTL pairable on || true
        $CTL trust "$MAC" || true
        for i in $(seq 1 2); do
          $TIMEOUT 8 $CTL connect "$MAC" && break
          sleep 2
        done
        exit 0
      '';
    };
  };

  meta.maintainers = [ ];
}
