# harden-windows.ps1 - a standard hardening baseline for a Windows machine that will run Tenant
# (a master or a fleet child). Run it from an elevated PowerShell on a fresh, patched machine,
# before installing Tenant, then restart. It is idempotent and prints only what it changed.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File harden-windows.ps1                       # a fleet child
#   powershell -NoProfile -ExecutionPolicy Bypass -File harden-windows.ps1 -OpenPorts 9777,9771  # a master
#
# -OpenPorts: TCP ports to allow inbound (the fleet port, the LAN dashboard). Tested on Windows
# Server 2025. Remote access is cut down to SSH by key only once an administrator key is in
# place, never before. See
# https://findtime.net/tenant/docs/setup/hardening for what each step does and how to undo it.
param([string[]]$OpenPorts = @())
$ErrorActionPreference = 'Stop'
$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'harden-windows.ps1: run from a PowerShell run as administrator' }
$script:count = 0
# powershell -File passes "9777,9771" as one string, which [int[]] would read as 97,779,771.
$ports = @($OpenPorts -split ',' | Where-Object { $_.Trim() } | ForEach-Object {
    $n = 0
    if (-not [int]::TryParse($_.Trim(), [ref]$n) -or $n -lt 1 -or $n -gt 65535) { throw "harden-windows.ps1: '$_' is not a port number" }
    $n
})
function Note($m) { $script:count++; Write-Output "  changed: $m" }
function Skip($m) { Write-Output "  skipped: $m" }
function SetReg($path, $name, $value) {
    if (-not (Test-Path $path)) { New-Item -Path $path -Force | Out-Null }
    $cur = (Get-ItemProperty -Path $path -Name $name -ErrorAction SilentlyContinue).$name
    if ($cur -ne $value) {
        New-ItemProperty -Path $path -Name $name -Value $value -PropertyType DWord -Force | Out-Null
        Note "$name '$cur' -> $value"
    }
}
$server = (Get-CimInstance Win32_OperatingSystem).ProductType -ne 1
# Closing WinRM, RDP and typed SSH passwords is safe only once an administrator can sign in by key.
$sshCfg = Join-Path $env:ProgramData 'ssh\sshd_config'
$adminKeys = Join-Path $env:ProgramData 'ssh\administrators_authorized_keys'
$sshReady = (Get-Service sshd -ErrorAction SilentlyContinue) -and (Test-Path $sshCfg) -and
    (Test-Path $adminKeys) -and ((Get-Item $adminKeys).Length -gt 0)

'== accounts: 14-character minimum, 24 remembered, lock for 15 min after 10 bad tries'
net accounts /minpwlen:14 /uniquepw:24 /lockoutthreshold:10 /lockoutduration:15 /lockoutwindow:15 | Out-Null
Get-LocalUser | Where-Object { $_.Enabled -and $_.Name -in 'Guest', 'DefaultAccount' } |
    ForEach-Object { Disable-LocalUser -Name $_.Name; Note "account $($_.Name) disabled" }

'== services a Tenant host does not need'
$off = @('RemoteRegistry')
if ($server) { $off += 'Spooler' } else { Skip 'Print Spooler kept: this is not a server edition' }
if ($sshReady) { $off += 'WinRM' } else { Skip 'WinRM kept: no administrator SSH key yet (see SSH below)' }
foreach ($svc in $off) {
    $s = Get-Service $svc -ErrorAction SilentlyContinue
    if ($s -and ($s.StartType -ne 'Disabled' -or $s.Status -ne 'Stopped')) {
        Stop-Service $svc -Force -ErrorAction SilentlyContinue
        Set-Service $svc -StartupType Disabled
        Note "$svc stopped and disabled"
    }
}
if ($sshReady) {
    Get-NetFirewallRule -DisplayGroup 'Windows Remote Management' -ErrorAction SilentlyContinue |
        Where-Object { $_.Enabled -eq 'True' } | ForEach-Object { $_ | Disable-NetFirewallRule; Note "firewall rule off: $($_.DisplayName)" }
}

'== SMB: no version 1, signing required both ways'
$smb = Get-SmbServerConfiguration
if ($smb.EnableSMB1Protocol) { Set-SmbServerConfiguration -EnableSMB1Protocol $false -Force; Note 'SMB1 off' }
if (-not $smb.RequireSecuritySignature) { Set-SmbServerConfiguration -RequireSecuritySignature $true -Force; Note 'SMB server signing required' }
if (-not (Get-SmbClientConfiguration).RequireSecuritySignature) { Set-SmbClientConfiguration -RequireSecuritySignature $true -Force; Note 'SMB client signing required' }

'== name resolution: no LLMNR, no NetBIOS over TCP/IP (the classic credential-relay bait)'
SetReg 'HKLM:\SOFTWARE\Policies\Microsoft\Windows NT\DNSClient' 'EnableMulticast' 0
Get-CimInstance Win32_NetworkAdapterConfiguration -Filter 'IPEnabled=true' | Where-Object { $_.TcpipNetbiosOptions -ne 2 } | ForEach-Object {
    $_ | Invoke-CimMethod -MethodName SetTcpipNetbios -Arguments @{ TcpipNetbiosOptions = [uint32]2 } | Out-Null
    Note "NetBIOS over TCP/IP off on $($_.Description)"
}

'== credentials: protect LSASS, NTLMv2 only, no WDigest, no anonymous enumeration'
SetReg 'HKLM:\SYSTEM\CurrentControlSet\Control\Lsa' 'RunAsPPL' 1
SetReg 'HKLM:\SYSTEM\CurrentControlSet\Control\Lsa' 'LmCompatibilityLevel' 5
SetReg 'HKLM:\SYSTEM\CurrentControlSet\Control\Lsa' 'RestrictAnonymous' 1
SetReg 'HKLM:\SYSTEM\CurrentControlSet\Control\SecurityProviders\WDigest' 'UseLogonCredential' 0

'== firewall: on for every profile, inbound blocked unless a rule allows it, drops logged'
Get-NetFirewallProfile | Where-Object { $_.Enabled -ne 'True' -or $_.DefaultInboundAction -ne 'Block' -or $_.LogBlocked -ne 'True' } | ForEach-Object {
    Set-NetFirewallProfile -Name $_.Name -Enabled True -DefaultInboundAction Block -DefaultOutboundAction Allow -LogBlocked True -LogMaxSizeKilobytes 16384
    Note "firewall profile $($_.Name): on, inbound blocked, drops logged"
}
foreach ($p in $ports) {
    $name = "Tenant TCP $p"
    if (-not (Get-NetFirewallRule -DisplayName $name -ErrorAction SilentlyContinue)) {
        New-NetFirewallRule -DisplayName $name -Direction Inbound -Protocol TCP -LocalPort $p -Action Allow -Profile Any | Out-Null
        Note "firewall rule '$name' allows inbound TCP $p"
    }
}

'== RDP: Network Level Authentication required; off altogether once SSH by key works'
SetReg 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp' 'UserAuthentication' 1
if ($sshReady) { SetReg 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server' 'fDenyTSConnections' 1 }
else { Skip 'RDP left as it is: no administrator SSH key yet' }

'== logging: who signed in, what ran (with its command line), PowerShell script blocks'
# Subcategory GUIDs, not names: auditpol takes names only in the system's own language.
$audit = @{
    '{0CCE9215-69AE-11D9-BED3-505054503030}' = '/success:enable /failure:enable' # Logon
    '{0CCE9217-69AE-11D9-BED3-505054503030}' = '/success:enable /failure:enable' # Account Lockout
    '{0CCE921B-69AE-11D9-BED3-505054503030}' = '/success:enable'                 # Special Logon
    '{0CCE922B-69AE-11D9-BED3-505054503030}' = '/success:enable'                 # Process Creation
    '{0CCE922F-69AE-11D9-BED3-505054503030}' = '/success:enable /failure:enable' # Audit Policy Change
    '{0CCE9235-69AE-11D9-BED3-505054503030}' = '/success:enable /failure:enable' # User Account Management
    '{0CCE9237-69AE-11D9-BED3-505054503030}' = '/success:enable /failure:enable' # Security Group Management
}
foreach ($k in $audit.Keys) {
    cmd /c "auditpol /set /subcategory:$k $($audit[$k])" | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "auditpol refused subcategory $k" }
}
SetReg 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System\Audit' 'ProcessCreationIncludeCmdLine_Enabled' 1
SetReg 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\PowerShell\ScriptBlockLogging' 'EnableScriptBlockLogging' 1
if ((Get-WinEvent -ListLog Security).MaximumSizeInBytes -lt 268435456) { wevtutil sl Security /ms:268435456; Note 'Security log size -> 256 MB' }

'== Defender: real-time protection on, unwanted-app blocking on'
try { $mp = Get-MpPreference } catch { $mp = $null; Skip 'Microsoft Defender is not running (another antivirus?)' }
if ($mp) {
    if ($mp.DisableRealtimeMonitoring) { Set-MpPreference -DisableRealtimeMonitoring $false; Note 'Defender real-time protection on' }
    if ($mp.PUAProtection -ne 1) { Set-MpPreference -PUAProtection Enabled; Note 'Defender unwanted-app protection on' }
}

'== SSH: keys only'
if (-not $sshReady) {
    Skip "OpenSSH Server is not installed, or $adminKeys is empty: add an administrator key, sign in with it, run this again"
} else {
    $begin = '# --- tenant hardening ---'
    $end = '# --- end tenant hardening ---'
    # Global options must come before the file's Match blocks, and for sshd the first value wins,
    # so the block goes at the top. KbdInteractiveAuthentication is a second way to type a password.
    $block = @($begin, 'PasswordAuthentication no', 'KbdInteractiveAuthentication no', 'PubkeyAuthentication yes', 'PermitEmptyPasswords no', 'LoginGraceTime 30', $end, '')
    $old = @(Get-Content $sshCfg)
    $rest = New-Object System.Collections.Generic.List[string]
    $inBlock = $false
    foreach ($line in $old) {
        if ($line -eq $begin) { $inBlock = $true; continue }
        if ($line -eq $end) { $inBlock = $false; continue }
        if (-not $inBlock) { $rest.Add($line) }
    }
    while ($rest.Count -gt 0 -and $rest[0] -eq '') { $rest.RemoveAt(0) }
    $new = $block + $rest
    if (($new -join "`n") -ne ($old -join "`n")) {
        if (-not (Test-Path "$sshCfg.before-hardening")) { Copy-Item $sshCfg "$sshCfg.before-hardening" }
        Copy-Item $sshCfg "$sshCfg.prev" -Force
        Set-Content -Path $sshCfg -Value $new -Encoding ascii
        & "$env:WINDIR\System32\OpenSSH\sshd.exe" -t
        if ($LASTEXITCODE -ne 0) { Copy-Item "$sshCfg.prev" $sshCfg -Force; throw 'sshd rejected the new settings; the previous file was put back' }
        Note 'sshd_config: typed-password logins off (from the next sshd start)'
    }
}

'== Tenant''s machine folder: SYSTEM''s and the Administrators'' alone'
# Every account may create a folder in ProgramData, and owns the folder it makes. Tenant closes
# this one when it installs a fleet child (from the release after 0.4.1-alpha.4); this closes it
# before Tenant is installed, and on a child an earlier release installed.
$td = Join-Path $env:ProgramData 'tenant'
if (-not (Test-Path $td)) { New-Item -ItemType Directory $td | Out-Null; Note "created $td" }
if ((Get-Item -Force $td).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "$td is a link: delete it, then run this again" }
$acl = Get-Acl $td
$others = $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier]) | Where-Object { $_.IdentityReference.Value -notin 'S-1-5-18', 'S-1-5-32-544' }
if ($others -or -not $acl.AreAccessRulesProtected -or $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -notin 'S-1-5-18', 'S-1-5-32-544') {
    # A whole new list: icacls /grant:r would keep the rules of every account it does not name.
    $new = New-Object Security.AccessControl.DirectorySecurity
    $new.SetOwner([Security.Principal.SecurityIdentifier]'S-1-5-32-544')
    $new.SetAccessRuleProtection($true, $false)
    foreach ($sid in 'S-1-5-18', 'S-1-5-32-544') {
        $new.AddAccessRule((New-Object Security.AccessControl.FileSystemAccessRule([Security.Principal.SecurityIdentifier]$sid, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow')))
    }
    Set-Acl -LiteralPath $td -AclObject $new
    Note "$td`: owned by Administrators; SYSTEM and Administrators alone have access"
}

"== done: $script:count change(s). Restart Windows to apply the LSASS protection and the SSH settings."
