{
  lib,
  pkgs,
  stdenv,
  python3,
  makeWrapper,
  ghidra,
  jdk21,
  procps,
  coreutils,
  bash,
  zenity,
  chromium,
  git,
  curl,
  xdg-utils,
  systemd,
}:

let
  rea-agents = pkgs.callPackage ../rea-agents { };
  opencode = pkgs.callPackage ../opencode { };
in
stdenv.mkDerivation {
  pname = "rea-studio";
  version = "0.1.0";

  src = ./.;

  nativeBuildInputs = [ makeWrapper ];
  dontBuild = true;

  installPhase = ''
    runHook preInstall

    mkdir -p \
      $out/bin \
      $out/share/rea-studio/static \
      $out/share/icons/hicolor/scalable/apps

    cp server.py prompt.md $out/share/rea-studio/
    cp -r static/. $out/share/rea-studio/static/
    cp static/icon.svg $out/share/icons/hicolor/scalable/apps/rea-studio.svg

    makeWrapper ${python3}/bin/python3 $out/bin/rea-studio \
      --add-flags "$out/share/rea-studio/server.py" \
      --prefix PATH : ${lib.makeBinPath [
        python3
        rea-agents
        opencode
        ghidra
        jdk21
        procps
        coreutils
        bash
        zenity
        chromium
        git
        curl
        xdg-utils
        systemd
      ]} \
      --set-default REA_STUDIO_STATIC "$out/share/rea-studio/static" \
      --set-default REA_STUDIO_PROMPT_TEMPLATE "$out/share/rea-studio/prompt.md" \
      --set-default REA_STUDIO_REA_BIN "${rea-agents}/bin/rea" \
      --set-default REA_STUDIO_OPENCODE_BIN "${opencode}/bin/opencode" \
      --set-default REA_STUDIO_GHIDRA_DIR "${ghidra}/lib/ghidra" \
      --set-default REA_STUDIO_JAVA_HOME "${jdk21}" \
      --set-default REA_STUDIO_SKILLS_DIR "${rea-agents}/share/rea-agents/skills" \
      --set-default REA_STUDIO_BASE_URL "http://127.0.0.1:11434/v1"

    cat > $out/bin/rea-studio-open <<EOF
    #!${bash}/bin/bash
    set -u
    export PATH=${lib.makeBinPath [ coreutils curl systemd xdg-utils zenity ]}:/run/current-system/sw/bin:\$PATH
    URL="http://127.0.0.1:''${REA_STUDIO_PORT:-8733}/"
    if ! curl -fsS --max-time 1 "\$URL/healthz" >/dev/null 2>&1; then
      systemctl --user start rea-studio.service >/dev/null 2>&1 || true
      for _ in \$(seq 1 50); do
        if curl -fsS --max-time 1 "\$URL/healthz" >/dev/null 2>&1; then
          break
        fi
        sleep 0.2
      done
    fi
    if ! curl -fsS --max-time 1 "\$URL/healthz" >/dev/null 2>&1; then
      if command -v zenity >/dev/null 2>&1; then
        zenity --error --title="REA Studio" \
          --text="REA Studio did not start. Run nixos-rebuild switch, then check: systemctl --user status rea-studio" >/dev/null 2>&1 || true
      fi
      echo "REA Studio did not start at \$URL" >&2
      exit 1
    fi
    mkdir -p "\$HOME/.local/share/rea-studio/chromium"
    if [ -x "${chromium}/bin/chromium" ]; then
      exec "${chromium}/bin/chromium" \\
        --app="\$URL" \\
        --class=ReaStudio \\
        --no-first-run \\
        --no-default-browser-check \\
        --user-data-dir="\$HOME/.local/share/rea-studio/chromium" \\
        "\$@"
    fi
    exec xdg-open "\$URL"
    EOF
    chmod +x $out/bin/rea-studio-open

    runHook postInstall
  '';

  meta = with lib; {
    description = "Local web UI for the REA reverse-engineering agent (Ghidra + local model endpoint + opencode)";
    homepage = "https://github.com/morluto/rea";
    license = licenses.mit;
    mainProgram = "rea-studio";
    platforms = platforms.linux;
  };
}
