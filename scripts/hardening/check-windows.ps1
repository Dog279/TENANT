# check-windows.ps1 - after harden-windows.ps1 and installing Tenant, sign in as a STANDARD
# user (not an administrator) and run this. It tries what such a user could do to a Tenant that
# runs as another account: read its secrets and memory, replace its binary or service, open its
# process, use its dashboard without the key. Read-only, except write probes that create and at
# once delete an empty file. Prints one line per problem and exits 1 if there is any.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File check-windows.ps1
$ErrorActionPreference = 'SilentlyContinue'
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (([Security.Principal.WindowsPrincipal]$id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error 'check-windows.ps1: run this as a standard user, not as an administrator'; exit 2
}
$script:problems = 0
function Bad($m) { $script:problems++; Write-Output "  PROBLEM: $m" }
function Ok($m) { Write-Output "  ok: $m" }
"as $($id.Name)"
Add-Type -Namespace Chk -Name Api -MemberDefinition @'
[DllImport("kernel32.dll", SetLastError=true)] public static extern IntPtr OpenProcess(uint access, bool inherit, int pid);
[DllImport("kernel32.dll")] public static extern bool CloseHandle(IntPtr h);
[DllImport("advapi32.dll", SetLastError=true)] public static extern IntPtr OpenSCManager(string machine, string db, uint access);
[DllImport("advapi32.dll", SetLastError=true, CharSet=CharSet.Unicode)] public static extern IntPtr OpenService(IntPtr scm, string name, uint access);
[DllImport("advapi32.dll")] public static extern bool CloseServiceHandle(IntPtr h);
'@

# Tenant's services, and the directories and binaries their command lines name. Read from the
# registry: Tenant's services refuse a standard user even a query, so WMI does not list them.
$services = @('Tenant', 'TenantChild' | Where-Object { Test-Path "HKLM:\SYSTEM\CurrentControlSet\Services\$_" })
$cmds = @($services | ForEach-Object { (Get-ItemProperty "HKLM:\SYSTEM\CurrentControlSet\Services\$_").ImagePath } | Where-Object { $_ })
$bins = @($cmds | ForEach-Object { if ($_ -match '^"([^"]+)"|^(\S+)') { $Matches[1] + $Matches[2] } })
$bins += Join-Path $env:ProgramFiles 'Tenant\tenant.exe'
$dirs = @($cmds | ForEach-Object { [regex]::Matches($_, '--(?:config|data|dir)[= ](?:"([^"]+)"|(\S+))') | ForEach-Object { $_.Groups[1].Value + $_.Groups[2].Value } })
# Every account's default directories, the service accounts' and the machine's child directory.
# Your own are skipped: they are meant to be yours.
foreach ($prof in @(Get-ChildItem -Force "$env:SystemDrive\Users" -Directory).FullName + "$env:WINDIR\System32\config\systemprofile" + "$env:WINDIR\ServiceProfiles\LocalService") {
    if ($prof -ne $env:USERPROFILE) { $dirs += "$prof\AppData\Roaming\tenant", "$prof\AppData\Local\tenant" }
}
$dirs += Join-Path $env:ProgramData 'tenant'

'== Tenant''s secrets, memory and keys'
$names = 'config.json', 'credentials.json', 'dashboard-auth-token', 'gateway-auth-token', 'dashboard-lan-key.pem', 'fleet-key', 'fleet-identity.pem',
    'fleet.json', 'peer-key.pem', 'peers.json', 'facts.db', 'episodes.db', 'child\child.json', 'child\child-identity.pem'
function Readable($f) { try { [IO.File]::OpenRead($f).Close(); $true } catch { $false } }
foreach ($d in $dirs | Sort-Object -Unique) {
    # Windows opens a file by its full path when the file's own access list allows it, even in a
    # folder this user cannot list, so the known files are tried by name in every case.
    foreach ($n in $names) { if (Readable "$d\$n") { Bad "$d\$n is readable" } }
    try { $null = Get-ChildItem -LiteralPath $d -Force -ErrorAction Stop }
    catch [UnauthorizedAccessException] { Ok "$d cannot be listed"; continue }
    catch { continue } # not there
    $files = @(Get-ChildItem -LiteralPath $d -Force -Recurse -File) # subfolders it cannot list are left out
    foreach ($f in $files) { if ((Get-Acl -LiteralPath $f.FullName).Owner -ne $id.Name -and (Readable $f.FullName)) { Bad "$($f.FullName) is readable" } }
    Ok "$d is listable; checked the $($files.Count) file(s) it shows"
}

'== could this user replace what runs as SYSTEM?'
foreach ($d in @($bins | Split-Path) + (Join-Path $env:ProgramData 'tenant') + (Join-Path $env:ProgramData 'tenant\child') | Sort-Object -Unique) {
    if (-not (Test-Path -LiteralPath $d)) { continue }
    $t = Join-Path $d ".check-$PID"
    try { [IO.File]::WriteAllText($t, ''); Remove-Item -LiteralPath $t -Force; Bad "this user can create files in $d" } catch { Ok "$d is not writable" }
}
foreach ($b in $bins | Sort-Object -Unique) {
    if (-not (Test-Path -LiteralPath $b)) { continue }
    try { [IO.File]::Open($b, 'Open', 'Write').Close(); Bad "this user can write $b" } catch { Ok "$b is not writable" }
}
$scm = [Chk.Api]::OpenSCManager($null, $null, 0x1) # connect
$rights = [ordered]@{ 'change its configuration' = 0x2; 'stop it' = 0x20; 'change its access list' = 0x40000; 'take ownership' = 0x80000 }
foreach ($s in $services) {
    foreach ($r in $rights.Keys) {
        $h = [Chk.Api]::OpenService($scm, $s, [uint32]$rights[$r])
        if ($h -ne [IntPtr]::Zero) { [void][Chk.Api]::CloseServiceHandle($h); Bad "this user may $r (service $s)" }
    }
    try { [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey("SYSTEM\CurrentControlSet\Services\$s", $true).Close(); Bad "this user can write the registry key of service $s" } catch {}
    Ok "service ${s}: checked configuration, stop, access list, ownership and its registry key"
}

'== Tenant''s running processes'
$procs = @(Get-Process tenant)
if (-not $procs) { '  note: no Tenant process is running; start Tenant and run this again' }
$open = [ordered]@{ 'read its memory' = 0x10; 'write its memory' = 0x28; 'start a thread in it' = 0x2; 'copy its handles' = 0x40 }
foreach ($p in $procs) {
    foreach ($r in $open.Keys) {
        $h = [Chk.Api]::OpenProcess([uint32]$open[$r], $false, $p.Id)
        if ($h -ne [IntPtr]::Zero) { [void][Chk.Api]::CloseHandle($h); Bad "this user can $r (tenant pid $($p.Id))" }
    }
    Ok "pid $($p.Id): checked memory read and write, threads, handles"
}

'== the dashboard without its sign-in key'
try {
    $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 5 http://127.0.0.1:9770/api/status
    Bad "127.0.0.1:9770/api/status answered HTTP $($r.StatusCode) without the key"
} catch {
    if ($_.Exception.Response) { Ok "127.0.0.1:9770/api/status refuses without the key (HTTP $([int]$_.Exception.Response.StatusCode))" }
    else { Ok 'nothing answers on 127.0.0.1:9770' }
}

"== $script:problems problem(s)"
exit [int]($script:problems -gt 0)
