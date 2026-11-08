{
  lib,
  buildNpmPackage,
  fetchurl,
  makeWrapper,
  nodejs_24,
  procps,
  python3,
  coreutils,
  bash,
}:

buildNpmPackage rec {
  pname = "rea-agents";
  version = "6.7.0";

  src = fetchurl {
    url = "https://registry.npmjs.org/${pname}/-/${pname}-${version}.tgz";
    hash = "sha256-IJWKZtuhoBHlCkhr65Rjo0MSjtNoyYT5QGU2LBP1H5A=";
  };

  nodejs = nodejs_24;
  sourceRoot = "package";

  npmDepsHash = "sha256-7lQMSsyT4s+1YokG1HoT645aoRuVbzyCAmiBFnbKkWI=";

  postPatch = ''
    cp ${./package-lock.json} package-lock.json
    ${nodejs_24}/bin/node -e 'const fs=require("fs");let p=JSON.parse(fs.readFileSync("package.json"));delete p.devDependencies;delete p.optionalDependencies;fs.writeFileSync("package.json",JSON.stringify(p,null,2)+"\n")'
  '';

  dontNpmBuild = true;
  npmRebuildFlags = [ "--ignore-scripts" ];

  nativeBuildInputs = [ makeWrapper ];

  postInstall = ''
    mkdir -p $out/share/rea-agents
    cp -r $out/lib/node_modules/${pname}/skills $out/share/rea-agents/skills

    wrapProgram $out/bin/rea \
      --prefix PATH : ${lib.makeBinPath [ nodejs_24 procps python3 coreutils bash ]}
  '';

  meta = with lib; {
    description = "REA reverse-engineering agent with MCP tools for Ghidra, Hopper, Cutter, LLDB and more";
    homepage = "https://github.com/morluto/rea";
    license = licenses.mit;
    mainProgram = "rea";
    platforms = platforms.linux ++ platforms.darwin;
  };
}
