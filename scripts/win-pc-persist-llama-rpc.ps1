# scripts/win-pc-persist-llama-rpc.ps1 -- make the Windows RPC peer survive reboots.
#
# Run this ON the Windows PC in an elevated PowerShell. It assumes the main
# "llama-rpc" task already exists (see docs/WINDOWS-PEER-PROMPT.md) and adds
# redundancy around it:
#
#   1. the main task keeps its boot trigger and restart-on-failure policy,
#      and is re-registered with explicit battery/start-when-available
#      settings so a missed boot start is retried;
#   2. a second SYSTEM task, "llama-rpc-watchdog", runs at boot and every
#      five minutes and restarts the main task if the process or its TCP
#      listener disappears;
#   3. OpenSSH's service gets Windows service recovery actions, so the
#      management channel comes back if sshd crashes.
#
# The watchdog deliberately does NOT restart the server just because a TCP
# connect fails: ggml-rpc-server has a one-connection backlog and a connected
# llama-server can make a probe time out while the peer is healthy. It checks
# the process plus the listening socket instead.
#
# Example:
#   powershell -ExecutionPolicy Bypass -File .\win-pc-persist-llama-rpc.ps1
#
#Requires -RunAsAdministrator
[CmdletBinding()]
param(
    [string]$TaskName = "llama-rpc",
    [string]$WatchTaskName = "llama-rpc-watchdog",
    [int]$Port = 47613,
    [string]$InstallDir = "C:\llama-rpc",
    [switch]$SkipSshRecovery
)

$ErrorActionPreference = "Stop"

$tools = Join-Path $InstallDir "tools"
$logs = Join-Path $InstallDir "logs"
New-Item -ItemType Directory -Path $tools, $logs -Force | Out-Null

$watchScript = Join-Path $tools "Watch-LlamaRpc.ps1"
$watchBody = @'
# Watch-LlamaRpc.ps1 -- keep C:\llama-rpc\ggml-rpc-server.exe alive.
#
# Runs as SYSTEM from the "llama-rpc-watchdog" scheduled task. It checks the
# process and listening socket, not a TCP connect: a connected llama-server
# can make a connect probe time out even though the peer is healthy.
$ErrorActionPreference = 'Stop'
$TaskName = 'llama-rpc'
$Port = 47613
$LogDir = 'C:\llama-rpc\logs'
$Log = Join-Path $LogDir 'watchdog.log'

New-Item -ItemType Directory -Path $LogDir -Force | Out-Null
if ((Test-Path -LiteralPath $Log) -and ((Get-Item -LiteralPath $Log).Length -gt 1MB)) {
    $tail = Get-Content -LiteralPath $Log -Tail 2000
    Set-Content -LiteralPath $Log -Value $tail -Encoding UTF8
}

function Write-WatchLog([string]$Message) {
    Add-Content -LiteralPath $Log -Value ("{0} {1}" -f (Get-Date -Format o), $Message) -Encoding UTF8
}

function Get-RpcProcess {
    @(Get-CimInstance Win32_Process -Filter "Name='ggml-rpc-server.exe'" -ErrorAction SilentlyContinue)
}

function Get-RpcListener {
    @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction SilentlyContinue)
}

function Get-RpcHealth {
    [pscustomobject]@{
        Process = @(Get-RpcProcess)
        Listener = @(Get-RpcListener)
    }
}

function Wait-RpcHealth {
    param([int]$Seconds = 30)
    $deadline = (Get-Date).AddSeconds($Seconds)
    do {
        $health = Get-RpcHealth
        if ($health.Process.Count -gt 0 -and $health.Listener.Count -gt 0) {
            return $health
        }
        Start-Sleep -Seconds 2
    } while ((Get-Date) -lt $deadline)
    return $health
}

try {
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction Stop
    $health = Get-RpcHealth

    if ($health.Process.Count -gt 0 -and $health.Listener.Count -gt 0) {
        Write-WatchLog "ok task=$($task.State) pid=$($health.Process[0].ProcessId) listeners=$($health.Listener.Count)"
        exit 0
    }

    # A boot start can take a few seconds to bind. Do not kill a task that is
    # already Running and simply has not reached LISTEN yet.
    if ($task.State -eq 'Running') {
        $health = Wait-RpcHealth -Seconds 30
        if ($health.Process.Count -gt 0 -and $health.Listener.Count -gt 0) {
            Write-WatchLog "ok after startup grace task=$($task.State) pid=$($health.Process[0].ProcessId) listeners=$($health.Listener.Count)"
            exit 0
        }
    }

    Write-WatchLog "unhealthy task=$($task.State) processes=$($health.Process.Count) listeners=$($health.Listener.Count); restarting"
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Start-Sleep -Seconds 2
    Get-Process -Name 'ggml-rpc-server' -ErrorAction SilentlyContinue |
        Stop-Process -Force -ErrorAction SilentlyContinue
    Start-ScheduledTask -TaskName $TaskName

    $health = Wait-RpcHealth -Seconds 30
    if ($health.Process.Count -gt 0 -and $health.Listener.Count -gt 0) {
        Write-WatchLog "recovered pid=$($health.Process[0].ProcessId) listeners=$($health.Listener.Count)"
        exit 0
    }

    Write-WatchLog "restart failed processes=$($health.Process.Count) listeners=$($health.Listener.Count)"
    exit 1
} catch {
    Write-WatchLog "error: $($_.Exception.Message)"
    exit 1
}
'@

Set-Content -LiteralPath $watchScript -Value $watchBody -Encoding ASCII

$mainTask = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
if (-not $mainTask) {
    throw "Scheduled task '$TaskName' not found. Install the RPC server first."
}

# Make the boot start explicit and retry a missed start. Set-ScheduledTask
# preserves the existing action and boot trigger.
$mainSettings = New-ScheduledTaskSettingsSet `
    -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries `
    -StartWhenAvailable `
    -MultipleInstances IgnoreNew `
    -RestartCount 999 `
    -RestartInterval (New-TimeSpan -Minutes 1) `
    -ExecutionTimeLimit ([TimeSpan]::Zero)
$mainPrincipal = New-ScheduledTaskPrincipal -UserId "SYSTEM" -LogonType ServiceAccount -RunLevel Highest
Set-ScheduledTask -TaskName $TaskName -Settings $mainSettings -Principal $mainPrincipal | Out-Null

$powershell = Join-Path $env:SystemRoot "System32\WindowsPowerShell\v1.0\powershell.exe"
$watchAction = New-ScheduledTaskAction `
    -Execute $powershell `
    -Argument "-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$watchScript`"" `
    -WorkingDirectory $tools
$bootTrigger = New-ScheduledTaskTrigger -AtStartup
$repeatTrigger = New-ScheduledTaskTrigger `
    -Once -At ((Get-Date).AddMinutes(1)) `
    -RepetitionInterval (New-TimeSpan -Minutes 5) `
    -RepetitionDuration (New-TimeSpan -Days 3650)
$watchSettings = New-ScheduledTaskSettingsSet `
    -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries `
    -StartWhenAvailable `
    -MultipleInstances IgnoreNew `
    -ExecutionTimeLimit (New-TimeSpan -Minutes 2)
$watchPrincipal = New-ScheduledTaskPrincipal -UserId "SYSTEM" -LogonType ServiceAccount -RunLevel Highest

Register-ScheduledTask `
    -TaskName $WatchTaskName `
    -Action $watchAction `
    -Trigger @($bootTrigger, $repeatTrigger) `
    -Settings $watchSettings `
    -Principal $watchPrincipal `
    -Description "Restart the llama-rpc RPC peer if its process or listener disappears." `
    -Force | Out-Null

if ((Get-ScheduledTask -TaskName $TaskName).State -ne "Running") {
    Start-ScheduledTask -TaskName $TaskName
}

# Wait for the main task to bind before arming the watchdog. Set-ScheduledTask
# can stop a running task while applying settings, so a health check started
# immediately would see the transient gap and trigger an unnecessary restart.
$deadline = (Get-Date).AddSeconds(45)
do {
    $proc = @(Get-CimInstance Win32_Process -Filter "Name='ggml-rpc-server.exe'" -ErrorAction SilentlyContinue)
    $listen = @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction SilentlyContinue)
    if ($proc.Count -gt 0 -and $listen.Count -gt 0) { break }
    Start-Sleep -Seconds 2
} while ((Get-Date) -lt $deadline)
if ($proc.Count -gt 0 -and $listen.Count -gt 0) {
    Write-Host "Main task healthy: pid=$($proc[0].ProcessId), listener=0.0.0.0:$Port"
} else {
    Write-Warning "Main task is not healthy yet; the watchdog will retry it."
}

if (-not $SkipSshRecovery) {
    # Native Windows service recovery for the management channel. This does
    # not touch the RPC server; it only makes sshd restart itself.
    sc.exe failure sshd reset= 86400 actions= restart/5000/restart/15000/restart/60000 | Out-Host
    sc.exe failureflag sshd 1 | Out-Host
}

Start-ScheduledTask -TaskName $WatchTaskName
Start-Sleep -Seconds 3

Write-Host ""
Write-Host "Persistence installed."
Get-ScheduledTask -TaskName $TaskName, $WatchTaskName |
    Select-Object TaskName, State |
    Format-Table -AutoSize
Get-ScheduledTaskInfo -TaskName $WatchTaskName |
    Select-Object LastRunTime, LastTaskResult |
    Format-List
if (Test-Path -LiteralPath (Join-Path $logs "watchdog.log")) {
    Write-Host "Recent watchdog log:"
    Get-Content -LiteralPath (Join-Path $logs "watchdog.log") -Tail 5
}
