# 10-Prepare-Windows.ps1 - the Windows settings the toolchain needs, and nothing else:
#   1. Execution policy (CurrentUser, Windows PowerShell 5.1): RemoteSigned, only when the effective policy would stop
#      the profile and launcher scripts (Restricted, AllSigned or Undefined, which means Restricted on Windows clients).
#      A group policy cannot be overridden: under AllSigned it checks that the per-machine signing certificate is in
#      place and trusted (lib\Signing.ps1; created by the runbook's signing block), under Restricted it stops (MISS).
#   2. Long paths (HKLM LongPathsEnabled=1): only as admin; git and node_modules hit the 260-character limit otherwise.
#   3. winget: sources refreshed and the source agreements accepted once, so later installs run unattended.
# Every previous value goes to setup-state.json; -Uninstall restores exactly those values.
#
# Scopes (the engine protocol, lib\Common.ps1): -Scope User (the default) does 1 and 3, as her; long paths (2) are HKLM
# and wait for the elevated phase, which runs this step with -Scope Machine and does only 2. -Uninstall reverts the
# scope's own changes; a jules-setup v1 record (both in her record) is reverted from user scope as before.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File steps\10-Prepare-Windows.ps1 [-Report json] [-Scope User|Machine -TargetUserSid <sid> -TargetProfile <dir>] [-WhatIf] [-Uninstall [-RemoveSigning]]

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [switch]$Uninstall,
    [switch]$RemoveSigning,
    [string]$Report,
    [string]$Scope = 'User',
    [string]$TargetUserSid,
    [string]$TargetProfile
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
. (Join-Path $PSScriptRoot '..\lib\Signing.ps1')
Set-StepContext -Step '10' -Report $Report -Scope $Scope -TargetUserSid $TargetUserSid -TargetProfile $TargetProfile
$machine = Test-MachineScope
# The signing certificate lives in the account that made it (CurrentUser stores, its key in that profile): only the
# user scope removes it. In machine scope this step writes no account, so -RemoveSigning is refused there.
if ($machine -and $RemoveSigning) { Add-Report 'MISS' 'Das Signatur-Zertifikat wird nur im Benutzerbereich entfernt; im Computerbereich ändert dieser Schritt kein Benutzerkonto' -Id 'signatur'; exit 1 }
$start = $global:JulesSetupReport.Count
$state = Get-SetupState
$prev = Get-StateValue $state 'prepare'
if (-not $prev) { $prev = [pscustomobject]@{} }

if ($Uninstall) {
    Write-Step 'Windows vorbereiten: zurückstellen'
    $ep = Get-StateValue $prev 'executionPolicyBefore'
    if ($machine) { }   # the execution policy is hers (HKCU): user scope reverts it
    elseif ($ep) {
        if ($PSCmdlet.ShouldProcess('CurrentUser execution policy', "restore $ep")) {
            try { Set-ExecutionPolicy -Scope CurrentUser -ExecutionPolicy $ep -Force -ErrorAction Stop; Add-Report 'OK' "Ausführungsrichtlinie CurrentUser zurückgestellt auf $ep" -Kind 'change' -Id 'skriptrichtlinie' }
            catch { Add-Report 'MISS' "Ausführungsrichtlinie nicht zurückgestellt: $($_.Exception.Message)" }
        } else { Add-Report 'PLAN' "Ausführungsrichtlinie CurrentUser zurückstellen auf $ep" -Id 'skriptrichtlinie' }
    } elseif (-not $machine) { Add-Report 'OK' 'Ausführungsrichtlinie wurde von jules-setup nicht geändert' -Id 'skriptrichtlinie' }
    $lp = Get-StateValue $prev 'longPathsBefore'
    if ($null -ne $lp) {
        if (-not (Test-IsElevated)) { Add-Report 'MISS' 'lange Pfade: das Zurückstellen braucht eine Shell mit Administratorrechten' }
        elseif ($PSCmdlet.ShouldProcess('HKLM LongPathsEnabled', "restore $lp")) {
            Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' -Name LongPathsEnabled -Value ([int]$lp) -Type DWord
            Add-Report 'OK' "lange Pfade zurückgestellt auf $lp" -Kind 'change' -Id 'langpfade'
        } else { Add-Report 'PLAN' "LongPathsEnabled zurückstellen auf $lp" -Id 'langpfade' }
    } else { Add-Report 'OK' 'lange Pfade wurden von jules-setup nicht geändert' -Id 'langpfade' }
    # The per-machine signing certificate goes last, with everything it signed (RUNBOOK, 'Wenn Skripte blockiert
    # sind'). Removing it from Root makes Windows ask once more. Only with -RemoveSigning: under AllSigned nothing of
    # ours runs afterwards, this script included.
    if ($RemoveSigning) { Remove-JulesSigningCert -Certificate (Get-JulesSigningCert) }
    elseif (Get-JulesSigningCert) { Add-Report 'NOTE' 'das Signatur-Zertifikat bleibt (mit -RemoveSigning entfernen, nachdem alle anderen Schritte zurückgenommen sind)' }
    if (-not $WhatIfPreference) { Set-StateValue $state 'prepare' $null; Save-SetupState $state }
    Write-Summary 'Windows vorbereiten: Zusammenfassung' $start
    exit (Get-StepExitCode $start)
}

# ---------------------------------------------------------------- 1. execution policy (user scope: HKCU)
if (-not $machine) {
Write-Step 'Ausführungsrichtlinie'
# Windows PowerShell 5.1's policy as a NEW terminal meets it (lib\Signing.ps1): the first defined of MachinePolicy,
# UserPolicy, CurrentUser, LocalMachine, else Restricted. The Process scope is left out on purpose: this step runs
# under -ExecutionPolicy Bypass (the runbook's Step helper) and would otherwise only ever see Bypass.
$ps51 = "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe"
function Get-Policy51 { $f = Get-ScriptPolicyFacts; return @($f.Editions | Where-Object { $_.Edition -eq '5' })[0] }
$e51 = Get-Policy51
$eff = $e51.ProfilePolicy; $cu = $e51.Scopes['CurrentUser']
if ($e51.Gpo -eq 'AllSigned') {
    # A group policy wins over -ExecutionPolicy Bypass: every script of ours must carry a trusted signature.
    $sc = Get-JulesSigningCert
    if ($sc -and (Test-JulesCertTrusted $sc)) { Add-Report 'OK' "Ausführungsrichtlinie AllSigned per Gruppenrichtlinie ($($e51.GpoScope)): unsere Skripte sind mit dem Zertifikat dieses PCs signiert ($($sc.Subject), gültig bis $($sc.NotAfter.ToString('dd.MM.yyyy')))" -Id 'skriptrichtlinie' }
    else { Add-Report 'MISS' "Ausführungsrichtlinie AllSigned per Gruppenrichtlinie ($($e51.GpoScope)) und kein vertrauenswürdiges Signatur-Zertifikat: RUNBOOK, 'Wenn Skripte blockiert sind', Fall A" }
}
elseif ($e51.Gpo -and $e51.Gpo -notin 'RemoteSigned', 'Unrestricted', 'Bypass') {
    Add-Report 'MISS' "Ausführungsrichtlinie $($e51.Gpo) ist per Gruppenrichtlinie gesetzt ($($e51.GpoScope)); kein Skript von uns läuft, signiert oder nicht: nur die IT des Unternehmens kann das ändern (RUNBOOK, 'Wenn nichts laeuft')"
}
elseif ("$eff" -in 'RemoteSigned', 'Unrestricted', 'Bypass') { Add-Report 'OK' -Id 'skriptrichtlinie' -TextKey 'engine.10.richtlinie_ok' -Values @{ effective = "$eff" } -Text "wirksame Ausführungsrichtlinie $eff für ein neues Terminal (CurrentUser $cu$(if ($e51.Gpo) { ", Gruppenrichtlinie $($e51.GpoScope)" }))" }
elseif ($PSCmdlet.ShouldProcess('CurrentUser execution policy', "set RemoteSigned (was $cu, effective $eff)")) {
    & $ps51 -NoProfile -Command 'Set-ExecutionPolicy -Scope CurrentUser -ExecutionPolicy RemoteSigned -Force' 2>&1 | Out-Null   # warns that Process overrides it: true for this process only
    $after = Get-Policy51
    if ($after.Scopes['CurrentUser'] -eq 'RemoteSigned') {
        Set-StateValue $prev 'executionPolicyBefore' "$cu"
        Add-Report 'OK' "Ausführungsrichtlinie CurrentUser auf RemoteSigned gesetzt (war $cu); ein neues Terminal trifft jetzt auf $($after.ProfilePolicy)" -Kind 'change' -Id 'skriptrichtlinie' -TextKey 'engine.10.richtlinie_gesetzt' -Values @{ before = "$cu" } -Undo "Set-ExecutionPolicy -Scope CurrentUser -ExecutionPolicy $cu"
    } else { Add-Report 'MISS' "Ausführungsrichtlinie nicht gesetzt: CurrentUser ist $($after.Scopes['CurrentUser'])" }
}
else { Add-Report 'PLAN' "Ausführungsrichtlinie CurrentUser auf RemoteSigned setzen (jetzt $cu, wirksam für ein neues Terminal: $eff)" -Id 'skriptrichtlinie' -TextKey 'engine.10.richtlinie_plan' -Values @{ before = "$cu"; effective = "$eff" } }
}

# ---------------------------------------------------------------- 2. long paths
Write-Step 'Lange Pfade'
$key = 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem'
$lp = (Get-ItemProperty $key -Name LongPathsEnabled -ErrorAction SilentlyContinue).LongPathsEnabled
if ($lp -eq 1) { Add-Report 'OK' 'lange Pfade schon eingeschaltet' -Id 'langpfade' -TextKey 'engine.10.lange_pfade_an' }
elseif (-not $machine -and $WhatIfPreference) { Add-Report 'PLAN' 'lange Pfade einschalten (HKLM LongPathsEnabled=1), mit dem einen Administratorschritt' -Id 'langpfade' -TextKey 'engine.10.lange_pfade_admin' -Values @{ scope = 'Machine' } }
elseif (-not $machine) { Add-Report 'SKIP' 'lange Pfade ausgeschaltet: kommen mit dem einen Administratorschritt' -Id 'langpfade' -TextKey 'engine.10.lange_pfade_wartet' -Values @{ scope = 'Machine' } }
elseif (-not (Test-IsElevated)) { Add-Report 'MISS' 'Bereich Machine ohne Administratorrechte: lange Pfade nicht eingeschaltet' -Id 'langpfade' -TextKey 'engine.10.machine_ohne_admin' }
elseif ($PSCmdlet.ShouldProcess($key, 'set LongPathsEnabled=1')) {
    Set-StateValue $prev 'longPathsBefore' ([int]$lp)
    Set-ItemProperty $key -Name LongPathsEnabled -Value 1 -Type DWord
    Add-Report 'OK' "lange Pfade eingeschaltet (war $([int]$lp))" -Kind 'change' -Id 'langpfade' -TextKey 'engine.10.lange_pfade_eingeschaltet' -Values @{ before = "$([int]$lp)" } -Undo "Set-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem -Name LongPathsEnabled -Value $([int]$lp) -Type DWord"
}
else { Add-Report 'PLAN' 'lange Pfade einschalten (HKLM LongPathsEnabled=1)' -Id 'langpfade' -TextKey 'engine.10.lange_pfade_plan' }

# ---------------------------------------------------------------- 3. winget (user scope)
# The refreshed sources and the accepted agreements are kept on -Uninstall: their change lines carry no undo (contracts s1).
if (-not $machine) {
Write-Step 'winget'
$wg = Get-Command winget -ErrorAction SilentlyContinue
if (-not $wg) { Add-Report 'MISS' 'winget fehlt: Microsoft Store, "App-Installer" (ms-windows-store://pdp/?ProductId=9NBLGGH4NNS1), dann nochmals ausführen' }
elseif ($PSCmdlet.ShouldProcess('winget sources', 'refresh and accept the source agreements')) {
    $r = Invoke-Native $wg.Source @('source', 'update', '--disable-interactivity') 180
    if ($r.Code -eq 0) { Add-Report 'OK' 'winget-Quellen aktualisiert' -Kind 'change' -Id 'winget-quellen' } else { Add-Report 'NOTE' "Aktualisierung der winget-Quellen mit Code $($r.Code): $(($r.Out -split "`n" | Select-Object -Last 1))" }
    $r = Invoke-Native $wg.Source @('list', '--id', 'Microsoft.WindowsTerminal', '--accept-source-agreements', '--disable-interactivity') 120
    Add-Report 'OK' 'Vereinbarungen der winget-Quellen angenommen' -Kind 'change' -Id 'winget-quellen'
}
else { Add-Report 'PLAN' 'winget-Quellen aktualisieren und ihre Vereinbarungen annehmen' -Id 'winget-quellen' -TextKey 'engine.10.winget_plan' }
}

Set-StateValue $state 'prepare' $prev
Save-SetupState $state
Write-Summary 'Windows vorbereiten: Zusammenfassung' $start
exit (Get-StepExitCode $start)
