# win-pc-no-chrome-guard.ps1 — enforce removal of Chrome, Helium and the rest of
# the Chromium browser family on win-pc, and keep the Google updater out.
#
# WHY THIS EXISTS
# Uninstalling these browsers does not stick by itself:
#   * Chrome ships the Google Updater, which survives --force-uninstall and
#     re-installs Chrome (seen 3x on 2026-11-16: 157.0.8103.52 -> .79). The live
#     updater is C:\Program Files (x86)\Google\GoogleUpdater\<ver>\updater.exe,
#     driven by task \GoogleSystem\GoogleUpdater\... and services
#     GoogleUpdaterService<ver> / GoogleUpdaterInternalService<ver>.
#     Deleting only ...\Google\Update is NOT enough.
#   * Helium installs per-user, not under Program Files:
#     %LocalAppData%\imput\Helium\Application\<ver>\  (its binary is chrome.exe)
#     and it re-installs itself through that same tree. The `imput` directory is
#     Helium's publisher, not junk.
#   * Brave / Vivaldi / Opera / Thorium / Chromium leave install trees behind too.
#
# Do NOT try to stop this by pointing a download URL at another browser. These
# installers download over HTTPS and verify a signature on the payload; a
# substituted installer is rejected and the updater retries. Making it stick
# would need machine-wide HTTPS interception, which breaks every other download.
# Removing the installers, their tasks and their services is what works.
#
# PROFILES ARE PRESERVED. This only removes programs, tasks, services, shortcuts
# and uninstall entries. Kept on purpose:
#   %LocalAppData%\Google\Chrome\User Data      %LocalAppData%\BraveSoftware\...\User Data
#   %LocalAppData%\imput\Helium\User Data       %AppData%\Opera Software
#   %LocalAppData%\Mozilla, %AppData%\Mozilla   (Firefox profiles)
# Delete those by hand if a truly blank slate is wanted.
#
# EDGE IS DELIBERATELY NOT TOUCHED: msedge.exe is a Windows component (WebView2,
# Widgets, shell help links depend on it).
#
# INSTALL (elevated, once, on win-pc) — runs at boot and at a random interval
# between 1 minute and 2 hours:
#   $p = 'C:\ProgramData\win-pc\NoChrome.ps1'
#   $a = New-ScheduledTaskAction -Execute 'powershell.exe' `
#          -Argument ('-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "{0}"' -f $p)
#   $t1 = New-ScheduledTaskTrigger -AtStartup
#   $t2 = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) `
#          -RepetitionInterval (New-TimeSpan -Hours 4)
#   $pr = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
#   $s = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries `
#          -DontStopIfGoingOnBatteries -StartWhenAvailable `
#          -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 15)
#   Register-ScheduledTask -TaskName 'win-pc-no-chrome-guard' -Action $a `
#          -Trigger $t1,$t2 -Principal $pr -Settings $s
#
#   The 4-hour repetition is only a backstop: the script rewrites the time
#   trigger with a fresh random interval at the end of every run, so the next
#   wake-up lands uniformly in [now+1min, now+2h]. Without the backstop a
#   failed run would stop the jitter chain, so keep it.
#
# VERIFY (does not touch any browser — exercises the jitter only)
#   powershell -NoProfile -ExecutionPolicy Bypass -File $p -ScheduleOnly
#   Get-ScheduledTask -TaskName 'win-pc-no-chrome-guard' |
#       Select-Object -ExpandProperty Triggers
#   Get-Content C:\ProgramData\win-pc\no-chrome-guard.log -Tail 20
#   Expected: one JITTER line per call, and the time trigger's StartBoundary a
#   random 1min..2h ahead of that line's timestamp.
#
# Related: scripts/win-pc-assert-ssh-firewall.ps1 (same guard pattern for SSH).

[CmdletBinding()]
param(
    # Re-roll the next-run timer and exit. Nothing is removed, so the jitter can
    # be tested on a box that currently has a browser installed.
    [switch]$ScheduleOnly
)

$ErrorActionPreference = 'SilentlyContinue'

$log = 'C:\ProgramData\win-pc\no-chrome-guard.log'
$stamp = (Get-Date).ToString('s')
New-Item -ItemType Directory -Path 'C:\ProgramData\win-pc' -Force | Out-Null
function Note($m) { "$stamp $m" | Add-Content -LiteralPath $log }

$selfTask  = 'win-pc-no-chrome-guard'

# Re-roll the wake-up time. Uniform in [1min, 2h]: Get-Random -Minimum is
# inclusive and -Maximum exclusive, so 60..7200 seconds.
#
# WHY JITTER: a fixed cadence is a signature. Anything watching this box (or
# just the owner's own pattern of use) can time a reinstall to land just after a
# run; a random gap in [1min, 2h] means the worst-case blind window is the 2h
# cap, and the average is ~1h instead of a predictable 4h.
#
# The 4h repetition trigger stays registered as a backstop: if this rewrite ever
# fails, the task still fires on schedule instead of silently never running
# again. That is why this must not be the only trigger.
function Set-Jitter {
    $minSec = 60
    $maxSec = 7200

    try {
        $t = Get-ScheduledTask -TaskName $selfTask -ErrorAction Stop
    } catch {
        Note "JITTER_FAIL get_task $($_.Exception.Message)"
        return
    }

    $sec = Get-Random -Minimum $minSec -Maximum $maxSec
    $next = (Get-Date).AddSeconds($sec)

    $boot = $t.Triggers | Where-Object { $_.CimClass.CimClassName -eq 'MSFT_TaskBootTrigger' }
    $trigger = New-ScheduledTaskTrigger -Once -At $next `
        -RepetitionInterval (New-TimeSpan -Hours 4)

    $newTriggers = @()
    if ($boot) { $newTriggers += $boot }
    $newTriggers += $trigger

    try {
        Set-ScheduledTask -TaskName $selfTask -Trigger $newTriggers -ErrorAction Stop | Out-Null
        Note ("JITTER next={0} in={1}s ({2:n1}min)" -f $next.ToString('s'), $sec, ($sec / 60))
    } catch {
        # Keep the old trigger: a failed rewrite must not leave the task unscheduled.
        Note "JITTER_FAIL set_task $($_.Exception.Message)"
    }
}

# -ScheduleOnly re-rolls the timer and exits: this is how the jitter is tested
# without letting the guard remove a browser the owner just reinstalled.
if ($ScheduleOnly) {
    Set-Jitter
    Get-ScheduledTask -TaskName $selfTask | Select-Object -ExpandProperty Triggers |
        Format-List * | Out-String | Write-Output
    exit 0
}

$nameRx    = '^(chrome|helium.*|brave|vivaldi|opera.*|thorium|chromium|googlecrashhandler.*|elevation_service)$'
$pathRx    = '\\Google\\(Chrome|GoogleUpdater|Update)\\|\\imput\\Helium\\|\\BraveSoftware\\|\\Vivaldi\\|\\Programs\\Opera|\\Opera Software\\|\\Thorium\\|\\Chromium\\'
$vendorRx  = 'Google Chrome|Helium|Brave|Vivaldi|Opera|Thorium|Chromium'
$lnkRx     = 'chrome|chromium|helium|brave|vivaldi|opera|thorium|firefox'

# This task runs as SYSTEM, so $env:LocalAppData is SYSTEM's profile. Enumerate
# real user profiles explicitly; Helium and Chrome install per-user.
$users = @(Get-ChildItem 'C:\Users' -Directory -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -notin @('Public', 'Default', 'Default User', 'All Users') } |
    ForEach-Object { $_.FullName })

# 1. Stop the browsers and their installers/updaters. `$_ .Path` catches
#    helium_<ver>_x64-installer.exe, whose name changes every release.
Get-Process -ErrorAction SilentlyContinue | Where-Object {
    ($_.Name -match $nameRx) -or ($_.Path -and $_.Path -match $pathRx)
} | Where-Object { $_.Name -notmatch '^msedge' } | ForEach-Object {
    Note "KILL $($_.ProcessName) $($_.Id)"
    $_.Kill()
}
Start-Sleep -Milliseconds 500

# 2. Remove install trees — never a User Data / Profiles directory.
$targets = @(
    'C:\Program Files\Google\Chrome'
    'C:\Program Files\Google\GoogleUpdater'
    'C:\Program Files\Google\Update'
    'C:\Program Files (x86)\Google\GoogleUpdater'
    'C:\Program Files (x86)\Google\Update'
    'C:\Program Files\Google\Chromium'
    'C:\Program Files (x86)\Google\Chromium'
    'C:\Program Files\Helium'
    'C:\Program Files (x86)\Helium'
    'C:\Program Files\BraveSoftware'
    'C:\Program Files (x86)\BraveSoftware'
    'C:\Program Files\Vivaldi'
    'C:\Program Files (x86)\Vivaldi'
    'C:\Program Files\Opera'
    'C:\Program Files\Opera GX'
    'C:\Program Files (x86)\Opera'
    'C:\Program Files\Opera'
    'C:\Program Files\Thorium'
    'C:\Program Files (x86)\Thorium'
    'C:\Program Files\Opera Software'
)
foreach ($u in $users) {
    $targets += @(
        "$u\AppData\Local\imput\Helium\Application"
        "$u\AppData\Local\Helium\Application"
        "$u\AppData\Local\Google\Chrome\Application"
        "$u\AppData\Local\Google\Update"
        "$u\AppData\Local\Google\GoogleUpdater"
        "$u\AppData\Local\Programs\Opera"
        "$u\AppData\Local\Programs\Opera GX"
        "$u\AppData\Local\Programs\BraveSoftware"
        "$u\AppData\Local\Programs\Vivaldi"
        "$u\AppData\Local\Programs\Thorium"
        "$u\AppData\Local\Programs\Chromium"
        "$u\AppData\Local\BraveSoftware\Brave-Browser\Application"
        "$u\AppData\Local\Vivaldi\Application"
    )
}
foreach ($d in $targets) {
    if (Test-Path -LiteralPath $d) {
        Remove-Item -LiteralPath $d -Recurse -Force
        if (-not (Test-Path -LiteralPath $d)) { Note "REMOVED $d" }
        else { Note "REMOVE_FAILED $d" }
    }
}

# Drop now-empty vendor parents (C:\Program Files\Google, ...\imput\Helium, ...).
foreach ($parent in @(
    'C:\Program Files\Google'
    'C:\Program Files (x86)\Google'
    'C:\Program Files\BraveSoftware'
    'C:\Program Files (x86)\BraveSoftware'
    'C:\Program Files\Vivaldi'
    'C:\Program Files (x86)\Vivaldi'
    'C:\Program Files\Thorium'
    'C:\Program Files (x86)\Thorium'
) + ($users | ForEach-Object { "$_\AppData\Local\imput\Helium"; "$_\AppData\Local\imput" })) {
    if ((Test-Path -LiteralPath $parent) -and -not (Get-ChildItem -LiteralPath $parent -Force -ErrorAction SilentlyContinue)) {
        Remove-Item -LiteralPath $parent -Force
        Note "REMOVED_EMPTY $parent"
    }
}

# 3. Scheduled tasks that relaunch the owners (Google updater, Helium updater...).
Get-ScheduledTask -ErrorAction SilentlyContinue | Where-Object {
    $_.TaskName -ne $selfTask -and (
        $_.TaskName -match $nameRx -or $_.TaskName -match $vendorRx -or
        $_.TaskPath -like '\GoogleSystem*' -or
        (($_.Actions | ForEach-Object { "$($_.Execute) $($_.Arguments)" }) -match $pathRx)
    )
} | ForEach-Object {
    Unregister-ScheduledTask -TaskName $_.TaskName -TaskPath $_.TaskPath -Confirm:$false
    Note "TASK_REMOVED $($_.TaskPath)$($_.TaskName)"
}

# 4. Updater/elevation services. Match by pattern: names carry the version.
Get-Service -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -match '^(gupdate|gupdatem|GoogleUpdater.*|GoogleChromeElevationService|Helium.*|Brave.*|Opera.*|Vivaldi.*|Thorium.*|Chromium.*)$' } |
    ForEach-Object {
        & sc.exe stop $_.Name | Out-Null
        & sc.exe delete $_.Name | Out-Null
        Note "SVC_DELETED $($_.Name)"
    }

# 5. Uninstall entries, so Settings/Programs and winget stop listing them.
$unKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall'
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
    'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall'
)
foreach ($root in $unKeys) {
    Get-ChildItem -LiteralPath $root -ErrorAction SilentlyContinue | ForEach-Object {
        $dn = (Get-ItemProperty -LiteralPath $_.PSPath -ErrorAction SilentlyContinue).DisplayName
        if ($dn -and $dn -match "^(Google Chrome.*|Chromium.*|Helium.*|Brave.*|Vivaldi.*|Opera.*|Thorium.*|Mozilla Firefox.*|Mozilla Maintenance Service)$") {
            Remove-Item -LiteralPath $_.PSPath -Recurse -Force
            Note "UNINSTALL_KEY_REMOVED $dn"
        }
    }
}
foreach ($k in @(
    'HKLM:\SOFTWARE\WOW6432Node\Google\Update'
    'HKLM:\SOFTWARE\Google\Update'
    'HKLM:\SOFTWARE\WOW6432Node\Google\GoogleUpdater'
    'HKLM:\SOFTWARE\Google\GoogleUpdater'
)) {
    if (Test-Path -LiteralPath $k) { Remove-Item -LiteralPath $k -Recurse -Force; Note "REG_REMOVED $k" }
}

# 6. Autostart values and shortcuts pointing at the removed browsers.
foreach ($rk in @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run'
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run'
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce'
)) {
    $props = (Get-ItemProperty -LiteralPath $rk -ErrorAction SilentlyContinue)
    if ($props) {
        $props.PSObject.Properties | Where-Object { $_.Name -notlike 'PS*' -and ("$($_.Value)" -match $pathRx) } |
            ForEach-Object { Remove-ItemProperty -LiteralPath $rk -Name $_.Name -Force; Note "RUNKEY_REMOVED $rk \$($_.Name)" }
    }
}
$lnkDirs = @(
    'C:\ProgramData\Microsoft\Windows\Start Menu\Programs'
    "$env:PUBLIC\Desktop"
) + ($users | ForEach-Object { "$_\AppData\Roaming\Microsoft\Windows\Start Menu\Programs"; "$_\Desktop"; "$_\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup" })
foreach ($d in $lnkDirs) {
    Get-ChildItem -LiteralPath $d -Filter *.lnk -Recurse -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match $lnkRx } | ForEach-Object {
            Remove-Item -LiteralPath $_.FullName -Force
            Note "LNK_REMOVED $($_.FullName)"
        }
}

# 7. Keep the log bounded: this runs on boot and on the jittered timer.
if ((Get-Item -LiteralPath $log).Length -gt 100KB) {
    (Get-Content -LiteralPath $log -Tail 200) | Set-Content -LiteralPath $log
}

# 8. Re-roll the next wake-up. Last, so a crash mid-run leaves the previous
#    trigger in place rather than a rolled one that never ran the cleanup.
Set-Jitter
