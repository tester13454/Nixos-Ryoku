# scripts/win-crash-report.ps1 -- collect the evidence needed to explain why
# the Windows peer reboots or hangs.
#
# Run it ON the Windows box, ideally elevated:
#   powershell -ExecutionPolicy Bypass -File win-crash-report.ps1
#
# Everything below is read-only. It writes one text file (default: Desktop)
# and also prints it, so the output can be pasted somewhere.
#
# What each section answers:
#   boot history      how often it went down, and whether the shutdown was
#                     clean (6006/1074) or unexpected (41/6008)
#   41                Kernel-Power 41 is "rebooted without a clean shutdown".
#                     BugcheckCode 0 means it never got as far as a bugcheck:
#                     power loss, hard reset, thermal trip, or a hang. A
#                     non-zero code is a real BSOD and names the stop code.
#   bugchecks 1001    the stop code and its parameters, one per crash
#   WHEA               machine-check / PCIe / memory errors reported by
#                     firmware -- these are hardware, not software
#   4101/4102         display driver reset (TDR). On the Arc with SYCL this
#                     is the most likely software cause
#   app errors        if only a process died (ggml-rpc-server, llama-server)
#                     rather than Windows
#   dumps             what a debugger could open, and whether dumps are even
#                     enabled
#   hardware          RAM, CPU, BIOS age, GPU driver age, disk health

#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$OutFile = (Join-Path ([Environment]::GetFolderPath('Desktop')) 'win-crash-report.txt')
)

$ErrorActionPreference = 'Continue'
$lines = New-Object System.Collections.Generic.List[string]

function Add-Line {
    param([string]$Text = '')
    $lines.Add($Text)
}

function Add-Section {
    param([string]$Title)
    Add-Line ''
    Add-Line ('=' * 78)
    Add-Line $Title
    Add-Line ('=' * 78)
}

function Add-Result {
    param([string]$Label, $Value)
    if ($null -eq $Value -or "$Value" -eq '') {
        Add-Line ("{0,-28} (none)" -f $Label)
        return
    }
    if ($Value -is [System.Collections.IEnumerable] -and $Value -isnot [string]) {
        $items = @($Value)
        if ($items.Count -eq 0) {
            Add-Line ("{0,-28} (none)" -f $Label)
            return
        }
        Add-Line ("{0}:" -f $Label)
        foreach ($item in $items) { Add-Line ("    " + $item) }
        return
    }
    Add-Line ("{0,-28} {1}" -f $Label, $Value)
}

function Get-Events {
    param(
        [string]$LogName,
        [int[]]$Id,
        [int]$Max = 15,
        [datetime]$Since = (Get-Date).AddDays(-45)
    )
    try {
        Get-WinEvent -FilterHashtable @{
            LogName   = $LogName
            Id        = $Id
            StartTime = $Since
        } -MaxEvents $Max -ErrorAction Stop |
            Sort-Object TimeCreated -Descending |
            ForEach-Object {
                $props = @($_.Properties | ForEach-Object { $_.Value })
                $text = ($props | ForEach-Object { "$_" }) -join ' | '
                if ($text.Length -gt 240) { $text = $text.Substring(0, 240) + '...' }
                '{0}  id={1}  {2}' -f $_.TimeCreated.ToString('yyyy-MM-dd HH:mm:ss'), $_.Id, $text
            }
    } catch {
        "(no matching events: $($_.Exception.Message))"
    }
}

# Event IDs are only unique *within* a provider. Filtering by ID alone mixes
# unrelated sources: id 18 is WHEA-Logger, but also TPM, Kernel-Boot and
# BTHUSB; id 46 is both a corrected WHEA error and a Hyper-V switch message.
# Any section that claims to be about one subsystem must name its provider.
function Get-ProviderEvents {
    param(
        [string]$Provider,
        [int[]]$Id = @(),
        [int]$Max = 15,
        [datetime]$Since = (Get-Date).AddDays(-45)
    )
    try {
        $filter = @{ LogName = 'System'; ProviderName = $Provider; StartTime = $Since }
        if ($Id.Count -gt 0) { $filter['Id'] = $Id }
        Get-WinEvent -FilterHashtable $filter -MaxEvents $Max -ErrorAction Stop |
            Sort-Object TimeCreated -Descending |
            ForEach-Object {
                $msg = ($_.Message -replace "`r`n", ' ') -replace '\s+', ' '
                if ($msg.Length -gt 200) { $msg = $msg.Substring(0, 200) + '...' }
                '{0}  id={1}  {2}' -f $_.TimeCreated.ToString('yyyy-MM-dd HH:mm:ss'), $_.Id, $msg
            }
    } catch {
        $msg = $_.Exception.Message
        if ($msg -match 'No events were found') { '(none)' } else { "(query failed: $msg)" }
    }
}

Add-Section 'IDENTITY'
$os = Get-CimInstance Win32_OperatingSystem
Add-Result 'Hostname' $env:COMPUTERNAME
Add-Result 'OS' ("{0} build {1}" -f $os.Caption, $os.BuildNumber)
Add-Result 'Booted at' $os.LastBootUpTime
Add-Result 'Uptime' ("{0:N1} hours" -f ((Get-Date) - $os.LastBootUpTime).TotalHours)
Add-Result 'RAM visible' ("{0:N1} GiB" -f ($os.TotalVisibleMemorySize / 1MB))
Add-Result 'Report generated' (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')

Add-Section 'BOOT AND SHUTDOWN HISTORY (System log, 45 days)'
Add-Result 'Kernel-Power 41 (unclean reboot)' (Get-Events -LogName System -Id 41 -Max 25)
Add-Result 'BugCheck 1001 (BSOD stop codes)' (Get-Events -LogName System -Id 1001 -Max 25)
Add-Result 'EventLog 6008 (unexpected shutdown)' (Get-Events -LogName System -Id 6008 -Max 25)
Add-Result 'EventLog 6005/6006 (log start/stop)' (Get-Events -LogName System -Id 6005, 6006 -Max 30)
Add-Result 'User32 1074/1076 (who rebooted)' (Get-Events -LogName System -Id 1074, 1076 -Max 20)

Add-Section 'BUGCHECK SHAPE (what the mix of stop codes implies)'
# A single defective driver produces the same stop code, over and over, and
# names the same module. A wide spread of memory-corruption codes with no
# repeat offender is the signature of bad RAM / an unstable memory controller
# / an overheating CPU. This tally is what separates the two.
$names = @{
    0x0     = 'no bugcheck (power loss, hard reset or hang)'
    0x0A    = 'IRQL_NOT_LESS_OR_EQUAL'
    0x1A    = 'MEMORY_MANAGEMENT'
    0x1E    = 'KMODE_EXCEPTION_NOT_HANDLED'
    0x34    = 'CACHE_MANAGER'
    0x3B    = 'SYSTEM_SERVICE_EXCEPTION'
    0x50    = 'PAGE_FAULT_IN_NONPAGED_AREA'
    0x7E    = 'SYSTEM_THREAD_EXCEPTION_NOT_HANDLED'
    0xC2    = 'BAD_POOL_CALLER'
    0xD1    = 'DRIVER_IRQL_NOT_LESS_OR_EQUAL'
    0xFC    = 'ATTEMPTED_EXECUTE_OF_NOEXECUTE_MEMORY'
    0x101   = 'CLOCK_WATCHDOG_TIMEOUT'
    0x124   = 'WHEA_UNCORRECTABLE_ERROR'
    0x133   = 'DPC_WATCHDOG_VIOLATION'
    0x139   = 'KERNEL_SECURITY_CHECK_FAILURE'
    0x13A   = 'KERNEL_MODE_HEAP_CORRUPTION'
    0x20001 = 'HYPERVISOR_ERROR'
}
Add-Result 'Stop codes by frequency' $(
    try {
        Get-WinEvent -FilterHashtable @{ LogName = 'System'; Id = 41; StartTime = (Get-Date).AddDays(-90) } -ErrorAction Stop |
            ForEach-Object {
                $code = [string](@($_.Properties)[0].Value)
                $v = 0
                if ($code -match '^\d+$') { $v = [uint64]$code }
                $key = '0x' + $v.ToString('X')
                if ($v -le 0xFFFFF -and $names.ContainsKey([int]$v)) { $key = $key + '  ' + $names[[int]$v] }
                $key
            } |
            Group-Object | Sort-Object Count -Descending |
            ForEach-Object { '{0,3}x  {1}' -f $_.Count, $_.Name }
    } catch { '(query failed)' }
)

Add-Result 'Time from boot to next crash' $(
    # A crash less than ~2 minutes after boot is a startup race (a driver or
    # service that only misbehaves during init). A crash after tens of minutes
    # is load- or heat-related. The two need different fixes.
    try {
        $boots = Get-WinEvent -FilterHashtable @{ LogName = 'System'; Id = 6005; StartTime = (Get-Date).AddDays(-14) } -ErrorAction Stop |
            Sort-Object TimeCreated | ForEach-Object { $_.TimeCreated }
        $crashes = Get-WinEvent -FilterHashtable @{ LogName = 'System'; Id = 41; StartTime = (Get-Date).AddDays(-14) } -ErrorAction Stop |
            Sort-Object TimeCreated | ForEach-Object { $_.TimeCreated }
        foreach ($b in $boots) {
            $c = $crashes | Where-Object { $_ -gt $b } | Select-Object -First 1
            if ($c) {
                $mins = ($c - $b).TotalMinutes
                '{0}  booted, crashed after {1,8:N1} min ({2})' -f $b.ToString('MM-dd HH:mm:ss'), $mins,
                    $(if ($mins -lt 2) { 'STARTUP RACE' } elseif ($mins -lt 15) { 'early' } else { 'load/heat window' })
            }
        }
    } catch { '(query failed)' }
)

Add-Section 'HARDWARE ERRORS'
# WHEA-Logger is the only trustworthy source for machine-check / cache /
# PCIe / memory errors. A bugcheck does not imply one: most consumer DDR4
# systems have no ECC, so bad memory corrupts silently and never logs WHEA.
# An empty list here means "no CPU-reported errors", not "hardware is fine".
Add-Result 'WHEA-Logger (any id)' (Get-ProviderEvents -Provider 'Microsoft-Windows-WHEA-Logger' -Max 25)
Add-Result 'WHEA-Logger by id (45d)' $(
    try {
        Get-WinEvent -FilterHashtable @{ LogName = 'System'; ProviderName = 'Microsoft-Windows-WHEA-Logger'; StartTime = (Get-Date).AddDays(-45) } -ErrorAction Stop |
            Group-Object Id | Sort-Object Name |
            ForEach-Object { 'id={0,-3} {1} event(s)' -f $_.Name, $_.Count }
    } catch { '(none)' }
)
Add-Result 'Kernel-PnP 219/411 (device failures)' (Get-ProviderEvents -Provider 'Microsoft-Windows-Kernel-PnP' -Id 219, 411 -Max 15)
Add-Result 'Disk 7/51/153 (bad blocks)' $(
    @(
        Get-ProviderEvents -Provider 'disk' -Id 7, 51, 153 -Max 15
        Get-ProviderEvents -Provider 'Microsoft-Windows-Ntfs' -Id 55, 140 -Max 15
        Get-ProviderEvents -Provider 'storahci' -Id 129 -Max 10
        Get-ProviderEvents -Provider 'stornvme' -Id 11, 129 -Max 10
    ) | Where-Object { $_ -ne '(none)' }
)
Add-Result 'Volumes found dirty at mount (unclean shutdowns)' $(
    try {
        $d = Get-WinEvent -FilterHashtable @{ LogName = 'System'; ProviderName = 'Microsoft-Windows-Ntfs'; Id = 98; StartTime = (Get-Date).AddDays(-45) } -ErrorAction Stop
        '{0} dirty-bit repairs in 45 days (the volume was not cleanly unmounted)' -f $d.Count
    } catch { '(none)' }
)

Add-Section 'GRAPHICS'
Add-Result 'Display 4101/4102 (driver reset/TDR)' (Get-ProviderEvents -Provider 'Display' -Id 4101, 4102 -Max 25)
Add-Result 'LiveKernelReports' $(
    try {
        Get-ChildItem 'C:\Windows\LiveKernelReports' -Recurse -File -ErrorAction Stop |
            Sort-Object LastWriteTime -Descending |
            Select-Object -First 15 |
            ForEach-Object { '{0}  {1}' -f $_.LastWriteTime.ToString('yyyy-MM-dd HH:mm'), $_.FullName }
    } catch { "(unreadable)" }
)

Add-Section 'APPLICATION CRASHES'
Add-Result 'App Error 1000' (Get-Events -LogName Application -Id 1000 -Max 25)
Add-Result 'App Hang 1002' (Get-Events -LogName Application -Id 1002 -Max 15)
Add-Result '.NET 1026' (Get-Events -LogName Application -Id 1026 -Max 15)

Add-Section 'CRASH DUMPS'
Add-Result 'CrashControl' $(
    $cc = Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\CrashControl'
    @(
        "CrashDumpEnabled = $($cc.CrashDumpEnabled)  (0 none, 1 complete, 2 kernel, 3 small, 7 automatic)"
        "DumpFile         = $($cc.DumpFile)"
        "MinidumpDir      = $($cc.MinidumpDir)"
        "AutoReboot       = $($cc.AutoReboot)"
    )
)
Add-Result 'Minidumps' $(
    try {
        Get-ChildItem 'C:\Windows\Minidump' -Filter '*.dmp' -ErrorAction Stop |
            Sort-Object LastWriteTime -Descending |
            Select-Object -First 15 |
            ForEach-Object { '{0}  {1,10:N0} bytes  {2}' -f $_.LastWriteTime.ToString('yyyy-MM-dd HH:mm'), $_.Length, $_.Name }
    } catch { "(no folder or no dumps)" }
)
Add-Result 'MEMORY.DMP' $(
    if (Test-Path 'C:\Windows\MEMORY.DMP') {
        $f = Get-Item 'C:\Windows\MEMORY.DMP'
        '{0}  {1:N1} GiB' -f $f.LastWriteTime.ToString('yyyy-MM-dd HH:mm'), ($f.Length / 1GB)
    } else { '(absent)' }
)

Add-Section 'HARDWARE'
$cpu = Get-CimInstance Win32_Processor | Select-Object -First 1
Add-Result 'CPU' ("{0}  {1} cores / {2} threads  max {3} MHz" -f $cpu.Name, $cpu.NumberOfCores, $cpu.NumberOfLogicalProcessors, $cpu.MaxClockSpeed)
Add-Result 'RAM modules' (
    Get-CimInstance Win32_PhysicalMemory |
        ForEach-Object { '{0} GB  {1} MT/s (configured {2})  {3} {4}' -f [int]($_.Capacity / 1GB), $_.Speed, $_.ConfiguredClockSpeed, $_.Manufacturer, $_.PartNumber }
)
Add-Result 'BIOS' $(
    $b = Get-CimInstance Win32_BIOS
    '{0}  released {1}' -f $b.SMBIOSBIOSVersion, $b.ReleaseDate
)
Add-Result 'GPU' (
    Get-CimInstance Win32_VideoController |
        ForEach-Object { '{0}  driver {1}  ({2})' -f $_.Name, $_.DriverVersion, $_.DriverDate }
)
Add-Result 'Power plan' ((powercfg /getactivescheme) -join ' ')
Add-Result 'Sleep states available' ((powercfg /a) | Select-Object -Skip 0)
Add-Result 'Disk reliability' $(
    try {
        Get-PhysicalDisk | ForEach-Object {
            $d = $_
            $c = $d | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue
            '{0}  {1}  health={2}  wear={3}  temp={4}C' -f $d.FriendlyName, $d.MediaType, $d.HealthStatus, $c.Wear, $c.Temperature
        }
    } catch { "(unsupported)" }
)

Add-Section 'RECENT WINDOWS UPDATES'
Add-Result 'Updates' (
    Get-HotFix | Sort-Object InstalledOn -Descending | Select-Object -First 8 |
        ForEach-Object { '{0}  {1}' -f $_.InstalledOn.ToString('yyyy-MM-dd'), $_.HotFixID }
)

Add-Section 'LLAMA RPC STATE'
Add-Result 'Scheduled task' $(
    $t = Get-ScheduledTask -TaskName 'llama-rpc' -ErrorAction SilentlyContinue
    if ($t) {
        $i = Get-ScheduledTaskInfo -TaskName 'llama-rpc'
        @(
            "state = $($t.State)"
            "last run = $($i.LastRunTime)  result = $($i.LastTaskResult) (0x$('{0:X}' -f $i.LastTaskResult))"
            "missed runs = $($i.NumberOfMissedRuns)"
            "action = $(($t.Actions | ForEach-Object { "$($_.Execute) $($_.Arguments)" }) -join '; ')"
        )
    } else { '(task not found)' }
)
Add-Result 'RPC server process' (
    Get-Process -Name 'ggml-rpc-server' -ErrorAction SilentlyContinue |
        ForEach-Object { "pid $($_.Id)  started $($_.StartTime)  WS $([int]($_.WorkingSet64/1MB)) MB" }
)
Add-Result 'Listener 47613' (
    Get-NetTCPConnection -LocalPort 47613 -State Listen -ErrorAction SilentlyContinue |
        ForEach-Object { "$($_.LocalAddress):$($_.LocalPort) pid $($_.OwningProcess)" }
)

$report = $lines -join "`r`n"
try {
    $report | Set-Content -LiteralPath $OutFile -Encoding UTF8
} catch {
    Write-Warning "could not write $OutFile : $($_.Exception.Message)"
}
Write-Output $report
Write-Output ''
Write-Output "Saved to: $OutFile"
