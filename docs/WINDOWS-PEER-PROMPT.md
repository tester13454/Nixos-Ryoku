# Prompt to hand to the Windows-side AI

Paste the fenced block below into the AI on the Windows PC, in an **elevated**
PowerShell session (the AI must be able to run Administrator commands).

Before pasting, replace these two placeholders:

| Placeholder        | Value                                                   |
|--------------------|---------------------------------------------------------|
| `<ADMIN_USER>`     | the existing local account that is in Administrators     |
| `<WINDOWS_LAN_IP>` | the Windows box's LAN address (currently 192.168.1.108)  |

The NixOS client's address is NOT stable: it comes from DHCP and
`modules/spectrum-bypass.nix` randomises its Wi-Fi MAC, so it can change after
any reconnect. The prompt therefore scopes SSH to the LAN subnet
`192.168.1.0/24` (SSH is key-only, so a subnet scope is not a weak point) and
scopes the unauthenticated RPC port to the client's current address, resolved
from its mDNS name `dramatis.local`. Earlier copies of this prompt scoped SSH
to the individual address `192.168.1.100` / `192.168.1.112`; that is what
silently locked the owner out of win-pc on 2026-11-16.

Everything the prompt installs is owned by the machine's owner: a key-only
SSH service bound to the LAN, restricted to the NixOS box's address, plus the
same firewall scoping for the compute port. Nothing is exposed to the
internet and nothing is hidden — that is the difference between remote
administration and a backdoor.

---

````text
You are setting up this Windows PC as a permanent compute peer for a Linux
machine on the same LAN, and as a remotely administrable box for its owner.
Do every step for real and verify each one before moving on. If a step cannot
be completed, stop and report exactly what failed; do not skip ahead.

CONTEXT
-------
- This PC (Windows) will run `ggml-rpc-server` from llama.cpp. A Linux box on
  the LAN runs `llama-server` as the RPC client and sends model tensors here.
  All inference happens on this PC.
- The Linux box is `dramatis` and answers to `dramatis.local` over mDNS. Do
  NOT hardcode its LAN address: it is DHCP and its MAC is randomised, so the
  address changes. Addresses in older notes (192.168.1.100, 192.168.1.112)
  are stale -- both were the same machine.
- RPC port: TCP 47613. This protocol has NO authentication and NO encryption.
  It must be reachable from the Linux box only, never from the LAN at large
  and never from the internet.
- The Linux box must also be able to log in here over SSH **as an
  administrator**, to update the RPC binaries and run maintenance commands.
  The owner of this PC has authorised this. Implement it as a properly
  secured, key-only SSH service restricted to the Linux box's address.
- Target llama.cpp build: b12110 (llama.cpp v0.9.0), which speaks RPC protocol
  8.0.1. The Linux client is exactly this build. An older b11429 server may
  already be installed here (protocol 7.0.0); it must be replaced, because a
  protocol mismatch makes the Linux client abort.

GROUND RULES
------------
1. Run everything elevated. First assert that you are:
     if (-not ([Security.Principal.WindowsPrincipal]
         [Security.Principal.WindowsIdentity]::GetCurrent()
       ).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
       throw 'This must run in an elevated PowerShell session.'
     }
2. Be idempotent: every step must be safe to run twice.
3. Do not lock the owner out. Never disable password authentication, RDP, or
   the existing administrator account before key-based SSH is proven to work.
   Keep a working local/RDP login path at all times.
4. Never open a port to the whole internet. Never port-forward anything on the
   router. Firewall rules must be scoped to the Linux box's addresses.
5. Do not use `0.0.0.0` unless step 5 explicitly says to.
6. Report at the end using the required template.

STEP 1 - INVENTORY (record, do not change anything)
---------------------------------------------------
    Get-ComputerInfo | Select-Object CsName, WindowsProductName, OsBuildNumber,
        CsTotalPhysicalMemory
    Get-NetIPAddress -AddressFamily IPv4 |
        Where-Object { $_.IPAddress -notlike '127.*' } |
        Select-Object InterfaceAlias, IPAddress, PrefixLength, PrefixOrigin
    Get-NetAdapter | Select-Object Name, Status, LinkSpeed
    Get-CimInstance Win32_VideoController | Select-Object Name, DriverVersion

Note whether the LAN address came from DHCP (`PrefixOrigin = Dhcp`) or is
static/manual. Also check whether anything is already installed:
    Get-ScheduledTask -TaskName 'llama-rpc' -ErrorAction SilentlyContinue
    Get-Service sshd -ErrorAction SilentlyContinue
    Get-NetFirewallRule -DisplayName '*llama*','*OpenSSH*' -ErrorAction SilentlyContinue |
        Select-Object DisplayName, Enabled, Direction, Action

STEP 2 - INSTALL AND HARDEN OpenSSH SERVER
------------------------------------------
Install the optional feature if it is missing:
    $cap = Get-WindowsCapability -Online -Name 'OpenSSH.Server*'
    if ($cap.State -ne 'Installed') { Add-WindowsCapability -Online -Name $cap.Name }

If that capability is unavailable on this edition, stop and report it; the
fallback is the Win32-OpenSSH MSI from
https://github.com/PowerShell/Win32-OpenSSH/releases - do not improvise a
different SSH product.

Make the service permanent and start it:
    Set-Service -Name sshd -StartupType Automatic
    Start-Service sshd

Authorise this exact public key (the Linux box's key, one line, no BOM):
    ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEIUfLJazY3kUvNkLUYbVR8QWh0MGzV7iOHmVUlGjqvI mst@nixos

Because <ADMIN_USER> is an administrator, sshd reads
C:\ProgramData\ssh\administrators_authorized_keys, not the user profile.
Write it without a BOM and lock the ACL down to Administrators + SYSTEM
(use SIDs so this works on non-English Windows):

    $key = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEIUfLJazY3kUvNkLUYbVR8QWh0MGzV7iOHmVUlGjqvI mst@nixos'
    $akf = 'C:\ProgramData\ssh\administrators_authorized_keys'
    $utf8 = New-Object System.Text.UTF8Encoding $false
    if (-not (Test-Path -LiteralPath $akf)) {
        [IO.File]::WriteAllText($akf, $key + "`n", $utf8)
    } elseif (-not (Select-String -LiteralPath $akf -SimpleMatch $key -Quiet)) {
        [IO.File]::AppendAllText($akf, $key + "`n", $utf8)
    }
    icacls $akf /inheritance:r
    icacls $akf /grant '*S-1-5-32-544:F' '*S-1-5-18:F'

Back up sshd_config, then set these in the *global* section. Important:
sshd_config ends with a `Match Group administrators` block, so settings must be
inserted BEFORE the first `Match` line, never appended to the file.

    $cfg = "$env:ProgramData\ssh\sshd_config"
    Copy-Item -LiteralPath $cfg -Destination "$cfg.bak-$(Get-Date -Format yyyyMMdd-HHmmss)" -Force

    function Set-SshdSetting {
        param([string]$Name, [string]$Value, [string]$Path = "$env:ProgramData\ssh\sshd_config")
        $lines = @(Get-Content -LiteralPath $Path)
        $matchIdx = -1
        for ($i = 0; $i -lt $lines.Count; $i++) {
            if ($lines[$i] -match '^\s*Match\s') { $matchIdx = $i; break }
        }
        $bodyEnd = if ($matchIdx -ge 0) { $matchIdx } else { $lines.Count }
        $new = @(); $done = $false
        for ($i = 0; $i -lt $bodyEnd; $i++) {
            if ($lines[$i] -match ('^\s*#?\s*' + [regex]::Escape($Name) + '\s')) {
                if (-not $done) { $new += "$Name $Value"; $done = $true }
            } else { $new += $lines[$i] }
        }
        if (-not $done) { $new += "$Name $Value" }
        if ($matchIdx -ge 0) { $new += $lines[$matchIdx..($lines.Count - 1)] }
        Set-Content -LiteralPath $Path -Value $new -Encoding ascii
    }

    Set-SshdSetting 'PubkeyAuthentication' 'yes'
    Set-SshdSetting 'PasswordAuthentication' 'no'
    Set-SshdSetting 'PermitEmptyPasswords' 'no'
    Set-SshdSetting 'PermitRootLogin' 'no'
    Set-SshdSetting 'AllowUsers' '<ADMIN_USER>'

Do NOT change PasswordAuthentication to `no` in this same pass if you have not
yet proven key login works - see STEP 3. Setting it now is fine only if you
will immediately validate, and the account's password and RDP remain intact as
a fallback. RDP is untouched by OpenSSH settings, so the owner can always get
back in.

Make SSH give a PowerShell admin shell by default (so remote commands are
PowerShell and are elevated, as Windows OpenSSH does for Administrators):
    New-Item -Path 'HKLM:\SOFTWARE\OpenSSH' -Force | Out-Null
    New-ItemProperty -Path 'HKLM:\SOFTWARE\OpenSSH' -Name DefaultShell `
        -Value 'C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe' `
        -PropertyType String -Force | Out-Null

Validate the config, restart, and check it actually listens:
    & "$env:SystemRoot\System32\OpenSSH\sshd.exe" -t
    Restart-Service sshd
    Get-NetTCPConnection -LocalPort 22 -State Listen

If `sshd -t` reports an error, restore the newest sshd_config backup and fix
the syntax before continuing.

STEP 3 - FIREWALL FOR SSH (BEFORE TESTING LOGIN)
------------------------------------------------
Scope SSH to the LAN subnet, and keep the rule enabled on all profiles.
Do NOT scope it to the Linux box's individual address: that address is DHCP
and its MAC is randomised, so a per-address rule silently drops the owner the
next time it changes -- exactly how this link died on 2026-11-16. SSH is
key-only here, so a subnet scope is not a meaningful weakening.
    $sshScope = '192.168.1.0/24'
    $r = Get-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' -ErrorAction SilentlyContinue
    if (-not $r) {
        $r = Get-NetFirewallRule -DisplayName 'OpenSSH SSH Server (sshd)' -ErrorAction SilentlyContinue
    }
    if ($r) {
        Set-NetFirewallRule -Name $r.Name -Enabled True -RemoteAddress $sshScope -Profile Any
    } else {
        New-NetFirewallRule -DisplayName 'OpenSSH SSH Server (sshd)' -Direction Inbound `
            -Action Allow -Protocol TCP -LocalPort 22 -RemoteAddress $sshScope -Profile Any
    }

Confirm the scope actually landed:
    Get-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' |
        ForEach-Object { $_ | Get-NetFirewallAddressFilter } |
        Select-Object RemoteAddress

Then make it self-healing, so a stray re-run of a re-pointing helper cannot
lock the owner out again: deploy `scripts/win-pc-assert-ssh-firewall.ps1`
from this repo to `C:\ProgramData\ssh\Assert-SshFirewall.ps1` and register it
as a SYSTEM scheduled task named `win-pc-ssh-firewall-guard` (boot + every 15
minutes; install commands are in the script header). It re-asserts the subnet
scope and starts `sshd` if it is not running.

Now the owner/verifier will test key login **from the Linux box**:

    ssh -o BatchMode=yes <ADMIN_USER>@<WINDOWS_LAN_IP> 'whoami /groups | findstr /i "S-1-16-12288"'

`S-1-16-12288` means the session is elevated (High integrity). It should print
the group line. If that test has not been done yet, leave password auth as it
was and report "awaiting key-login verification" instead of claiming success.

STEP 4 - INSTALL llama.cpp b12110 (RPC SERVER)
----------------------------------------------
Install directory: C:\llama-rpc

Prefer the SYCL build (Intel Arc and other Intel GPUs get XMX through
Level-Zero; the Vulkan path is much slower for this workload):

    llama-b12110-bin-win-sycl-x64.zip
    https://github.com/ggml-org/llama.cpp/releases/download/b12110/llama-b12110-bin-win-sycl-x64.zip

Fallback:
    llama-b12110-bin-win-vulkan-x64.zip
    https://github.com/ggml-org/llama.cpp/releases/download/b12110/llama-b12110-bin-win-vulkan-x64.zip

Rules:
- Install exactly one archive. Do not merge files from both into one
  directory; if you switch backends, remove the exe/dll files first.
- Keep the archive's flat layout: every exe and dll must sit directly in
  C:\llama-rpc, because the executables load their backend DLLs from their own
  directory.
- Back up any existing install to C:\llama-rpc\backup-<timestamp> first.
- Stop an existing scheduled task and any running ggml-rpc-server before
  replacing files (a running exe cannot be overwritten).

Useful sequence:
    $build = 'b12110'; $backend = 'sycl'
    $dir = 'C:\llama-rpc'
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
    Stop-ScheduledTask -TaskName 'llama-rpc' -ErrorAction SilentlyContinue
    Get-Process -Name 'ggml-rpc-server' -ErrorAction SilentlyContinue | Stop-Process -Force
    $zip = Join-Path $env:TEMP "llama-$build-bin-win-$backend-x64.zip"
    Invoke-WebRequest -Uri "https://github.com/ggml-org/llama.cpp/releases/download/$build/llama-$build-bin-win-$backend-x64.zip" -OutFile $zip -UseBasicParsing
    $tmp = Join-Path $env:TEMP "llama-$build-extract"
    if (Test-Path $tmp) { Remove-Item $tmp -Recurse -Force }
    Expand-Archive -LiteralPath $zip -DestinationPath $tmp -Force
    $src = Get-ChildItem $tmp -Directory | Where-Object Name -like 'llama-*' | Select-Object -First 1
    Copy-Item -LiteralPath (Join-Path $src.FullName '*') -Destination $dir -Force -Recurse

Detect the real device names. This is the authoritative source - do not guess:
    & 'C:\llama-rpc\llama-server.exe' --list-devices

You need two names: the GPU device (SYCL0, or Vulkan0, or similar) and CPU.
If SYCL prints no device at all, the Intel compute runtime is missing: fall
back to the Vulkan archive and use Vulkan0.
Record the build to prove it is the right one:
    & 'C:\llama-rpc\llama-server.exe' --version
It must report build 12110.

STEP 5 - RUN IT AS A PERMANENT SERVICE
--------------------------------------
Register a boot-time scheduled task running as SYSTEM, with restart on
failure. Replace <GPU_DEVICE> with the name from step 4, and <THREADS> with a
sensible CPU thread count.

For binding: if the LAN address is static (or has a DHCP reservation), bind to
it directly, e.g. -H <WINDOWS_LAN_IP>. If the address is DHCP-assigned, bind
-H 0.0.0.0 instead and rely on the firewall (step 6) as the only control -
otherwise the service fails to start whenever the lease changes.

    $ip = '<WINDOWS_LAN_IP>'   # or '0.0.0.0' when DHCP-assigned
    $gpu = '<GPU_DEVICE>'
    $threads = [Environment]::ProcessorCount
    $action = New-ScheduledTaskAction -Execute 'C:\llama-rpc\ggml-rpc-server.exe' `
        -Argument "-H $ip -p 47613 -d $gpu,CPU -t $threads" -WorkingDirectory 'C:\llama-rpc'
    $trigger = New-ScheduledTaskTrigger -AtStartup
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries `
        -DontStopIfGoingOnBatteries -StartWhenAvailable -MultipleInstances IgnoreNew `
        -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) `
        -ExecutionTimeLimit ([TimeSpan]::Zero)
    $principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
    Register-ScheduledTask -TaskName 'llama-rpc' -Action $action -Trigger $trigger `
        -Settings $settings -Principal $principal -Force

Start it and confirm it is really listening:
    Start-ScheduledTask -TaskName 'llama-rpc'
    Start-Sleep -Seconds 3
    Get-ScheduledTaskInfo -TaskName 'llama-rpc'
    Get-NetTCPConnection -LocalPort 47613 -State Listen
    Get-Process -Name 'ggml-rpc-server'

For the extra watchdog layer, copy `scripts/win-pc-persist-llama-rpc.ps1` to
`C:\llama-rpc\tools` and run it elevated after this step. It keeps the boot
task, adds a SYSTEM watchdog every five minutes, and enables `sshd` service
recovery. See `docs/LLAMA-RPC.md` for the details.

Note `-d $gpu,CPU` exposes BOTH the card and this machine's RAM. Both are
needed: the client allocates the model across them. Without the CPU entry the
peer cannot take any of the model.

Do not add `-c` (local tensor disk cache) unless asked; it is not required for
a 1.7B model.

STEP 6 - FIREWALL FOR THE RPC PORT
----------------------------------
    # Port 47613 has no authentication, so it stays limited to the Linux box.
    # Resolve its current address rather than hardcoding one that will rot.
    $clientIPs = @([System.Net.Dns]::GetHostAddresses('dramatis.local') |
        Where-Object { $_.AddressFamily -eq 'InterNetwork' } |
        ForEach-Object { $_.IPAddressToString })
    if ($clientIPs.Count -eq 0) { throw 'cannot resolve dramatis.local; stop and report' }
    $name = 'llama-rpc'
    $existing = Get-NetFirewallRule -DisplayName $name -ErrorAction SilentlyContinue
    if ($existing) {
        Set-NetFirewallRule -DisplayName $name -Enabled True -Direction Inbound `
            -Action Allow -Profile Any -RemoteAddress $clientIPs
    } else {
        New-NetFirewallRule -DisplayName $name -Direction Inbound -Action Allow `
            -Protocol TCP -LocalPort 47613 -RemoteAddress $clientIPs -Profile Any
    }

Confirm no other inbound rule exposes 47613:
    Get-NetFirewallPortFilter -Protocol TCP |
        Where-Object { $_.LocalPort -eq 47613 } |
        ForEach-Object { $_ | Get-NetFirewallRule } |
        Select-Object DisplayName, Enabled, Action

STEP 7 - KEEP THE CLIENT ADDRESS IN SYNC (dynamic-IP safety net)
----------------------------------------------------------------
The Linux box gets its address from DHCP and may change. Write a small helper
so the owner can re-point both rules in one command:

Create C:\llama-rpc\tools\Set-NixosClient.ps1:

    #Requires -RunAsAdministrator
    [CmdletBinding()]
    param([string[]]$ClientIP = @())
    $ErrorActionPreference = 'Stop'

    # SSH is key-authenticated, so it is scoped to the whole LAN subnet. Never
    # narrow it to the Linux box's single address: that address is DHCP and its
    # MAC is randomised, so a per-address rule locks the owner out as soon as it
    # changes (win-pc was unreachable for exactly this reason on 2026-11-16).
    $sshScope = '192.168.1.0/24'

    # Port 47613 has no authentication, so it stays limited to the Linux box.
    # Resolve the current address instead of asking the owner to type one.
    if ($ClientIP.Count -eq 0) {
        $ClientIP = @([System.Net.Dns]::GetHostAddresses('dramatis.local') |
            Where-Object { $_.AddressFamily -eq 'InterNetwork' } |
            ForEach-Object { $_.IPAddressToString })
    }
    if ($ClientIP.Count -eq 0) { throw 'cannot resolve dramatis.local; pass -ClientIP explicitly' }

    foreach ($spec in @(
        @{ Name = 'OpenSSH-Server-In-TCP'; DisplayName = 'OpenSSH SSH Server (sshd)'; Port = 22;    Scope = $sshScope },
        @{ Name = $null;                   DisplayName = 'llama-rpc';                   Port = 47613; Scope = ($ClientIP -join ',') }
    )) {
        $rule = $null
        if ($spec.Name) { $rule = Get-NetFirewallRule -Name $spec.Name -ErrorAction SilentlyContinue }
        if (-not $rule) { $rule = Get-NetFirewallRule -DisplayName $spec.DisplayName -ErrorAction SilentlyContinue }
        if ($rule) {
            Set-NetFirewallRule -Name $rule.Name -RemoteAddress $spec.Scope -Enabled True
            Write-Host "updated '$($rule.DisplayName)' to admit $($spec.Scope)"
        } else {
            New-NetFirewallRule -DisplayName $spec.DisplayName -Direction Inbound -Action Allow `
                -Protocol TCP -LocalPort $spec.Port -RemoteAddress $spec.Scope -Profile Any | Out-Null
            Write-Host "created '$($spec.DisplayName)' for $($spec.Scope)"
        }
    }

STEP 8 - WRITE THE UPGRADE SCRIPT
---------------------------------
Create C:\llama-rpc\tools\Update-LlamaRpc.ps1. It replaces the RPC binaries
with a chosen llama.cpp release, backs up the old ones, and restarts the task.
This is how the Linux side will upgrade this peer over SSH.

    #Requires -RunAsAdministrator
    [CmdletBinding()]
    param(
        [string]$Build = 'b12110',
        [ValidateSet('vulkan','sycl')][string]$Backend = 'sycl',
        [string]$InstallDir = 'C:\llama-rpc',
        [string]$TaskName = 'llama-rpc',
        [string[]]$ClientIP = @()
    )
    $ErrorActionPreference = 'Stop'
    $asset = "llama-$Build-bin-win-$Backend-x64.zip"
    $url = "https://github.com/ggml-org/llama.cpp/releases/download/$Build/$asset"
    $stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
    $work = Join-Path $env:TEMP "llama-rpc-$Build-$stamp"
    $zip = Join-Path $work $asset

    if (-not (Test-Path -LiteralPath $InstallDir)) { throw "Missing $InstallDir" }

    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Get-Process -Name 'ggml-rpc-server' -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep -Seconds 2

    $backup = Join-Path $InstallDir "backup-$stamp"
    New-Item -ItemType Directory -Path $backup -Force | Out-Null
    Get-ChildItem -LiteralPath $InstallDir -File |
        Where-Object { $_.Extension -in '.exe','.dll' } |
        Copy-Item -Destination $backup -Force

    New-Item -ItemType Directory -Path $work -Force | Out-Null
    Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
    Expand-Archive -LiteralPath $zip -DestinationPath $work -Force
    $src = Get-ChildItem -LiteralPath $work -Directory |
        Where-Object Name -like 'llama-*' | Select-Object -First 1
    if (-not $src) { throw 'Archive did not contain a llama-* directory' }

    Get-ChildItem -LiteralPath $src.FullName -File |
        Where-Object { $_.Extension -in '.exe','.dll' } |
        ForEach-Object {
            Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $InstallDir $_.Name) -Force
        }

    if ($ClientIP.Count -gt 0) {
        $rule = Get-NetFirewallRule -DisplayName 'llama-rpc' -ErrorAction SilentlyContinue
        if ($rule) { Set-NetFirewallRule -DisplayName 'llama-rpc' -RemoteAddress $ClientIP }
        else {
            New-NetFirewallRule -DisplayName 'llama-rpc' -Direction Inbound -Action Allow `
                -Protocol TCP -LocalPort 47613 -RemoteAddress $ClientIP | Out-Null
        }
    }

    Start-ScheduledTask -TaskName $TaskName
    Start-Sleep -Seconds 2
    & (Join-Path $InstallDir 'llama-server.exe') --version
    Get-NetTCPConnection -LocalPort 47613 -State Listen

STEP 9 - DOCUMENT ON THE MACHINE
--------------------------------
Write C:\llama-rpc\tools\README.txt stating:
- this directory runs the RPC compute peer for the Linux box `dramatis`
  (`dramatis.local`), whose DHCP address changes on its own,
- build b12110 / RPC protocol 8.0.1, and that the client build must match on
  the major protocol version,
- the exact command line the scheduled task runs, including the GPU device
  name you detected,
- how to upgrade: Update-LlamaRpc.ps1 -Build <bNNNNN> -Backend sycl,
- how to re-point the firewall: Set-NixosClient.ps1 (it resolves
  dramatis.local itself; the SSH rule stays on 192.168.1.0/24),
- that port 47613 has no authentication and must stay LAN-scoped,
- that SSH is key-only, admin-only, and restricted to the Linux box.

STEP 10 - FINAL VERIFICATION
----------------------------
Run and record the output of all of these:

    Get-Service sshd | Select-Object Status, StartType
    Get-NetTCPConnection -LocalPort 22,47613 -State Listen
    & 'C:\llama-rpc\llama-server.exe' --version
    & 'C:\llama-rpc\llama-server.exe' --list-devices
    Get-ScheduledTask -TaskName 'llama-rpc' | Select-Object State
    Get-NetFirewallRule -DisplayName 'llama-rpc','OpenSSH*' |
        Select-Object DisplayName, Enabled, Direction, Action
    Get-NetFirewallRule -DisplayName 'llama-rpc','OpenSSH*' |
        ForEach-Object { $_ | Get-NetFirewallAddressFilter } |
        Select-Object RemoteAddress

Then confirm the acceptance criteria:
- exactly one process listening on 47613 and one on 22,
- llama-server --version reports build 12110,
- --list-devices lists the GPU and the CPU,
- port 22 admits 192.168.1.0/24, and port 47613 admits only the Linux box's
  current address,
- the scheduled task is Ready and starts at boot as SYSTEM.

REPORT BACK WITH
----------------
1. Windows edition + build number, CPU, GPU, RAM.
2. LAN address, and whether it is DHCP or static/reserved.
3. Installed backend (sycl or vulkan) and the GPU device name used in -d.
4. Exact ggml-rpc-server command line in the scheduled task.
5. llama-server --version output (must show 12110).
6. llama-server --list-devices output.
7. SSH: service state, whether key login from the Linux box has been
   verified, and the current RemoteAddress scope of port 22.
8. Firewall RemoteAddress scope of port 47613.
9. Any step that failed, with the exact error text.
10. If the LAN address is DHCP, say so clearly - the owner should add a DHCP
    reservation on the router, or accept that the address may change.

Do not claim a step succeeded without command output proving it.
````
