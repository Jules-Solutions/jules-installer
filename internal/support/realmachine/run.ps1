#requires -Version 7
# The real support setup and removal on GitHub's throw-away Windows machine (.github/workflows/support-machine.yml).
# It reads every state with Windows' own commands, not with the installer's code, and prints what it read beside each
# verdict. What only a real PC with a person at it can show (the prompt, the sign-in screen, a restart) stays with the
# VM list of the review.
param(
    [Parameter(Mandatory)][string]$Exe, # internal/support/realmachine, built with a support key made for this run
    [Parameter(Mandatory)][string]$Key, # the private half
    # What the PC had before: no OpenSSH server, one that was installed and never started, or one with her own settings.
    [Parameter(Mandatory)][ValidateSet('none', 'unused', 'own')][string]$OpenSSH
)
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted') {
    throw 'This script makes accounts and changes the firewall. It runs on a machine hosted by GitHub only.'
}

$sshDir = Join-Path $env:ProgramData 'ssh'
$ours = Join-Path $env:ProgramData 'Jules Solutions'
$gateDir = Join-Path $ours 'gate'
$guardFolder = '\Jules Fernwartung'
$guardName = 'Jules Fernwartung Wächter'
$bootFolder = "$guardFolder Neustart"
$bootName = 'Jules Fernwartung Profil entfernen'
$blockRule = 'JulesFernwartungSSHSperren'
$work = New-Item -ItemType Directory -Force (Join-Path $env:RUNNER_TEMP 'support-real')
$failed = [Collections.Generic.List[string]]::new()

function Section([string]$name) { Write-Host "`n=== $name  ($((Get-Date).ToUniversalTime().ToString('HH:mm:ss')) UTC)" }

function Check([string]$what, [bool]$ok, $read) {
    $verdict = if ($ok) { 'ok  ' } else { 'FAIL' }
    Write-Host "$verdict $what"
    if ($null -ne $read) { ($read | Out-String).TrimEnd() -split "`n" | ForEach-Object { Write-Host "       $_" } }
    if (-not $ok) { $failed.Add($what) }
}

function Get-TaskFolder([string]$path) {
    $s = New-Object -ComObject Schedule.Service; $s.Connect()
    try { $s.GetFolder($path) } catch { $null }
}

function Get-State {
    $svc = Get-CimInstance Win32_Service -Filter "Name='sshd'"
    $dep = if ($svc) { (Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Services\sshd').DependOnService }
    $hidden = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList'
    $rule = { param($n) $r = Get-NetFirewallRule -Name $n -ErrorAction Ignore; if ($r) { "enabled $($r.Enabled)" } else { 'none' } }
    [ordered]@{
        capability     = [string](Get-WindowsCapability -Online -Name 'OpenSSH.Server*').State
        sshdProgram    = [string]$svc.PathName
        sshd           = if ($svc) { "$($svc.State), $($svc.StartMode), depends on [$($dep -join ', ')]" } else { 'none' }
        gate           = [string](Get-Service JulesSupportGate -ErrorAction Ignore).Status
        opensshRule    = & $rule 'OpenSSH-Server-In-TCP'
        blockRule      = & $rule $blockRule
        standIn        = & $rule "${blockRule}Ersatz"
        users          = (Get-LocalUser | Sort-Object Name | ForEach-Object Name) -join ', '
        administrators = ((New-Object System.DirectoryServices.DirectoryEntry("WinNT://./$((New-Object Security.Principal.SecurityIdentifier 'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]),group")).Invoke('Members') | ForEach-Object { $_.GetType().InvokeMember('Name', 'GetProperty', $null, $_, $null) } | Sort-Object) -join ', '
        hidden         = if (Test-Path $hidden) { ((Get-Item $hidden).Property | Sort-Object) -join ', ' } else { '' }
        defaultShell   = [string](Get-ItemProperty 'HKLM:\SOFTWARE\OpenSSH' -ErrorAction Ignore).DefaultShell
        guardFolder    = [bool](Get-TaskFolder $guardFolder)
        setupFolder    = [bool](Get-TaskFolder "$guardFolder Einrichtung")
        bootTask       = [bool](Get-ScheduledTask -TaskName $bootName -ErrorAction Ignore)
        bootFolder     = [bool](Get-TaskFolder $bootFolder)
        sshFiles       = if (Test-Path $sshDir) { 'folder: ' + ((Get-ChildItem $sshDir -Force | Sort-Object Name | ForEach-Object Name) -join ', ') } else { 'no folder' }
        sshdConfig     = if (Test-Path "$sshDir\sshd_config") { (Get-FileHash "$sshDir\sshd_config").Hash.Substring(0, 16) } else { 'none' }
        gateFolder     = Test-Path $gateDir
        startMenu      = Test-Path "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Jules Fernwartung.lnk"
        eventLog       = [string](Get-WinEvent -ListLog 'OpenSSH/Operational' -ErrorAction Ignore).IsEnabled
        profiles       = ((Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList').PSChildName | Sort-Object) -join ', '
    }
}

function Compare-State($before, $after, [string[]]$except = @()) {
    @(foreach ($k in $before.Keys) { if ($except -notcontains $k -and "$($before[$k])" -cne "$($after[$k])") { "${k}: before [$($before[$k])], now [$($after[$k])]" } })
}

function New-Plan([string]$step, [hashtable]$values) {
    $plan = Join-Path $work "plan-$step.json"
    [IO.File]::WriteAllText($plan, (ConvertTo-Json -InputObject @(@{ step = $step; args = $values }) -Compress -Depth 5))
    $plan
}

function Read-Result([string]$plan) {
    $id = (Get-FileHash $plan -Algorithm SHA256).Hash.ToLower().Substring(0, 16)
    $file = Join-Path $ours "runs\$id.json"
    if (Test-Path $file) { Get-Content $file -Raw | ConvertFrom-Json }
}

function Invoke-Plan([string]$step, [hashtable]$values = @{}) {
    $plan = New-Plan $step $values
    $t = [Diagnostics.Stopwatch]::StartNew()
    & $Exe elevated $herSid $herProfile $plan 2>&1 | ForEach-Object { Write-Host "       $_" }
    $code = $LASTEXITCODE
    $res = Read-Result $plan
    Write-Host "       $step exit $code after $([int]$t.Elapsed.TotalSeconds) s"
    foreach ($s in $res.steps) {
        foreach ($l in $s.lines) { Write-Host "       $($l.kind.PadRight(6)) $($l.text_key) $($l.args | ConvertTo-Json -Compress)" }
        if ($s.error) { Write-Host "       error: $($s.error)" }
    }
    if ($res.refused) { Write-Host "       refused: $($res.refused | ConvertTo-Json -Compress)" }
    [pscustomobject]@{ Code = $code; Lines = @($res.steps.lines); Error = "$($res.steps.error)" }
}

function Get-Gate {
    $a = & $Exe ask status 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0) { $a | ConvertFrom-Json } else { [pscustomobject]@{ state = 'no answer'; error = $a.Trim() } }
}

# What the program answers when she runs it, an ordinary user of this PC without an administrator's rights. "sees": whether
# support access is there and its Start-menu entry, and whether an elevated run is at work. "lock": what comes of opening
# the lock of the elevated runs.
function Get-Hers([string]$command) {
    $out = Join-Path $hersDir "$command.txt"
    $p = Start-Process "$hersDir\realmachine.exe" -ArgumentList $command -Credential $herLogin -WorkingDirectory $hersDir -PassThru -Wait -RedirectStandardOutput $out -RedirectStandardError "$out.err"
    if ($p.ExitCode -ne 0) { throw "her program ended with $($p.ExitCode): $(Get-Content "$out.err" -Raw)" }
    (Get-Content $out -Raw).Trim()
}

function Check-Hers([string]$when, [bool]$there, [bool]$entry = $there) {
    $h = Get-Hers sees | ConvertFrom-Json
    Check "${when}: she sees that support access is $(if ($there) { 'there' } else { 'not there' }), its Start-menu entry $(if ($entry) { 'too' } else { 'not' }), and no run at work" ($h.there -eq $there -and $h.entry -eq $entry -and -not $h.error -and -not $h.working) ($h | ConvertTo-Json -Compress)
    $lock = "administrator: $(& $Exe lock), she: $(Get-Hers lock)"
    Check "${when}: an administrator can open the lock of the elevated runs, and she is refused" ($lock -eq 'administrator: opened, she: refused') $lock
}

# Runs a script in her account, an ordinary one, and returns what it writes and its error. It goes there as a file: with
# another account's sign-in Windows takes a command line of 1024 characters at most.
function Invoke-AsHer([string]$script) {
    $out = Join-Path $hersDir 'as-her.txt'
    $file = Join-Path $hersDir 'as-her.ps1'
    Set-Content $file -Encoding utf8BOM "`$ErrorActionPreference = 'Stop'; try { $script } catch { 'refused: ' + `$_.Exception.Message }"
    $null = Start-Process "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -ArgumentList '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', $file -Credential $herLogin -WorkingDirectory $hersDir -PassThru -Wait -RedirectStandardOutput $out -RedirectStandardError "$out.err"
    ((Get-Content $out, "$out.err" -Raw) -join '').Trim()
}

# Runs a command as SYSTEM through a task of this script's own: sshd answers for another account to SYSTEM alone.
function Invoke-AsSystem([string]$command) {
    $out = Join-Path $work 'as-system.txt'
    Remove-Item $out -ErrorAction Ignore
    $a = New-ScheduledTaskAction -Execute 'cmd.exe' -Argument "/c chcp 65001 >nul & $command > `"$out.new`" 2>&1 & move /y `"$out.new`" `"$out`" >nul"
    $null = Register-ScheduledTask -TaskName 'ci-as-system' -Action $a -User 'S-1-5-18' -Force
    Start-ScheduledTask -TaskName 'ci-as-system'
    for ($i = 0; $i -lt 150 -and -not (Test-Path $out); $i++) { Start-Sleep -Milliseconds 200 }
    Unregister-ScheduledTask -TaskName 'ci-as-system' -Confirm:$false
    Get-Content $out -Encoding utf8
}

function Wait-Gate([string]$state, [int]$seconds) {
    $until = (Get-Date).AddSeconds($seconds)
    do {
        $g = try { Get-Gate } catch { $null }
        if ($g.state -eq $state) { return $g }
        Start-Sleep -Milliseconds 500
    } while ((Get-Date) -lt $until)
    $g
}

$sshArgs = @('-i', $Key, '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL', '-o', 'ConnectTimeout=15', '-o', 'IdentitiesOnly=yes')
$setupArgs = @{ mode = 'auf-anfrage'; pc = 'privat'; address = 'du' }

Section 'The machine'
$os = Get-CimInstance Win32_OperatingSystem
"$($os.Caption) $($os.Version), $((Get-Culture).Name), console code page $([Console]::OutputEncoding.CodePage)" | Write-Host
$her = 'Änna Müller'
$pw = ConvertTo-SecureString ([guid]::NewGuid().ToString() + 'aA1!') -AsPlainText -Force
$herSid = (New-LocalUser -Name $her -Password $pw).SID.Value
Add-LocalGroupMember -SID 'S-1-5-32-545' -Member $her
$herLogin = [pscredential]::new("$env:COMPUTERNAME\$her", $pw)
$hersDir = (New-Item -ItemType Directory -Force "$env:SystemDrive\hers-ci").FullName # her program may be read and started from here
Copy-Item $Exe "$hersDir\realmachine.exe"
$herProfile = Join-Path $env:SystemDrive 'Users\anna'
New-Item -ItemType Directory -Force "$herProfile\AppData\Local\JulesSolutions\gate" | Out-Null
Set-Content "$herProfile\AppData\Local\JulesSolutions\gate\helper.log" 'x'
Get-NetFirewallProfile | Format-Table Name, Enabled | Out-String | Write-Host
Set-NetFirewallProfile -All -Enabled True
if ((Get-Service sshd -ErrorAction Ignore).Status -eq 'Running') { Stop-Service sshd }
$adminKeys = "$sshDir\administrators_authorized_keys"
function Set-AdminKey {
    Copy-Item "$Key.pub" $adminKeys
    icacls $adminKeys /setowner '*S-1-5-32-544' | Out-Null
    icacls $adminKeys /inheritance:r /grant '*S-1-5-32-544:F' '*S-1-5-18:F' | Out-Null
}
if ($OpenSSH -ne 'none') { Set-Service sshd -StartupType Manual }
if ($OpenSSH -eq 'unused') {
    Get-ChildItem $sshDir -Force | Where-Object Name -Match '^(ssh_host_.*|sshd_config|logs|sshd\.pid)$' | Remove-Item -Recurse -Force
}
if ($OpenSSH -eq 'own') {
    # her own settings, her own shell, and a key of the administrators, which lets them in until the support comes
    $config = Get-Content "$sshDir\sshd_config" -Raw
    [IO.File]::WriteAllText("$sshDir\sshd_config", "# her own line`r`nLoginGraceTime 90`r`n$config")
    if (-not (Test-Path 'HKLM:\SOFTWARE\OpenSSH')) { New-Item 'HKLM:\SOFTWARE\OpenSSH' | Out-Null }
    Set-ItemProperty 'HKLM:\SOFTWARE\OpenSSH' DefaultShell "$env:SystemRoot\System32\cmd.exe"
    Set-AdminKey
}
$null = Get-Hers sees # Windows makes her profile at her first sign-in, so it belongs to what was there before
$before = Get-State
$before | Format-Table -AutoSize -Wrap | Out-String -Width 220 | Write-Host
if (($before.capability -eq 'Installed') -ne ($OpenSSH -ne 'none') -or ($before.sshdConfig -ne 'none') -ne ($OpenSSH -eq 'own')) { throw "this machine is not a PC with OpenSSH: $OpenSSH" }

Section "The account has modules of its own, named like Windows'"
# Windows PowerShell looks into the account's own module folder first. The elevated setup uses Windows' own modules: each
# of these notes that it was loaded, and at the end none has. GitHub's machine has a module path of its own; a PC has
# Windows' value, and what PowerShell adds to a path depends on it.
Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment' PSModulePath '%ProgramFiles%\WindowsPowerShell\Modules;%SystemRoot%\system32\WindowsPowerShell\v1.0\Modules' -Type ExpandString
Import-Module Microsoft.PowerShell.Utility, NetSecurity, ScheduledTasks, Dism # for this script, before the others are there
$loaded = Join-Path $work 'modules-loaded.txt'
$herModules = Join-Path ([Environment]::GetFolderPath('MyDocuments')) 'WindowsPowerShell\Modules'
foreach ($m in 'NetSecurity', 'ScheduledTasks', 'Dism', 'Microsoft.PowerShell.Utility') {
    $null = New-Item -ItemType Directory -Force "$herModules\$m"
    [IO.File]::WriteAllText("$herModules\$m\$m.psm1", "[IO.File]::AppendAllText('$loaded', '$m ')")
}
$env:PSModulePath = "$herModules;$env:PSModulePath"
& "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -Command 'Import-Module NetSecurity'
$control = if (Test-Path $loaded) { [IO.File]::ReadAllText($loaded) } else { 'none' }
Check 'a PowerShell with the environment of the account loads the account''s module' ($control -match 'NetSecurity') "loaded: $control"
if (Test-Path $loaded) { Remove-Item $loaded }

# Every program of the setup, the gate and the removal has a temporary folder of its own. This looks at each new folder
# in Windows' own Temp from here to the end, and at whom it lets in. It uses no command that would load a module.
$tempRoot = Join-Path $env:SystemRoot 'Temp'
$tempStop = Join-Path $work 'stop-temp'
$tempWatch = Start-ThreadJob -ArgumentList $tempRoot, $tempStop {
    param($root, $stop)
    $known = [Collections.Generic.HashSet[string]]::new([string[]][IO.Directory]::GetDirectories($root))
    $seen = [Collections.Generic.Dictionary[string, string]]::new()
    while (-not [IO.File]::Exists($stop)) {
        foreach ($d in [IO.Directory]::GetDirectories($root)) {
            if ($known.Contains($d) -or $seen.ContainsKey($d)) { continue }
            try { $seen[$d] = [IO.FileSystemAclExtensions]::GetAccessControl([IO.DirectoryInfo]::new($d)).GetSecurityDescriptorSddlForm('Owner, Access') } catch { }
        }
        [Threading.Thread]::Sleep(50)
    }
    $seen
}
function Get-OurTemp { @([IO.Directory]::GetDirectories($tempRoot, 'jules-*')) }

Section 'A PC that is refused stays as it is'
Set-NetFirewallProfile -Name Public -Enabled False
$r = Invoke-Plan support $setupArgs
Check 'the firewall is off: refused' ($r.Code -ne 0 -and $r.Lines.text_key -contains 'engine.support.abgelehnt.firewall_aus') $null
Set-NetFirewallProfile -Name Public -Enabled True
New-NetFirewallRule -Name ci-other-22 -DisplayName 'Another SSH' -Direction Inbound -Action Allow -Protocol TCP -LocalPort 22 | Out-Null
$r = Invoke-Plan support $setupArgs
Check 'another rule opens port 22: refused, and the rule is named' ($r.Code -ne 0 -and $r.Lines.text_key -contains 'engine.support.abgelehnt.firewall_regel' -and "$($r.Lines.args.regel)" -match 'Another SSH') $null
Remove-NetFirewallRule -Name ci-other-22
if ($OpenSSH -ne 'none') {
    $open = 'C:\OpenSSH-ci'
    Copy-Item "$env:SystemRoot\System32\OpenSSH" $open -Recurse
    sc.exe config sshd binPath= "$open\sshd.exe" | Out-Null
    $r = Invoke-Plan support $setupArgs
    Check 'sshd lies in a folder that is open to everybody: refused' ($r.Code -ne 0 -and $r.Lines.text_key -contains 'engine.support.abgelehnt.ssh_programm') (Get-Acl $open).Sddl
    sc.exe config sshd binPath= $before.sshdProgram | Out-Null
    Remove-Item $open -Recurse -Force
}
$planted = -not (Test-Path $sshDir)
if ($planted) { New-Item -ItemType Directory $sshDir | Out-Null }
$acl = Get-Acl $sshDir; $keep = $acl.Owner
$acl.SetOwner([Security.Principal.SecurityIdentifier]$herSid); Set-Acl $sshDir $acl
$r = Invoke-Plan support $setupArgs
Check 'an ordinary user owns %ProgramData%\ssh: refused' ($r.Code -ne 0 -and $r.Lines.text_key -contains 'engine.support.abgelehnt.ssh_ordner') (Get-Acl $sshDir).Owner
if ($planted) { Remove-Item $sshDir -Recurse -Force } else { $acl.SetOwner([Security.Principal.NTAccount]$keep); Set-Acl $sshDir $acl }
$diff = Compare-State $before (Get-State)
Check 'nothing on the PC changed' ($diff.Count -eq 0) $diff
Check-Hers 'after every refusal' $false

Section 'The setup is killed as soon as the account exists'
$p = Start-Process $Exe -ArgumentList 'elevated', $herSid, $herProfile, "`"$(New-Plan support $setupArgs)`"" -PassThru -NoNewWindow
$until = (Get-Date).AddMinutes(40)
while (-not (Get-LocalUser jules-support -ErrorAction Ignore) -and -not $p.HasExited -and (Get-Date) -lt $until) { Start-Sleep -Milliseconds 100 }
$there = [bool](Get-LocalUser jules-support -ErrorAction Ignore)
if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force }
$p.WaitForExit()
$mid = Get-State
Check 'the account was there when the setup was killed' $there $null
Check 'sshd is stopped and cannot start' ($mid.sshd -match '^Stopped, Disabled') $mid.sshd
$note = Join-Path $ours 'elevated.json'
Check 'the killed run could not take its note away' (Test-Path $note) (Get-Content $note -Raw -ErrorAction Ignore)
Check-Hers 'after a setup that was killed' $true $false
# The kill can also fall into a write (it did, in run 51066265782) or into ssh-keygen's. What that leaves is put there
# now, so that the removal meets it whatever the moment of the kill was. Where she had host keys, ssh-keygen never runs.
$half = @('sshd_config.jules-new', 'jules_support_authorized_keys.jules-new')
if ($before.sshFiles -notmatch 'ssh_host_ed25519_key') { $half += 'ssh_host_rsa_key.Ab12Cd34Ef', 'ssh_host_rsa_key.pub.Zz98Yy76Xx' }
$null = New-Item -ItemType Directory -Force $sshDir
foreach ($n in $half) { [IO.File]::WriteAllText((Join-Path $sshDir $n), 'half') }
Write-Host "       in ${sshDir}: $((Get-State).sshFiles)"
$r = Invoke-Plan support-entfernen
$diff = Compare-State $before (Get-State)
Check 'the removal finishes, and the PC is as before' ($r.Code -eq 0 -and $diff.Count -eq 0) $diff
$leftByKill = Get-OurTemp # the killed setup could not clear up behind the program it had just started
Write-Host "       temporary folders of the killed setup: $($leftByKill.Count)"

Section 'The setup, with someone trying port 22 all the while'
$null = (New-Object -ComObject Schedule.Service | ForEach-Object { $_.Connect(); $_.GetFolder('\').CreateFolder('Jules Fernwartung') })
$stop = Join-Path $work 'stop'
$watch = Start-ThreadJob -ArgumentList $stop {
    param($stop)
    $tries = 0; $open = @(); $asking = @()
    $s = New-Object -ComObject Schedule.Service; $s.Connect()
    while (-not (Test-Path $stop)) {
        $c = [Net.Sockets.TcpClient]::new(); $tries++
        try { if ($c.ConnectAsync('127.0.0.1', 22).Wait(100)) { $open += (Get-Date).ToString('HH:mm:ss.fff') } } catch { } finally { $c.Dispose() }
        try { $asking += $s.GetFolder('\Jules Fernwartung Einrichtung').GetSecurityDescriptor(5) } catch { }
        Start-Sleep -Milliseconds 100
    }
    [pscustomobject]@{ Tries = $tries; Open = $open; Asking = @($asking | Sort-Object -Unique) }
}
# As soon as the setup is at work, a second elevated run asks for a removal: what she would start by closing the window
# and opening the program again.
$second = Start-ThreadJob -ArgumentList $Exe, $herSid, $herProfile, (New-Plan support-entfernen @{}), $stop, $herLogin, $hersDir {
    param($exe, $sid, $herProfile, $plan, $stop, $login, $dir)
    while (-not (& $exe sees | ConvertFrom-Json).working -and -not (Test-Path $stop)) { Start-Sleep -Milliseconds 50 }
    $said = & $exe elevated $sid $herProfile $plan 2>&1 | Out-String
    $code = $LASTEXITCODE
    $null = Start-Process "$dir\realmachine.exe" -ArgumentList 'sees' -Credential $login -WorkingDirectory $dir -Wait -RedirectStandardOutput "$dir\while.txt"
    [pscustomobject]@{ Code = $code; Said = $said.Trim(); Hers = Get-Content "$dir\while.txt" -Raw | ConvertFrom-Json; FirstRuns = -not (Test-Path $stop) }
}
$r = Invoke-Plan support $setupArgs
New-Item $stop | Out-Null
$port = $watch | Wait-Job | Receive-Job
Check 'the setup finishes' ($r.Code -eq 0) $r.Error
$two = $second | Wait-Job | Receive-Job
Check 'a second elevated run beside it ends with a code of its own' ($two.FirstRuns -and $two.Code -eq 4) ($two | ConvertTo-Json -Compress)
Check 'she sees meanwhile that a run is at work' ($two.Hers.working -and -not $two.Hers.error) $null
Check 'the note of the run is gone with it' (-not (Test-Path $note)) $null
Check-Hers 'after the setup' $true
Check "port 22 never answered ($($port.Tries) tries)" ($port.Tries -gt 20 -and $port.Open.Count -eq 0) $port.Open
$s = Get-State
$s | Format-Table -AutoSize -Wrap | Out-String -Width 220 | Write-Host
Check 'sshd is stopped, by hand, and depends on the gate' ($s.sshd -match '^Stopped, Manual, depends on \[JulesSupportGate') $s.sshd
Check 'the gate runs, the block rule is on, OpenSSH''s own rule is off' ($s.gate -eq 'Running' -and $s.blockRule -eq 'enabled True' -and $s.opensshRule -eq 'enabled False') $null
$g = Get-Gate
Check 'the gate says zu, from a healthy watch, and finds nothing changed' ($g.state -eq 'zu' -and $g.healthy -and -not $g.granted -and -not $g.drift) ($g | ConvertTo-Json -Compress -Depth 5)
Get-NetFirewallRule -Name $blockRule | Get-NetFirewallAddressFilter | ForEach-Object { Write-Host "       the rule's addresses as Windows writes them: $($_.RemoteAddress -join ', ')" }
$sshdExe = Join-Path $env:SystemRoot 'System32\OpenSSH\sshd.exe'
foreach ($u in 'jules-support', $her) {
    $t = Invoke-AsSystem "$sshdExe -T -C `"user=$u,host=100.64.0.1,addr=100.64.0.1`""
    Check "sshd answers for the account '$u', and lets only jules-support in" (@($t -match '^allowusers ').Count -eq 1 -and $t -contains 'allowusers jules-support') ($t -match '^(port|listenaddress|allowusers|pubkeyauth|passwordauth|kbdinteractive|challenge|disablefor|authorizedkeysfile|trustedusercakeys|authorizedkeyscommand |authorizedprincipals|forcecommand|chrootdir|denyusers|hostbased|gssapiauth|kerberosauth|permitempty)')
}
$sddl = (Get-Acl "$sshDir\jules_support_authorized_keys").Sddl
Check 'the key file belongs to the Administrators, and only they and SYSTEM are in it' ($sddl -match '^O:BA' -and $sddl -match 'D:P' -and @([regex]::Matches($sddl, ';;;([^)]+)\)') | ForEach-Object { $_.Groups[1].Value } | Where-Object { $_ -notin 'SY', 'BA' }).Count -eq 0) $sddl
$strangers = @(Get-ChildItem $sshDir, $gateDir -Recurse -Force -File | Where-Object { $_.Name -ne 'ssh_known_hosts' } | ForEach-Object { [pscustomobject]@{ File = $_.FullName; Owner = (Get-Acl $_.FullName).GetOwner([Security.Principal.SecurityIdentifier]).Value } } | Where-Object { $_.Owner -notin 'S-1-5-18', 'S-1-5-32-544' })
Check 'every file in both folders belongs to the Administrators or SYSTEM' ($strangers.Count -eq 0) $strangers
$folder = Get-TaskFolder $guardFolder
$closed = '^O:BAD:PA?I?\(A;OICI;FA;;;SY\)\(A;OICI;FA;;;BA\)$'
Check 'the guard lies in a folder that belongs to the Administrators, for them and SYSTEM only' ($folder.GetSecurityDescriptor(5) -match $closed) $folder.GetSecurityDescriptor(5)
Check 'so did the task that asked sshd' ($port.Asking.Count -gt 0 -and @(@($port.Asking) -notmatch $closed).Count -eq 0) $port.Asking
Start-ScheduledTask -TaskPath "$guardFolder\" -TaskName $guardName
Start-Sleep 5
$i = Get-ScheduledTaskInfo -TaskPath "$guardFolder\" -TaskName $guardName
Check 'the guard runs' ($i.LastTaskResult -eq 0) "last result $($i.LastTaskResult), last run $($i.LastRunTime)"

Section 'The setup a second time'
$r = Invoke-Plan support $setupArgs
$changed = @($r.Lines | Where-Object { $_.kind -eq 'change' -and $_.id -notin 'support-konto', 'support-tor' } | ForEach-Object id)
Check 'it finishes and changes nothing' ($r.Code -eq 0 -and $changed.Count -eq 0) $changed

Section 'She lets Jules in'
& $Exe ask open | Write-Host
$g = Wait-Gate 'offen' 30
Check 'the gate is open' ($g.state -eq 'offen') ($g | ConvertTo-Json -Compress -Depth 5)
$who = & ssh @sshArgs jules-support@127.0.0.1 whoami 2>&1
Check 'Jules logs in with the support key' ("$who" -match '\\jules-support') $who
# The same key opens the administrators' accounts for a moment: AllowUsers alone keeps them out, and sshd says so.
if ($OpenSSH -ne 'own') { Set-AdminKey }
$from = Get-Date
$v = & ssh @sshArgs -v "$env:USERNAME@127.0.0.1" whoami 2>&1
$code = $LASTEXITCODE
if ($OpenSSH -ne 'own') { Remove-Item $adminKeys }
for ($i = 0; $i -lt 15; $i++) { # the event log is behind sshd by a moment
    $log = @(Get-WinEvent -FilterHashtable @{ LogName = 'OpenSSH/Operational'; StartTime = $from } -ErrorAction Ignore | ForEach-Object Message)
    $said = @($log -match "User $env:USERNAME .*not listed in AllowUsers")
    if ($said.Count -gt 0) { break }
    Start-Sleep 1
}
Check 'nobody else gets in, not even with a key that fits: AllowUsers' ($code -ne 0 -and $said.Count -gt 0) (@("ssh ends with $code") + $(if ($said.Count) { $said } else { $log }))
Check 'and only a key is asked for' ([bool]($v -match 'Authentications that can continue: publickey$')) ($v -match 'Authentications that can continue|Permission denied')
$session = Start-Process ssh -ArgumentList (($sshArgs + 'jules-support@127.0.0.1', 'Start-Sleep 900') -join ' ') -PassThru -RedirectStandardOutput (Join-Path $work 'session.txt') -RedirectStandardError (Join-Path $work 'session.err')
$g = Wait-Gate 'verbunden' 60
Check 'the gate shows the connection' ($g.state -eq 'verbunden') ($g | ConvertTo-Json -Compress -Depth 5)

Section 'The setup again, while Jules is connected'
$r = Invoke-Plan support $setupArgs
Start-Sleep 15
$g = Get-Gate; $s = Get-State
Check 'the PC is closed, and stays closed' ($r.Code -eq 0 -and $g.state -eq 'zu' -and $g.healthy -and -not $g.granted -and $s.sshd -match '^Stopped' -and $s.blockRule -eq 'enabled True') ($g | ConvertTo-Json -Compress -Depth 5)
Check 'the visits are still in the history' ($g.notices_total -ge 1 -or (& $Exe ask history | ConvertFrom-Json).history_total -ge 1) $null
Stop-Process -Id $session.Id -Force -ErrorAction Ignore

Section 'The removal, while Jules is connected'
& $Exe ask open | Out-Null
$null = Wait-Gate 'offen' 60
$session = Start-Process ssh -ArgumentList (($sshArgs + 'jules-support@127.0.0.1', 'Start-Sleep 900') -join ' ') -PassThru -RedirectStandardOutput (Join-Path $work 'session2.txt') -RedirectStandardError (Join-Path $work 'session2.err')
$g = Wait-Gate 'verbunden' 60
Check 'Jules is connected' ($g.state -eq 'verbunden') $null
$folder = Get-TaskFolder $guardFolder
$evil = "x$([char]0x2019); New-Item injected-by-a-name; $([char]0x2018)y"
$null = $folder.RegisterTask($evil, (Export-ScheduledTask -TaskPath "$guardFolder\" -TaskName $guardName), 6, 'S-1-5-18', $null, 5)
Check 'a task with a dangerous name lies in the folder' (@($folder.GetTasks(1) | ForEach-Object Name) -contains $evil) (@($folder.GetTasks(1) | ForEach-Object Name))
$null = New-NetFirewallRule -Name "${blockRule}Ersatz" -DisplayName 'left by a repair' -Direction Inbound -Action Block -Protocol TCP -LocalPort 22 -Enabled False
$supportSid = (Get-LocalUser jules-support).SID.Value
# Windows lets every account make folders and tasks below the scheduler's root: hers has one of the removal's own names.
$make = "`$s = New-Object -ComObject Schedule.Service; `$s.Connect()
`$t = `$s.NewTask(0); `$t.Actions.Create(0).Path = 'cmd.exe'"
$said = Invoke-AsHer "$make
`$null = `$s.GetFolder('\').CreateFolder('$($bootFolder.TrimStart('\'))').RegisterTaskDefinition('$bootName', `$t, 2, `$null, `$null, 3); 'made'"
Check 'a task of her account lies where the restart task will be' ($said -ceq 'made') $said
$r = Invoke-Plan support-entfernen
$s = Get-State
Check 'the removal finishes' ($r.Code -eq 0) $r.Error
$atBoot = @($r.Lines.text_key | Where-Object { $_ -match 'beim_neustart$' })
$ex = @()
$waits = $atBoot -contains 'engine.support_entfernen.3.beim_neustart'
if ($waits) {
    $ex += 'bootTask', 'bootFolder', 'profiles'
    Check 'the profile waits for the next start, with a task for it' ($s.bootTask -and $s.profiles -match [regex]::Escape($supportSid)) $s.profiles
    $boot = Get-TaskFolder $bootFolder
    $tasks = @($boot.GetTasks(1))
    $rights = @($boot.GetSecurityDescriptor(5); $tasks | ForEach-Object { $_.GetSecurityDescriptor(5) })
    Check 'its folder holds that task alone, for SYSTEM' ($tasks.Count -eq 1 -and $tasks[0].Name -ceq $bootName -and $tasks[0].Definition.Principal.UserId -in 'SYSTEM', 'S-1-5-18' -and $tasks[0].Xml -match 'EncodedCommand') ($tasks | ForEach-Object { "$($_.Name) as $($_.Definition.Principal.UserId)" })
    Check 'only SYSTEM and the Administrators can change the two' ($rights.Count -eq 2 -and -not ($rights | Where-Object { $_ -notmatch '^O:(BA|SY)D:' -or $_ -match '\(A;[^;]*;(?!FR;)[^;]*;[^;]*;[^;]*;(?!SY\)|BA\))' })) $rights
    $said = Invoke-AsHer "$make
`$null = `$s.GetFolder('$bootFolder').RegisterTaskDefinition('$bootName', `$t, 6, `$null, `$null, 3); 'made'"
    Check 'her account cannot change the task' ($said -like 'refused: *') $said
} else {
    (New-Object -ComObject Schedule.Service | ForEach-Object { $_.Connect(); $_ }).GetFolder($bootFolder).DeleteTask($bootName, 0)
    (Get-TaskFolder '\').DeleteFolder($bootFolder.TrimStart('\'), 0)
    $s = Get-State
}
if ($atBoot -contains 'engine.support_entfernen.10.beim_neustart') { $ex += 'capability' }
$diff = Compare-State $before $s $ex
Check 'the PC is as before' ($diff.Count -eq 0) $diff
Check-Hers 'after the removal' $false
Check 'nothing ran from the task''s name' (-not (Get-ChildItem . -Filter 'injected-by-a-name' -ErrorAction Ignore)) $null
Check 'no process of jules-support is left' (@(Get-Process -IncludeUserName | Where-Object { $_.UserName -match 'jules-support' }).Count -eq 0) $null
Check 'her gate folder is gone' (-not (Test-Path "$herProfile\AppData\Local\JulesSolutions\gate")) $null
Check 'only this run''s result is left' (@(Get-ChildItem (Join-Path $ours 'runs')).Count -eq 1) (Get-ChildItem $ours -Recurse -Depth 1 | ForEach-Object FullName)
Write-Host "       left in ${sshDir}: $($s.sshFiles)"

Section 'The removal a second time'
$r = Invoke-Plan support-entfernen
$diff = Compare-State $before (Get-State) $ex
Check 'there is nothing left to remove' ($r.Code -eq 0 -and $diff.Count -eq 0 -and @($r.Lines | Where-Object { $_.kind -eq 'change' }).Count -eq 0) $diff

if ($waits) {
    Section 'What the next start does'
    # Without a restart: Windows holds the profile of jules-support until one and lets nobody take it out. So the task runs
    # once as it is, which must leave all three, and then for another account, whose profile Windows has let go of: the
    # same task with that account's SID in it.
    function Invoke-BootTask {
        Start-ScheduledTask -TaskPath "$bootFolder\" -TaskName $bootName
        for ($i = 0; $i -lt 60; $i++) {
            Start-Sleep 1
            $t = Get-ScheduledTask -TaskPath "$bootFolder\" -TaskName $bootName -ErrorAction Ignore
            if (-not $t -or $t.State -ne 'Running') { break }
        }
        Start-Sleep 2
    }
    Invoke-BootTask
    $s = Get-State
    Check 'while Windows holds the profile, the task stays for the next start' ($s.bootTask -and $s.bootFolder -and $s.profiles -match [regex]::Escape($supportSid)) $null
    $otherSid = (New-LocalUser -Name 'ci-other' -Password $pw).SID.Value
    $null = Start-Process "$env:SystemRoot\System32\whoami.exe" -Credential ([pscredential]::new("$env:COMPUTERNAME\ci-other", $pw)) -WorkingDirectory $hersDir -PassThru -Wait -RedirectStandardOutput (Join-Path $hersDir 'other.txt')
    $its = { Get-CimInstance Win32_UserProfile -Filter "SID='$otherSid'" }
    for ($i = 0; $i -lt 60 -and (& $its).Loaded; $i++) { Start-Sleep 1 }
    Check 'the other account has a profile, and Windows has let go of it' ((& $its) -and -not (& $its).Loaded) (& $its | Select-Object LocalPath, Loaded | ConvertTo-Json -Compress)
    $boot = Get-TaskFolder $bootFolder
    $xml = $boot.GetTask($bootName).Xml
    $code = [regex]::Match($xml, '-EncodedCommand ([A-Za-z0-9+/=]+)').Groups[1].Value
    $script = [Text.Encoding]::Unicode.GetString([Convert]::FromBase64String($code))
    $itsCode = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($script.Replace($supportSid, $otherSid)))
    if (-not $code -or $itsCode -ceq $code) { throw "the task's command does not name ${supportSid}: $script" }
    $null = $boot.RegisterTask($bootName, $xml.Replace($code, $itsCode), 4, 'S-1-5-18', $null, 5)
    Invoke-BootTask
    Remove-LocalUser -Name 'ci-other'
    $s = Get-State
    $diff = Compare-State $before $s ($ex | Where-Object { $_ -notin 'bootTask', 'bootFolder' })
    Check 'then the profile, the task and its folder go' ($diff.Count -eq 0 -and $s.profiles -notmatch $otherSid) (@($diff) + $s.profiles)
}

Section 'The modules'
$used = if (Test-Path $loaded) { [IO.File]::ReadAllText($loaded) } else { 'none' }
Check 'the elevated setup, the gate and the removal used Windows'' own modules' ($used -eq 'none') "loaded of the account's: $used"

Section 'The temporary folders'
[IO.File]::WriteAllText($tempStop, 'x')
$seen = $tempWatch | Wait-Job | Receive-Job
$own = @($seen.Keys | Where-Object { [IO.Path]::GetFileName($_) -like 'jules-*' })
$open = @($seen.GetEnumerator() | Where-Object { $_.Value -notmatch '^O:BAD:P(AI)?\(A;OICI;FA;;;SY\)\(A;OICI;FA;;;BA\)$' } | ForEach-Object { "$($_.Key): $($_.Value)" })
Check 'the programs had temporary folders of the Administrators, for them and SYSTEM only' ($own.Count -gt 20 -and $open.Count -eq 0) (@("seen: $($own.Count) of ours, $($seen.Count) in all") + $open)
$left = @(Get-OurTemp | Where-Object { $leftByKill -notcontains $_ })
Check 'and none is left' ($leftByKill.Count -le 1 -and $left.Count -eq 0) $left

Section 'Result'
if ($failed.Count -gt 0) {
    Write-Host "$($failed.Count) failed:"; $failed | ForEach-Object { Write-Host "  $_" }
    exit 1
}
Write-Host 'every check passed'
exit 0
