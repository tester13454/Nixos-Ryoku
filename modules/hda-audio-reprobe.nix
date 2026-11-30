{ config, lib, pkgs, ... }:

# The onboard Realtek ALCS1200A codec (PCI 0000:0b:00.6, snd_hda_intel)
# intermittently fails its first probe at boot:
#
#   snd_hda_intel 0000:0b:00.6: azx_get_response timeout, switching to polling mode
#   snd_hda_intel 0000:0b:00.6: No response from codec, disabling MSI
#   snd_hda_intel 0000:0b:00.6: Codec #0 probe error; disabling it...
#   snd_hda_intel 0000:0b:00.6: no codecs initialized
#
# The same controller initializes normally on other boots (e.g. it came up as
# card3 "HD-Audio Generic" with rear mic / line-out / front headphone), so the
# hardware is fine — the codec just isn't ready when the driver first probes it.
# Re-probing after the codec has powered up succeeds. This unit detects any
# snd_hda_intel controller that ended up with no `sound/` node and re-probes it
# (unbind/bind), retrying briefly. On healthy boots it is a no-op.
#
# shortcut: retries are bounded to 4 attempts (~15s) — if a future kernel/BIOS
# needs longer for the codec to power up, raise the attempt count here.
{
  systemd.services.hda-audio-reprobe = {
    description = "Re-probe HDA audio controllers whose codec failed to initialize at boot";
    after = [ "sysinit.target" "systemd-udev-trigger.service" ];
    before = [ "multi-user.target" ];
    wants = [ "systemd-udev-trigger.service" ];
    wantedBy = [ "multi-user.target" ];
    path = [ pkgs.coreutils ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    script = ''
      driver=/sys/bus/pci/drivers/snd_hda_intel

      # A bound snd_hda_intel controller that produced no <dev>/sound/cardN
      # directory is one whose codec probe failed.
      has_missing() {
        for dev in /sys/bus/pci/devices/*; do
          [ -e "$dev/driver" ] || continue
          [ "$(basename "$(readlink "$dev/driver")")" = snd_hda_intel ] || continue
          [ -d "$dev/sound" ] && continue
          return 0
        done
        return 1
      }

      for attempt in 1 2 3 4; do
        has_missing || break
        for dev in /sys/bus/pci/devices/*; do
          [ -e "$dev/driver" ] || continue
          [ "$(basename "$(readlink "$dev/driver")")" = snd_hda_intel ] || continue
          [ -d "$dev/sound" ] && continue
          bdf=$(basename "$dev")
          echo "HDA codec missing on $bdf, re-probing (attempt $attempt)"
          echo "$bdf" > "$driver/unbind" 2>/dev/null || true
          sleep 1
          echo "$bdf" > "$driver/bind" 2>/dev/null || true
        done
        sleep 2
      done

      # Report the final state so a still-broken boot is visible in the journal.
      for dev in /sys/bus/pci/devices/*; do
        [ -e "$dev/driver" ] || continue
        [ "$(basename "$(readlink "$dev/driver")")" = snd_hda_intel ] || continue
        if [ -d "$dev/sound" ]; then
          echo "OK: HDA controller $(basename "$dev") initialized"
        else
          echo "WARN: HDA controller $(basename "$dev") still has no codec after re-probe" >&2
        fi
      done
    '';
  };
}