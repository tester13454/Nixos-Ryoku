{ config, lib, pkgs, ... }:

let
  cfg = config.hardware.vader3-pro;
  vaderMac = "A4:C1:38:30:E4:3B";
  hid-vader3 = config.boot.kernelPackages.callPackage ../pkgs/hid-vader3 { };
in
{
  options.hardware.vader3-pro = {
    # Default off: features.nix (my.features.vader3Pro, default false) drives
    # this via `hardware.vader3-pro.enable = lib.mkDefault cfg.vader3Pro`
    # (see modules/features.nix). An unconditional `default = true` here used
    # to win over that mkDefault and enable the controller stack — plus its
    # boot-time autoconnect retries — on machines that never owned one.
    enable = lib.mkEnableOption "Flydigi Vader 3 Pro Bluetooth fix (Realtek BT + Xbox-compat + auto-reconnect)";

    mac = lib.mkOption {
      type = lib.types.str;
      default = vaderMac;
      description = "Bluetooth MAC of the Vader 3 Pro (BLE name Flydigi VADER3P). Update if yours differs (see `bluetoothctl devices`).";
    };
  };

  config = lib.mkIf cfg.enable {
    # --- Root cause #1: adapter was stuck Pairable:no / Connectable:no / Bondable:no
    # (btmgmt showed only powered/fast-connectable/ssp/br-edr/le, bluetoothctl showed Pairable:no).
    # BlueZ defaults to pairable, but something (manual `pairable off` / desktop toggle) left it off,
    # so `pair`/`connect` could never succeed. Enforce sane BlueZ input settings declaratively.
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

    # --- Root cause #2: Vader advertises as BLE HID "Flydigi VADER3P" (VID 04B4:2412 via uhid)
    # and as BR/EDR "Xbox Wireless Controller" in XInput mode. Xbox-compat over BT needs
    # ERTM disabled (else instant disconnect / "ACL packet for unknown connection handle").
    # xpadneo also provides hid-xpadneo for the XInput mode. Both are harmless for BLE mode.
    hardware.xpadneo.enable = true;
    hardware.steam-hardware.enable = lib.mkDefault true;
    hardware.enableRedistributableFirmware = lib.mkDefault true;

    boot.extraModprobeConfig = lib.mkAfter ''
      options bluetooth disable_ertm=1
      options btusb enable_autosuspend=0
    '';

    # Steam's rules cover Flydigi USB (04b4) but not the Bluetooth hidraw path
    # (KERNELS=="*04B4:2412*") nor the community D-Input VID (D7D7:0041). Add uaccess
    # so Steam / user sessions get rw on the BT hidraw + js nodes without sudo.
    services.udev.extraRules = ''
      KERNEL=="hidraw*", KERNELS=="*04B4:2412*", MODE="0660", TAG+="uaccess"
      KERNEL=="hidraw*", KERNELS=="*D7D7:0041*", MODE="0660", TAG+="uaccess"
      KERNEL=="hidraw*", KERNELS=="*37D7:*", MODE="0660", TAG+="uaccess"
      # Rebind both Vader BT IDs from hid-generic to hid-vader3 so back
      # paddles / C / Z / circle / home appear as BTN_TRIGGER_HAPPY1-8.
      # (Upstream only knew 0005:D7D7:0041; Pro uses 0005:04B4:2412.)
      ACTION=="bind", SUBSYSTEM=="hid", DRIVER!="vader3", KERNEL=="0005:D7D7:0041.*", ATTR{driver/unbind}="%k", ATTR{[drivers/hid:vader3]bind}="%k"
      ACTION=="bind", SUBSYSTEM=="hid", DRIVER!="vader3", KERNEL=="0005:04B4:2412.*", ATTR{driver/unbind}="%k", ATTR{[drivers/hid:vader3]bind}="%k"
      ACTION=="add|change", DRIVERS=="vader3", SUBSYSTEM=="input", TAG+="uaccess"
    '';

    # Out-of-tree HID driver (ahungry/vader3, patched for Pro 04B4:2412).
    # Stock hid-generic exposes paddles as stray keys (KEY_CHANNELUP/TV/CHANNELDOWN/
    # PROGRAM/EJECTCD, BTN_0, KEY_ENTER/CAMERA/RED); hid-vader3 remaps them to
    # BTN_TRIGGER_HAPPY1-8. Requires D-Input mode: rear slider to center, hold
    # circle+A ~3s until reboot, blue status light. White (X-Input) replays
    # SpaceStation bindings instead of native events.
    boot.extraModulePackages = [ hid-vader3 ];
    boot.kernelModules = [ "hid-vader3" ];

    # input-remapper daemon so TRIGGER_HAPPY1-8 can be rebound to keys/macros
    # without Steam (GUI: `input-remapper-gtk`, CLI: `input-remapper`).
    services.input-remapper.enable = lib.mkDefault true;

    environment.systemPackages = with pkgs; [ bluez evtest input-remapper antimicrox ];

    # Enforce pairable/connectable on every boot AFTER bluetoothd is up.
    # (btmgmt can't be used here — bluetoothd holds the mgmt socket, hence bluetoothctl.)
    systemd.services.bluetooth-pairable = {
      description = "Ensure Bluetooth controller stays pairable/connectable (Vader 3 Pro fix)";
      wantedBy = [ "multi-user.target" ];
      after = [ "bluetooth.service" ];
      requires = [ "bluetooth.service" ];
      serviceConfig.Type = "oneshot";
      script = ''
        ${pkgs.bluez}/bin/bluetoothctl pairable on || true
      '';
    };

    # Auto-trust + auto-connect the known Vader 3 Pro after boot + on resume.
    # `connect` (not just `pair`) is what succeeds for this LE HID device — it
    # auto-bonds, creates uhid/0005:04B4:2412 (js1/event27), battery via upower.
    systemd.services.vader3-pro-autoconnect = {
      description = "Auto-trust and auto-connect Flydigi Vader 3 Pro (${cfg.mac})";
      wantedBy = [ "multi-user.target" ];
      after = [ "bluetooth.service" "bluetooth-pairable.service" "network-online.target" ];
      requires = [ "bluetooth.service" ];
      startLimitBurst = 3;
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        # Don't block boot/switch for minutes when controller is off.
        TimeoutStartSec = "25s";
      };
      script = ''
        MAC="${cfg.mac}"
        CTL="${pkgs.bluez}/bin/bluetoothctl"
        TIMEOUT="${pkgs.coreutils}/bin/timeout"
        # Controller may take a few seconds to appear after bluetoothd start.
        for i in $(seq 1 10); do $CTL show >/dev/null 2>&1 && break; sleep 1; done
        $CTL pairable on || true
        $CTL trust "$MAC" || true
        # Retry connect a few times; controller must be awake
        # (rear switch → Bluetooth, HOME hold 3s = fast flash, LED1 solid = linked).
        # Use `timeout` so a missing/powered-off controller can't block
        # `nixos-rebuild switch` (bluetoothctl connect waits ~40s otherwise).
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
