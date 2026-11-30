# win-pc-assert-ssh-firewall.ps1 — keep the OpenSSH firewall scope from
# silently locking the owner out.
#
# WHY THIS EXISTS
# The Linux peer (Dramatis) gets its Wi-Fi address from DHCP and
# modules/spectrum-bypass.nix randomises its MAC, so the address changes on
# its own. An earlier version of docs/WINDOWS-PEER-PROMPT.md scoped port 22 to
# the peer's individual address, so every address change dropped SSH with a
# plain timeout -- no RST, no log line, nothing to see on this side. On
# 2026-11-16 that is exactly what took the model tunnel down.
#
# The rule is now scoped to the LAN subnet (SSH is key-only, so a subnet is
# not a meaningful weakening). This script re-asserts that scope, and starts
# sshd if it is not running, so a later re-run of a re-pointing helper (or a
# Windows update resetting the rule) is repaired within one interval instead
# of waiting for a human.
#
# INSTALL (elevated; run once on win-pc)
#   Copy this file to C:\ProgramData\ssh\Assert-SshFirewall.ps1, then:
#     $p = 'C:\ProgramData\ssh\Assert-SshFirewall.ps1'
#     $a = New-ScheduledTaskAction -Execute 'powershell.exe' `
#            -Argument ('-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "{0}"' -f $p)
#     $t1 = New-ScheduledTaskTrigger -AtStartup
#     $t2 = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(2) `
#            -RepetitionInterval (New-TimeSpan -Minutes 15)
#     $pr = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
#     $s = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries `
#            -DontStopIfGoingOnBatteries -StartWhenAvailable `
#            -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 5)
#     Register-ScheduledTask -TaskName 'win-pc-ssh-firewall-guard' -Action $a `
#            -Trigger $t1,$t2 -Principal $pr -Settings $s
#
#   Also give the service restart-on-failure, so a crashed sshd comes back:
#     sc.exe failure sshd reset= 86400 actions= restart/5000/restart/10000/restart/30000
#
# VERIFY (this is the test that proves it works, not just that it exists)
#   Set-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' -RemoteAddress '192.168.1.31'
#   Start-ScheduledTask -TaskName 'win-pc-ssh-firewall-guard'
#   Get-NetFirewallAddressFilter -AssociatedNetFirewallRule `
#       (Get-NetFirewallRule -Name 'OpenSSH-Server-In-TCP')
#   Expected: RemoteAddress back to 192.168.1.0/255.255.255.0, and a REPAIRED
#   line in C:\ProgramData\ssh\ssh-firewall-guard.log.
#
# Related: docs/WINDOWS-PEER-PROMPT.md (STEP 3), docs/PERSISTENT-SHELL.md.

$ErrorActionPreference = 'Stop'

$log  = 'C:\ProgramData\ssh\ssh-firewall-guard.log'
$rule = 'OpenSSH-Server-In-TCP'
$want = '192.168.1.0/24'
$stamp = (Get-Date).ToString('s')

function Note([string]$m) { "$stamp $m" | Add-Content -LiteralPath $log }

try {
    $svc = Get-Service sshd -ErrorAction SilentlyContinue
    if ($svc -and $svc.Status -ne 'Running') {
        Start-Service sshd
        Note 'STARTED sshd (was not running)'
    }

    $r  = Get-NetFirewallRule -Name $rule -ErrorAction Stop
    $af = $r | Get-NetFirewallAddressFilter
    $cur = @($af.RemoteAddress) -join ';'
    # Windows stores the subnet as 192.168.1.0/255.255.255.0; accept either
    # spelling, and nothing else.
    $okScope = ($cur -eq '192.168.1.0/255.255.255.0') -or ($cur -eq $want)

    if (-not $okScope -or $r.Enabled -ne 'True' -or $r.Action -ne 'Allow') {
        Set-NetFirewallRule -Name $rule -Enabled True -Action Allow `
            -Profile Any -RemoteAddress $want
        Note "REPAIRED scope='$cur' enabled=$($r.Enabled) action=$($r.Action) -> $want"
    }
} catch {
    Note "ERROR $($_.Exception.Message)"
}

# Keep the log bounded: this runs 96 times a day.
try {
    if ((Get-Item -LiteralPath $log).Length -gt 100KB) {
        (Get-Content -LiteralPath $log -Tail 200) | Set-Content -LiteralPath $log
    }
} catch { }
