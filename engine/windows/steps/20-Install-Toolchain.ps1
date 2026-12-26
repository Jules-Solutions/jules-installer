# 20-Install-Toolchain.ps1 - installs the toolchain with winget, each package only when it is missing:
#   Git, PowerShell 7, Windows Terminal, Node.js LTS, uv, Claude Code, 1Password (app and CLI), GitHub CLI, Tailscale,
#   fastfetch, oh-my-posh, glow (for jules-local's `jules view`), and the programs the client profile adds by name
#   (ExtraPackages, e.g. Obsidian).
# Two scopes (the engine protocol, lib\Common.ps1). -Scope User (the default) runs as her, not elevated: every package
# with a per-user installer goes into her profile (winget --scope user); the machine-wide ones (Node.js, Tailscale) are
# planned and named, and wait for the one admin prompt. -Scope Machine runs only in the elevated phase, with
# -TargetUserSid and -TargetProfile: it installs those machine-wide packages and nothing that belongs in her profile.
# Records every package it installed in setup-state.json of its scope; -Uninstall removes exactly those, newest first,
# and never a package that was there before; uv stays as long as the record names jules-local, which only uv takes away.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File steps\20-Install-Toolchain.ps1 [-Report json] [-Scope User|Machine -TargetUserSid <sid> -TargetProfile <dir>] [-WhatIf] [-Only git,claude] [-Skip tailscale] [-Uninstall]

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [string[]]$Only,
    [string[]]$Skip,
    [switch]$Uninstall,
    [string]$Report,
    [string]$Scope = 'User',
    [string]$TargetUserSid,
    [string]$TargetProfile
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
Set-StepContext -Step '20' -Report $Report -Scope $Scope -TargetUserSid $TargetUserSid -TargetProfile $TargetProfile
$start = $global:JulesSetupReport.Count

# The packages, with how each is detected: lib\Common.ps1 ($script:Toolchain, the one list; later steps plan with it).
# Detection, install and uninstall of one package are lib\Common.ps1's too (step 45 installs glow with them).
# A client profile can add programs by name (ExtraPackages, from $script:ToolchainExtras): Obsidian, for example. Extras
# install per user, so machine scope does not read the profile.
$Packages = $script:Toolchain
$extraUnknown = @()
if ($Client -and -not (Test-MachineScope)) {
    # A profile that cannot be read stops an install, which would leave her extra programs out without a word. -Uninstall
    # goes on: the record names what to remove, and only a program of the profile stays, which the line says.
    $cp = $null
    if (-not $Uninstall) { $cp = Read-StepClientProfile $Client }
    else { try { $cp = Import-ClientProfile $Client } catch { Add-Report 'NOTE' "$($_.Exception.Message); Programme, die nur das Kundenprofil nennt, bleiben" -Id 'kundenprofil' } }
    if ($cp) { $extra = Get-ClientExtraPackages $cp; $Packages = @($script:Toolchain) + @($extra.Packages); $extraUnknown = @($extra.Unknown) }
}

$Only = @($Only | ForEach-Object { "$_" -split ',' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })   # -File passes "git,claude" as one string
$Skip = @($Skip | ForEach-Object { "$_" -split ',' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
$chosen = $Packages | Where-Object { (-not $Only -or $Only -contains $_.Name) -and (-not $Skip -or $Skip -notcontains $_.Name) }
$selected = @($chosen | Where-Object { (Get-PackageScope $_) -eq $script:Protocol.Scope })   # this run installs these
$elsewhere = @($chosen | Where-Object { (Get-PackageScope $_) -ne $script:Protocol.Scope }) # the other scope's
$state = Get-SetupState
$installed = @(); $rec = Get-StateValue $state 'toolchainInstalled'; if ($rec) { $installed = @($rec) }
$wg = Get-WingetCommand   # in the elevated phase from its admin-only folder, never from a user's PATH

if ($Uninstall) {
    Write-Step 'Programme: entfernen, was jules-setup installiert hat'
    if (-not $installed.Count) { Add-Report 'OK' 'jules-setup hat auf diesem Computer kein Paket installiert; nichts zu entfernen' -Id 'pakete' }
    $keep = @()
    $newestFirst = @(); if ($installed.Count) { $newestFirst = $installed[($installed.Count - 1)..0] }
    foreach ($id in $newestFirst) {
        # every chosen package, either scope: a record of jules-setup v1 lists machine packages in its own
        # record, and they stay undoable from it (contracts.md section 5)
        $pkg = $chosen | Where-Object { $_.Id -eq $id } | Select-Object -First 1
        if (-not $pkg) { $keep += $id; continue }
        if (-not $PSCmdlet.ShouldProcess($id, 'winget uninstall')) { Add-Report 'PLAN' "$id deinstallieren" -Id $pkg.Name -TextKey 'engine.20.deinstallieren' -Values @{ id = $id }; $keep += $id; continue }
        if ($pkg.Name -eq 'uv' -and (Get-StateValue $state 'julesLocal')) { Add-Report 'NOTE' "$id bleibt, solange jules-local da ist (Schritt 45 -Uninstall braucht es)" -Id $pkg.Name; $keep += $id; continue }
        $r = Uninstall-ToolchainPackage $id $wg.Source
        if ($r.Code -eq 0) { Add-Report 'OK' "$id deinstalliert" -Kind 'change' -Id $pkg.Name -TextKey 'engine.20.deinstalliert' -Values @{ id = $id } } else { Add-Report 'MISS' "$id nicht deinstalliert, Code $($r.Code): $($r.Last)" -Id $pkg.Name -TextKey 'engine.20.nicht_deinstalliert' -Values @{ id = $id; code = $r.Code }; $keep += $id }
    }
    if (-not $WhatIfPreference) { Set-StateValue $state 'toolchainInstalled' @($installed | Where-Object { $keep -contains $_ }); Save-SetupState $state }
    Write-Summary 'Programme: Zusammenfassung' $start
    exit (Get-StepExitCode $start)
}

Write-Step 'Programme'
foreach ($n in $extraUnknown) { Add-Report 'MISS' "Kundenprofil nennt das Programm '$n' unter ExtraPackages; jules-setup kennt es nicht (setup\lib\Common.ps1, ToolchainExtras)" -Id $n -TextKey 'engine.20.extra_unbekannt' -Values @{ name = $n } }
if (-not $wg) { Add-Report 'MISS' 'winget fehlt: Schritt 10 ausführen (er nennt die Lösung), dann nochmals' -TextKey 'engine.20.winget_fehlt'; Write-Summary 'Programme: Zusammenfassung' $start; exit 1 }
if (Test-MachineScope) {
    if (-not (Test-IsElevated)) { Add-Report 'MISS' 'Bereich Machine ohne Administratorrechte: dieser Teil läuft nur im Administratorschritt' -TextKey 'engine.20.machine_ohne_admin'; Write-Summary 'Programme: Zusammenfassung' $start; exit 1 }
}
elseif (Test-IsElevated) { Add-Report 'NOTE' 'diese Shell hat Administratorrechte: Pakete pro Benutzer landen beim Administratorkonto; Schritt 20 in einer normalen Shell ausführen, ausser es ist Ihr eigenes Konto' -TextKey 'engine.20.user_als_admin' }

foreach ($pkg in $selected) {
    $v = @{ name = $pkg.Name; id = $pkg.Id; scope = (Get-PackageScope $pkg) }
    if (Test-ToolchainPackage $pkg) { Add-Report 'OK' "$($pkg.Name) schon installiert (bleibt, wie es ist)" -Id $pkg.Name -TextKey 'engine.20.vorhanden' -Values $v; continue }
    if (-not $PSCmdlet.ShouldProcess($pkg.Id, 'winget install')) { Add-Report 'PLAN' "$($pkg.Name) installieren ($($pkg.Id))" -Id $pkg.Name -TextKey 'engine.20.installieren' -Values $v; continue }
    Write-Host "  installiere $($pkg.Id) ..." -ForegroundColor Gray
    $undo = "winget uninstall --id $($pkg.Id) -e"
    $r = Install-ToolchainPackage $pkg $wg.Source
    if ($r.Status -eq 'ok') {
        Add-Report 'OK' "$($pkg.Name) installiert ($($pkg.Id))" -Kind 'change' -Id $pkg.Name -TextKey 'engine.20.installiert' -Values $v -Undo $undo
        if ($installed -notcontains $pkg.Id) { $installed += $pkg.Id }
        Set-StateValue $state 'toolchainInstalled' $installed; Save-SetupState $state
    }
    elseif ($r.Status -eq 'already') { Add-Report 'NOTE' "$($pkg.Name): winget meldet es als installiert, in dieser Sitzung ist es aber noch nicht zu finden (ein neues Terminal öffnen)" -Id $pkg.Name -TextKey 'engine.20.nicht_im_pfad' -Values $v }
    elseif ($r.Status -eq 'nopath') { Add-Report 'NOTE' "$($pkg.Name) installiert; in dieser Sitzung noch nicht im PATH (zum Prüfen ein neues Terminal öffnen)" -Kind 'change' -Id $pkg.Name -TextKey 'engine.20.installiert_ohne_pfad' -Values $v -Undo $undo; if ($installed -notcontains $pkg.Id) { $installed += $pkg.Id }; Set-StateValue $state 'toolchainInstalled' $installed; Save-SetupState $state }
    else { $v.code = $r.Code; Add-Report 'MISS' "$($pkg.Name) ($($pkg.Id)) nicht installiert, winget-Code $($r.Code): $($r.Tail)" -Id $pkg.Name -TextKey 'engine.20.fehlgeschlagen' -Values $v }
}

# The other scope's packages: in user scope the machine-wide ones are named (planned under -WhatIf, so the consent
# page lists them; otherwise waiting for the admin prompt); machine scope leaves her packages to her own run.
if (-not (Test-MachineScope)) {
    foreach ($pkg in $elsewhere) {
        $v = @{ name = $pkg.Name; id = $pkg.Id; scope = (Get-PackageScope $pkg) }
        if (Test-ToolchainPackage $pkg) { Add-Report 'OK' "$($pkg.Name) schon installiert (bleibt, wie es ist)" -Id $pkg.Name -TextKey 'engine.20.vorhanden' -Values $v }
        elseif ($WhatIfPreference) { Add-Report 'PLAN' "$($pkg.Name) installieren ($($pkg.Id)), mit dem einen Administratorschritt" -Id $pkg.Name -TextKey 'engine.20.installieren_admin' -Values $v }
        else { Add-Report 'SKIP' "$($pkg.Name) fehlt noch: kommt mit dem einen Administratorschritt ($($pkg.Id))" -Id $pkg.Name -TextKey 'engine.20.wartet_auf_admin' -Values $v }
    }
}

Write-Step 'Versionen'
$versionCommands = @('git', 'pwsh', 'node', 'uv', 'claude', 'op', 'gh', 'tailscale', 'fastfetch', 'oh-my-posh', 'glow')
if (Test-MachineScope) { $versionCommands = @($selected | ForEach-Object { if ($_.Cmd) { $_.Cmd } else { $_.Name } }) }
foreach ($c in $versionCommands) {
    $v = Get-ToolVersion $c
    if ($v) { Add-Report 'OK' "$c $v" -Id $c -TextKey 'engine.20.version' -Values @{ name = $c; version = "$v" } } elseif ($selected | Where-Object { $_.Cmd -eq $c -or $_.Name -eq $c }) { Add-Report 'NOTE' "$c in dieser Sitzung nicht im PATH" -Id $c -TextKey 'engine.20.nicht_im_pfad' -Values @{ name = $c } }
}
Write-Summary 'Programme: Zusammenfassung' $start
exit (Get-StepExitCode $start)
