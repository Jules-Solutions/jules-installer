# Preflight.ps1 - readings for step 00 that the guided installer's page 3 shows: Smart App Control and the remote
# access already on this PC. Data only: the step writes the German lines. ASCII, read by 5.1 and 7.
# Dot-source it after Common.ps1:  . (Join-Path $PSScriptRoot '..\lib\Preflight.ps1')

# ------------------------------------------------------------------ Smart App Control
# Smart App Control is the App Control policy VerifiedAndReputableDesktop {0283ac0f-...}; in Evaluation the policy
# VerifiedAndReputableDesktopEvaluation {1283ac0f-...} is loaded instead (SAC study, platform repo
# Library/research/smart-app-control-2026-11-30, "S0" and "Inference"). Readings, strongest first:
#   CiTool -lp -json   which policy is loaded and currently enforced; the only reading that tells Evaluation from On
#                      while a registry change waits for CiTool -r or a reboot. Needs an administrator (unelevated it
#                      answers OperationResult 0x80070005), so only the elevated run (-Scope Machine) has it.
#   registry           HKLM\SYSTEM\CurrentControlSet\Control\CI\Policy VerifiedAndReputablePolicyState: 0 Off, 1 On,
#                      2 Evaluation; absent on a Windows without Smart App Control.
#   Defender           Get-MpComputerStatus SmartAppControlState: Off, On, Eval (not documented by Microsoft).
#   Win32_DeviceGuard  UsermodeCodeIntegrityPolicyEnforcementStatus 0/1/2: recorded only; the Evaluation policy also
#                      shows as enforced, so it cannot tell the states apart.

function Resolve-SmartAppControlState {
    # The state from the readings: On, Evaluation, Off or Unknown, and which reading decided it. CiTool wins when it
    # answered; otherwise the registry, checked against Defender: when the two disagree the state is Unknown.
    param($CiTool, $Registry, [string]$Defender)
    if ($CiTool -and $CiTool.Answered) {
        if ($CiTool.OnEnforced) { return [pscustomobject]@{ State = 'On'; Source = 'citool' } }
        if ($CiTool.EvaluationEnforced) { return [pscustomobject]@{ State = 'Evaluation'; Source = 'citool' } }
        return [pscustomobject]@{ State = 'Off'; Source = 'citool' }
    }
    $fromReg = switch ("$Registry") { '0' { 'Off' } '1' { 'On' } '2' { 'Evaluation' } default { '' } }
    $fromDef = switch ("$Defender") { 'Off' { 'Off' } 'On' { 'On' } 'Eval' { 'Evaluation' } 'Evaluation' { 'Evaluation' } default { '' } }
    if ($fromReg -and $fromDef -and $fromReg -ne $fromDef) { return [pscustomobject]@{ State = 'Unknown'; Source = 'registry and Defender disagree' } }
    if ($fromReg) { return [pscustomobject]@{ State = $fromReg; Source = 'registry' } }
    if ($fromDef) { return [pscustomobject]@{ State = $fromDef; Source = 'defender' } }
    if ($null -eq $Registry -and -not $Defender) { return [pscustomobject]@{ State = 'Off'; Source = 'not on this Windows' } }
    return [pscustomobject]@{ State = 'Unknown'; Source = 'no reading' }
}

function ConvertFrom-CiToolPolicyList([string]$Json) {
    # CiTool -lp -json, read defensively: the field names are matched by pattern (FriendlyName, *Enforced*), so a
    # renamed field reads as "not answered" rather than as Off. Answered only with OperationResult 0 and a policy list.
    $r = [pscustomobject]@{ Answered = $false; OnEnforced = $false; EvaluationEnforced = $false; Result = $null; Policies = @() }
    if (-not "$Json".Trim()) { return $r }
    try { $o = $Json | ConvertFrom-Json } catch { return $r }
    $res = $o.PSObject.Properties | Where-Object { $_.Name -eq 'OperationResult' } | Select-Object -First 1
    if ($res) { $r.Result = $res.Value }
    if ($res -and [int64]$res.Value -ne 0) { return $r }
    $list = $o.PSObject.Properties | Where-Object { $_.Name -match '^Polic(y|ies)$' } | Select-Object -First 1
    if (-not $list) { return $r }
    $r.Answered = $true
    foreach ($p in @($list.Value)) {
        $name = ($p.PSObject.Properties | Where-Object { $_.Name -match 'FriendlyName' } | Select-Object -First 1).Value
        $enf = ($p.PSObject.Properties | Where-Object { $_.Name -match 'Enforced' } | Select-Object -First 1).Value
        $isOn = ("$enf" -eq 'True' -or "$enf" -eq '1')
        $r.Policies += [pscustomobject]@{ Name = "$name"; Enforced = $isOn }
        if ($isOn -and "$name" -eq 'VerifiedAndReputableDesktop') { $r.OnEnforced = $true }
        if ($isOn -and "$name" -eq 'VerifiedAndReputableDesktopEvaluation') { $r.EvaluationEnforced = $true }
    }
    return $r
}

function Get-SmartAppControlFacts {
    # Reads this PC. -SkipCiTool leaves CiTool out (it needs an administrator; the user-scope run skips it).
    param([switch]$SkipCiTool)
    $reg = $null
    $k = Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -ErrorAction SilentlyContinue
    if ($k -and $k.PSObject.Properties['VerifiedAndReputablePolicyState']) { $reg = [int]$k.VerifiedAndReputablePolicyState }
    $def = ''
    try { $mp = Get-MpComputerStatus -ErrorAction Stop; if ($mp.PSObject.Properties['SmartAppControlState']) { $def = "$($mp.SmartAppControlState)" } } catch { }
    $umci = $null
    try { $umci = (Get-CimInstance -Namespace 'root\Microsoft\Windows\DeviceGuard' -ClassName Win32_DeviceGuard -ErrorAction Stop).UsermodeCodeIntegrityPolicyEnforcementStatus } catch { }
    $ci = $null; $ciRaw = ''
    $ciExe = Join-Path $env:SystemRoot 'System32\CiTool.exe'
    if (-not $SkipCiTool -and (Test-Path -LiteralPath $ciExe)) {
        $r = Invoke-Native $ciExe @('-lp', '-json') 60
        $ciRaw = $r.Out
        $ci = ConvertFrom-CiToolPolicyList $r.Out
    }
    $s = Resolve-SmartAppControlState -CiTool $ci -Registry $reg -Defender $def
    return [pscustomobject]@{
        State = $s.State; Source = $s.Source; Registry = $reg; Defender = $def; Umci = $umci
        CiToolAnswered = [bool]($ci -and $ci.Answered); CiToolResult = $(if ($ci) { $ci.Result } else { $null })
        CiToolPolicies = $(if ($ci) { @($ci.Policies | ForEach-Object { "$($_.Name)=$($_.Enforced)" }) } else { @() })
        CiToolRaw = $ciRaw
    }
}

# ------------------------------------------------------------------ remote access already on this PC
# The support consent must not say "closed" while another door is open (guided-installer hub, section 4.1, stage 2).
# What is found is named; nothing is changed or removed.
$script:RemoteTools = @(
    @{ Name = 'TeamViewer';            Services = @('TeamViewer');                 Processes = @('TeamViewer', 'TeamViewer_Service') }
    @{ Name = 'AnyDesk';               Services = @('AnyDesk');                    Processes = @('AnyDesk') }
    @{ Name = 'RustDesk';              Services = @('RustDesk');                   Processes = @('rustdesk') }
    @{ Name = 'Chrome Remote Desktop'; Services = @('chromoting');                 Processes = @('remoting_host') }
    @{ Name = 'Splashtop';             Services = @('SplashtopRemoteService');     Processes = @('SRService') }
)

function Get-RemoteAccessFacts {
    $found = @()
    foreach ($t in $script:RemoteTools) {
        $svc = @($t.Services | ForEach-Object { Get-Service -Name $_ -ErrorAction SilentlyContinue } | Where-Object { $_ })
        $proc = @($t.Processes | ForEach-Object { Get-Process -Name $_ -ErrorAction SilentlyContinue } | Where-Object { $_ })
        if ($svc.Count -or $proc.Count) {
            $running = [bool](@($svc | Where-Object { "$($_.Status)" -eq 'Running' }).Count -or $proc.Count)
            $found += [pscustomobject]@{ Name = $t.Name; Running = $running; StartType = $(if ($svc.Count) { "$($svc[0].StartType)" } else { '' }) }
        }
    }
    $rdp = $null
    $ts = Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server' -ErrorAction SilentlyContinue
    if ($ts -and $ts.PSObject.Properties['fDenyTSConnections']) { $rdp = ([int]$ts.fDenyTSConnections -eq 0) }
    $sshd = Get-Service sshd -ErrorAction SilentlyContinue
    $port22 = @()
    try {
        $port22 = @(Get-NetFirewallRule -Direction Inbound -Enabled True -Action Allow -ErrorAction Stop |
            Where-Object { @($_ | Get-NetFirewallPortFilter -ErrorAction SilentlyContinue | Where-Object { @($_.LocalPort) -contains '22' }).Count } |
            ForEach-Object { "$($_.DisplayName)" })
        $fw = 'read'
    } catch { $fw = "unreadable: $($_.Exception.Message)" }
    return [pscustomobject]@{
        Tools = $found; RdpEnabled = $rdp
        Sshd = $(if ($sshd) { "$($sshd.Status)/$($sshd.StartType)" } else { '' })
        Port22Rules = $port22; Firewall = $fw
    }
}
