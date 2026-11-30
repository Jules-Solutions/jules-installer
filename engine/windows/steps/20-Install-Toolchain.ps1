# 20-Install-Toolchain.ps1 - installs the toolchain with winget, each package only when it is missing:
#   Git, PowerShell 7, Windows Terminal, Node.js LTS, uv, Claude Code, 1Password (app and CLI), GitHub CLI, Tailscale,
#   fastfetch, oh-my-posh, glow (for jules-local's `jules view`), and the programs the client profile adds by name
#   (ExtraPackages, e.g. Obsidian).
# Run it NOT elevated: per-user packages then land in his profile; machine-wide ones (Git, Node, GitHub CLI, Tailscale)
# raise a UAC prompt each. Over TeamViewer the UAC prompt can show as a black screen: the client clicks "Ja" on their side.
# Records every package it installed in setup-state.json; -Uninstall removes exactly those, newest first, and never a
# package that was there before.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File setup\steps\20-Install-Toolchain.ps1 [-WhatIf] [-Only git,claude] [-Skip tailscale] [-Uninstall]

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [string[]]$Only,
    [string[]]$Skip,
    [switch]$Uninstall
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
$start = $global:JulesSetupReport.Count

# The packages, with how each is detected: lib\Common.ps1 ($script:Toolchain, the one list; later steps plan with it).
# Detection, install and uninstall of one package are lib\Common.ps1's too (step 45 installs glow with them).
# A client profile can add programs by name (ExtraPackages, from $script:ToolchainExtras): Obsidian, for example.
$Packages = $script:Toolchain
$extraUnknown = @()
try { $extra = Get-ClientExtraPackages (Import-ClientProfile $Client); $Packages = @($script:Toolchain) + @($extra.Packages); $extraUnknown = @($extra.Unknown) } catch { }

$Only = @($Only | ForEach-Object { "$_" -split ',' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })   # -File passes "git,claude" as one string
$Skip = @($Skip | ForEach-Object { "$_" -split ',' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
$selected = $Packages | Where-Object { (-not $Only -or $Only -contains $_.Name) -and (-not $Skip -or $Skip -notcontains $_.Name) }
$state = Get-SetupState
$installed = @(); $rec = Get-StateValue $state 'toolchainInstalled'; if ($rec) { $installed = @($rec) }
$wg = Get-Command winget -ErrorAction SilentlyContinue

if ($Uninstall) {
    Write-Step 'Programme: entfernen, was jules-setup installiert hat'
    if (-not $installed.Count) { Add-Report 'OK' 'jules-setup hat auf diesem Computer kein Paket installiert; nichts zu entfernen' }
    $keep = @()
    $newestFirst = @(); if ($installed.Count) { $newestFirst = $installed[($installed.Count - 1)..0] }
    foreach ($id in $newestFirst) {
        if (-not ($selected | Where-Object { $_.Id -eq $id })) { $keep += $id; continue }
        if (-not $PSCmdlet.ShouldProcess($id, 'winget uninstall')) { Add-Report 'PLAN' "$id deinstallieren"; $keep += $id; continue }
        $r = Uninstall-ToolchainPackage $id $wg.Source
        if ($r.Code -eq 0) { Add-Report 'OK' "$id deinstalliert" } else { Add-Report 'MISS' "$id nicht deinstalliert, Code $($r.Code): $($r.Last)"; $keep += $id }
    }
    if (-not $WhatIfPreference) { Set-StateValue $state 'toolchainInstalled' @($installed | Where-Object { $keep -contains $_ }); Save-SetupState $state }
    Write-Summary 'Programme: Zusammenfassung' $start
    exit (Get-StepExitCode $start)
}

Write-Step 'Programme'
foreach ($n in $extraUnknown) { Add-Report 'MISS' "Kundenprofil nennt das Programm '$n' unter ExtraPackages; jules-setup kennt es nicht (setup\lib\Common.ps1, ToolchainExtras)" }
if (-not $wg) { Add-Report 'MISS' 'winget fehlt: Schritt 10 ausführen (er nennt die Lösung), dann nochmals'; Write-Summary 'Programme: Zusammenfassung' $start; exit 1 }
if (Test-IsElevated) { Add-Report 'NOTE' 'diese Shell hat Administratorrechte: Pakete pro Benutzer landen beim Administratorkonto; Schritt 20 in einer normalen Shell ausführen, ausser es ist Ihr eigenes Konto' }

foreach ($pkg in $selected) {
    if (Test-ToolchainPackage $pkg) { Add-Report 'OK' "$($pkg.Name) schon installiert (bleibt, wie es ist)"; continue }
    if (-not $PSCmdlet.ShouldProcess($pkg.Id, 'winget install')) { Add-Report 'PLAN' "$($pkg.Name) installieren ($($pkg.Id))"; continue }
    Write-Host "  installiere $($pkg.Id) ..." -ForegroundColor Gray
    $r = Install-ToolchainPackage $pkg $wg.Source
    if ($r.Status -eq 'ok') {
        Add-Report 'OK' "$($pkg.Name) installiert ($($pkg.Id))"
        if ($installed -notcontains $pkg.Id) { $installed += $pkg.Id }
        Set-StateValue $state 'toolchainInstalled' $installed; Save-SetupState $state
    }
    elseif ($r.Status -eq 'already') { Add-Report 'NOTE' "$($pkg.Name): winget meldet es als installiert, in dieser Sitzung ist es aber noch nicht zu finden (ein neues Terminal öffnen)" }
    elseif ($r.Status -eq 'nopath') { Add-Report 'NOTE' "$($pkg.Name) installiert; in dieser Sitzung noch nicht im PATH (zum Prüfen ein neues Terminal öffnen)"; if ($installed -notcontains $pkg.Id) { $installed += $pkg.Id }; Set-StateValue $state 'toolchainInstalled' $installed; Save-SetupState $state }
    else { Add-Report 'MISS' "$($pkg.Name) ($($pkg.Id)) nicht installiert, winget-Code $($r.Code): $($r.Tail)" }
}

Write-Step 'Versionen'
foreach ($c in 'git', 'pwsh', 'node', 'uv', 'claude', 'op', 'gh', 'tailscale', 'fastfetch', 'oh-my-posh', 'glow') {
    $v = Get-ToolVersion $c
    if ($v) { Add-Report 'OK' "$c $v" } elseif ($selected | Where-Object { $_.Cmd -eq $c -or $_.Name -eq $c }) { Add-Report 'NOTE' "$c in dieser Sitzung nicht im PATH" }
}
Write-Summary 'Programme: Zusammenfassung' $start
exit (Get-StepExitCode $start)
