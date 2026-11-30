# Stop disabled feature-stack services during activation.
#
# When a stack is switched off, NixOS no longer generates the new
# service units. This guarantees previously running units are stopped
# instead of lingering as ghosts.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  platformUnits = map (u: "${u}.service") [
    "platform"
    "platform-memory-worker"
    "platform-secret-init"
    "platform-lv-secret-init"
    "platform-pgvector-init"
    "platform-devices-init"
    "platform-review-init"
    "platform-tls-init"
  ] ++ [ "platform-memory-worker.timer" ];

  anubisUnits = map (u: "${u}.service") [
    "anubis"
    "platform-anubis-key-init"
  ];

  ageUnits = map (u: "${u}.service") [
    "age-serve"
    "agevision"
  ];

  remoteUnits = [ "tailscale-serve.service" ];

  supportAiUnits = [
    "tailscale-model-gateway.service"
    "llama-server.service"
    "llama-rpc-front.service"
    "llama-rpc-fetch.service"
    "llama-rpc-idle.service"
    "llama-rpc-watch.service"
  ] ++ [ "llama-rpc.socket" "llama-rpc-idle.timer" "llama-rpc-watch.timer" ];

  inferenceUnits = map (u: "${u}.service") [
    "ollama"
    "inference-models"
    "sidecar-fetch"
    "llama-sidecar-embed"
    "llama-sidecar-rerank"
    "llama-sidecar-decision"
    "llama-sidecar-classify"
    "inference-load-detect"
  ] ++ [ "inference-load-detect.timer" ];

  stopUnits =
    lib.optionals (!config.myPlatform.enable) platformUnits
    ++ lib.optionals (!config.myPlatform.anubis.enable) anubisUnits
    ++ lib.optionals (!config.myPlatform.ageServe.enable) ageUnits
    ++ lib.optionals (!config.myRemoteAccess.enable) remoteUnits
    ++ lib.optionals (!config.my.features.supportAi) supportAiUnits
    ++ lib.optionals (!config.myInference.enable) inferenceUnits;

  unitArgs = lib.concatStringsSep " " stopUnits;
in {
  system.activationScripts.feature-stack-shutdown =
    lib.mkIf (stopUnits != []) {
      deps = [ "etc" ];
      text = ''
        if [ -d /run/systemd/system ]; then
          ${pkgs.systemd}/bin/systemctl stop ${unitArgs} >/dev/null 2>&1 || true
          ${pkgs.systemd}/bin/systemctl daemon-reload >/dev/null 2>&1 || true
        fi
      '';
    };
}
