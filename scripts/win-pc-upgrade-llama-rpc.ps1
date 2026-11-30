# scripts/win-pc-upgrade-llama-rpc.ps1 -- update the Windows ggml-rpc-server.
#
# RUN THIS ON THE WINDOWS PC (elevated PowerShell). It is deliberately not a
# remote-execution tool: ggml RPC on port 47613 is a tensor-compute protocol
# and has no file-transfer or command channel, so it cannot push its own
# upgrade. Reach the Windows box with whatever management channel you have
# (RDP, OpenSSH Server, WinRM, SMB) and run this there.
#
# What it does:
#   1. stops the scheduled task and any running ggml-rpc-server,
#   2. backs up the current exe/dll files,
#   3. downloads the matching llama.cpp Windows release,
#   4. copies its exe/dll files over the install directory,
#   5. optionally replaces the firewall rule's allowed client address,
#   6. starts the task again.
#
# The build number is the compatibility knob: the client and server must
# agree on the RPC protocol major version.
#
#   build    llama.cpp   RPC protocol
#   b11429   v0.6.0      7.0.0   (old; no LFM3 support)
#   b12110   v0.9.0      8.0.1   (current; what pkgs/llama-cpp-rpc uses)
#
# Example (Intel Arc, update to the current build and allow the NixOS box):
#   powershell -ExecutionPolicy Bypass -File .\win-pc-upgrade-llama-rpc.ps1 `
#     -Backend sycl            # -ClientIP optional; dramatis.local is resolved
#
#Requires -RunAsAdministrator
[CmdletBinding()]
param(
    [string]$Build = "b12110",

    [ValidateSet("vulkan", "sycl")]
    [string]$Backend = "vulkan",

    [string]$InstallDir = "C:\llama-rpc",

    [string]$TaskName = "llama-rpc",

    # Current LAN address(es) of the NixOS client. If supplied, the firewall
    # rule is rewritten to admit only these addresses.
    [string[]]$ClientIP = @()
)

$ErrorActionPreference = "Stop"

# `-File` passes "a,b" through as one string while `-Command` may bind a real
# array, so normalise both call styles into a clean list of addresses.
$ClientIP = @(
    foreach ($entry in $ClientIP) {
        foreach ($part in ($entry -split '[,; ]+')) {
            if ($part.Trim()) { $part.Trim() }
        }
    }
)

$asset = "llama-$Build-bin-win-$Backend-x64.zip"
$url = "https://github.com/ggml-org/llama.cpp/releases/download/$Build/$asset"
$stamp = Get-Date -Format "yyyyMMdd-HHmmss"
$work = Join-Path $env:TEMP "llama-rpc-$Build-$stamp"
$zip = Join-Path $work $asset

Write-Host "llama-rpc upgrade: $Build ($Backend)"
Write-Host "  source: $url"
Write-Host "  target: $InstallDir"

if (-not (Test-Path -LiteralPath $InstallDir)) {
    throw "Install directory not found: $InstallDir. Pass -InstallDir with the directory that holds ggml-rpc-server.exe."
}

# 1. Stop the service and any stray process. A running server holds the exe
# open, so the copy below would fail otherwise.
$task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
if ($task) {
    Write-Host "  stopping scheduled task $TaskName"
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
} else {
    Write-Warning "Scheduled task '$TaskName' not found; stop ggml-rpc-server manually if it is running."
}
Get-Process -Name "ggml-rpc-server" -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Seconds 2

# 2. Back up what is there now.
$backup = Join-Path $InstallDir "backup-$stamp"
New-Item -ItemType Directory -Path $backup -Force | Out-Null
Get-ChildItem -LiteralPath $InstallDir -File |
    Where-Object { $_.Extension -in ".exe", ".dll" } |
    Copy-Item -Destination $backup -Force
Write-Host "  backup: $backup"

# 3. Download and extract.
New-Item -ItemType Directory -Path $work -Force | Out-Null
Write-Host "  downloading..."
Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
Expand-Archive -LiteralPath $zip -DestinationPath $work -Force

# Recent Windows release zips are flat (the exe/dll files sit at the archive
# root) while older ones nest them under llama-<build>/. Accept either: pick
# the nested directory when it exists, otherwise use the extraction root.
$src = Get-ChildItem -LiteralPath $work -Directory |
    Where-Object { $_.Name -like "llama-*" } |
    Select-Object -First 1
if (-not $src) {
    $src = Get-Item -LiteralPath $work
}

# 4. Replace only the runtime binaries. Anything else in InstallDir (models,
# logs, a config) is left alone.
$copied = 0
Get-ChildItem -LiteralPath $src.FullName -File |
    Where-Object { $_.Extension -in ".exe", ".dll" } |
    ForEach-Object {
        Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $InstallDir $_.Name) -Force
        $copied++
    }
Write-Host "  copied $copied file(s)"

$server = Join-Path $InstallDir "ggml-rpc-server.exe"
if (-not (Test-Path -LiteralPath $server)) {
    throw "ggml-rpc-server.exe is still missing from $InstallDir."
}

# 5. Start it again before touching the firewall. A firewall error must never
# leave the peer down: the binaries are already replaced at this point.
if (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue) {
    Start-ScheduledTask -TaskName $TaskName
    Write-Host "  started scheduled task $TaskName"
} else {
    Write-Warning "Start ggml-rpc-server manually:"
    Write-Warning "  `"$server`" -H <LAN address> -p 47613 -d $($Backend.ToUpper())0,CPU"
}

# 6. Keep the firewall rule in sync with the client address. The rule must
# admit only the NixOS box, never the whole LAN -- the RPC server has no
# authentication. A failure here is reported, not fatal: the old rule stays
# in place and the peer keeps working for the previous address.
# Resolve the client's current address when the caller passed none: the NixOS
# box is DHCP with a randomised MAC, so a hardcoded address rots.
if ($ClientIP.Count -eq 0) {
    try {
        $ClientIP = @([System.Net.Dns]::GetHostAddresses('dramatis.local') |
            Where-Object { $_.AddressFamily -eq 'InterNetwork' } |
            ForEach-Object { $_.IPAddressToString })
    } catch { }
}
if ($ClientIP.Count -gt 0) {
    try {
        $rule = Get-NetFirewallRule -DisplayName "llama-rpc" -ErrorAction SilentlyContinue
        if ($rule) {
            Set-NetFirewallRule -DisplayName "llama-rpc" -RemoteAddress $ClientIP
            Write-Host "  firewall rule 'llama-rpc' now admits $($ClientIP -join ', ')"
        } else {
            New-NetFirewallRule -DisplayName "llama-rpc" -Direction Inbound `
                -Action Allow -Protocol TCP -LocalPort 47613 -RemoteAddress $ClientIP | Out-Null
            Write-Host "  created firewall rule 'llama-rpc' for $($ClientIP -join ', ')"
        }
    } catch {
        Write-Warning "  firewall update failed: $($_.Exception.Message)"
        Write-Warning "  the rule still admits the previous address; fix it with:"
        Write-Warning "    Set-NetFirewallRule -DisplayName 'llama-rpc' -RemoteAddress <ip1>,<ip2>"
    }
}

Write-Host "Done. The NixOS watcher should pick the peer up within ~30 seconds."
Write-Host "If it still fails, the client build and this build disagree on the RPC protocol."
