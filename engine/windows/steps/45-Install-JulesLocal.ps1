# 45-Install-JulesLocal.ps1 - jules-local, the Jules Solutions local runtime, from the wheel the bundle carries
# (vendor\jules-local\, built by tools\New-JulesLocalVendor.ps1 from one jules-local commit; setup\lib\JulesLocal.ps1
# says where things go). Its MCP server gives Claude Code local tools (files, git, run code, terminals) and the
# platform's peers; step 50 adds it to .mcp.json.
#   1. The wheel and constraints.txt must match the manifest's sha256: a changed file is a MISS, nothing installed.
#   2. uv tool install <wheel> --constraints constraints.txt --python <manifest python>, as the current user (no admin):
#      the dependencies come from PyPI pinned to the versions of that commit's uv.lock; uv fetches the Python it
#      needs. The programs go into the profile's JulesLocalBinDir, which stays off the PATH (the package also
#      installs a `js` program, and `js` is his launcher).
#   3. Before anything starts the new version: a cache file that an earlier jules-local left in her vault is copied to the
#      place where jules-local keeps it today, and stays where it is (lib\JulesLocal.ps1, Copy-JulesLocalOldCache). A damaged
#      one is named and left alone. When a good one does not let itself be copied the step ends there and starts nothing.
#      Then the checks: `jules --version` names the manifest's version; the MCP server answers initialize and tools/list
#      over stdio, with a vault, a configuration and a cache of its own, without a key and without a platform.
#   4. The manifest goes beside the programs (jules-local.build.json): js status reads the version's origin from it and
#      marks a branch build (a commit not on jules-local's master yet).
#   5. jules-local's configuration (~/.config/devcli/config.toml): on a machine without one, the step writes his vault as
#      [local] vault_path; an existing file is left as it is.
#   6. glow, which `jules view` renders notes with: when it is missing (a PC set up from a bundle before jules-local,
#      whose step 20 had no glow), winget installs it as step 20 does (lib\Common.ps1, per user, no admin) and the
#      step records that it did.
# An install of the same commit is left as it is; another version or commit is replaced (uv tool install --force), but
# never while jules-local runs: uv would break the installed version, so the step changes nothing and says to close
# Claude Code first (lib\JulesLocal.ps1, Get-JulesLocalHolders).
# A bundle without vendor\jules-local reports SKIP and changes nothing.
# -Uninstall takes out everything of jules-local and nothing else: first its parts in the vault, the "jules-local"
# entry in .mcp.json and the entries step 50 merged into .claude\settings.json (the file comes back as it was when it
# is unchanged since; JS-MCP and every other entry stay); the configuration file only when this step wrote it and it
# is unchanged since; the copy of the old cache file after jules-local, and only while it is still that copy and the old one is there; uv tool
# uninstall jules-local, only when this step installed it and none of its programs runs, then its bin folder when empty;
# glow only when this step installed it; every folder -Channel unpacked a download into (named in the state).
# -VendorDir, -BinDir, -ToolDir, -VaultParent and -ConfigPath point the step at test folders (UV_TOOL_DIR for -ToolDir).
#
# -Channel <url> fetches the wheel set from the logged-in download instead (lib\JulesLocal.ps1, Save-JulesLocalFromChannel:
# her key from the environment variable -KeyEnv, default the profile's PlatformKeyEnv; the zip's sha256 against the
# X-Sha256 header, then each file against manifest.json as before). A per-user step: -Scope Machine changes nothing.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File steps\45-Install-JulesLocal.ps1 -Client <id or .psd1 path> [-Channel <url> [-KeyEnv <name>]] [-Report json] [-WhatIf] [-Uninstall]

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [string]$VendorDir,
    [string]$BinDir,
    [string]$ToolDir,
    [string]$VaultParent,
    [string]$ConfigPath,
    [switch]$Uninstall,
    [string]$Channel,
    [string]$KeyEnv,
    [string]$DownloadDir,
    [string]$Report,
    [string]$Scope = 'User',
    [string]$TargetUserSid,
    [string]$TargetProfile
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
. (Join-Path $PSScriptRoot '..\lib\JulesLocal.ps1')
Set-StepContext -Step '45' -Report $Report -Scope $Scope -TargetUserSid $TargetUserSid -TargetProfile $TargetProfile
$start = $global:JulesSetupReport.Count
if (Test-MachineScope) { Add-Report 'SKIP' 'jules-local wird pro Benutzer installiert: im Bereich Machine nichts zu tun' -TextKey 'engine.45.nur_benutzer'; exit 0 }
$p = Read-StepClientProfile $Client
if ($VaultParent) { $p.VaultParent = $VaultParent; $p.VaultPath = Join-Path $VaultParent $p.VaultName }
if (-not $ConfigPath) { $ConfigPath = Get-JulesLocalConfigPath }
$state = Get-SetupState
$layout = Get-JulesLocalLayout $p $VendorDir $BinDir $ToolDir

if ($Uninstall) {
    Write-Step 'jules-local: entfernen'
    # its parts in the vault first (step 50 wrote them): the entry names the programs removed below
    Remove-McpEntry 'jules-local' 'julesLocalAdded' (Join-Path $p.VaultPath '.mcp.json') $state
    Undo-JulesLocalSettings $state
    $cfgRec = Get-StateValue $state 'julesLocalConfig'
    if ($cfgRec) {
        $haveSha = Get-FileSha $cfgRec.path
        if (-not $haveSha) { Add-Report 'OK' "jules-local-Konfiguration schon weg ($($cfgRec.path))" -Id 'jules-local-konfiguration'; Set-StateValue $state 'julesLocalConfig' $null; Save-SetupState $state }
        elseif ($haveSha -ne $cfgRec.sha256) { Add-Report 'NOTE' "jules-local-Konfiguration seit der Einrichtung geändert, sie bleibt: $($cfgRec.path)" }
        elseif ($PSCmdlet.ShouldProcess($cfgRec.path, 'remove the configuration step 45 wrote')) {
            Remove-Item -LiteralPath $cfgRec.path -Force
            Add-Report 'OK' "jules-local-Konfiguration entfernt ($($cfgRec.path))" -Kind 'change' -Id 'jules-local-konfiguration'
            Set-StateValue $state 'julesLocalConfig' $null; Save-SetupState $state
        }
        else { Add-Report 'PLAN' "$($cfgRec.path) entfernen" -Id 'jules-local-konfiguration' }
    }
    $rec = Get-StateValue $state 'julesLocal'
    if (-not $rec) { Add-Report 'OK' 'jules-local wurde nicht von jules-setup installiert' -Id 'jules-local' }
    else {
        $layout = Get-JulesLocalLayout $p $VendorDir $rec.binDir $rec.toolDir
        $uv = Get-Command uv -ErrorAction SilentlyContinue
        if (-not $uv) { Add-MissingToolReport 'uv' 'jules-local entfernen (uv tool uninstall)' -Id 'jules-local' }   # what is left is jules-local, not uv
        elseif (-not $PSCmdlet.ShouldProcess('jules-local', 'uv tool uninstall jules-local')) { Add-Report 'PLAN' "jules-local entfernen: uv tool uninstall jules-local ($($layout.BinDir))" -Id 'jules-local' }
        elseif (($held = @(Get-JulesLocalHolders $layout $uv.Source)).Count) {
            # before uv, which would stop half way at a program that runs
            Add-Report 'MISS' "jules-local läuft gerade ($($held -join ', ')): nicht entfernt. Claude Code schliessen, dann nochmals." -Id 'jules-local' -TextKey 'engine.45.laeuft_noch'
        }
        else {
            $r = Invoke-WithUvToolEnv $layout { Invoke-Native $uv.Source @('tool', 'uninstall', 'jules-local') 300 }
            $gone = $r.Code -eq 0 -or $r.Out -match 'not installed'; $left = @(); $unseen = @()
            if ($gone) {
                # uv deletes the environment first, its own record of the start files with it, and the start files last. One
                # it cannot delete then stays: its next call says "not installed" and leaves it there. Without the environment
                # it starts nothing, so it goes here. What is on the disk decides, not uv's answer; what could not be looked at
                # is not gone either, and the record stays for the next try.
                $envDir = Get-JulesLocalEnvDir $uv $layout
                $envState = 'unknown'; if ($envDir) { $envState = Get-PathState $envDir } else { $envDir = 'der Ordner, in dem uv jules-local hat' }
                if ($envState -eq 'there') { $left += $envDir }
                elseif ($envState -eq 'unknown') { $unseen += $envDir }
                else { foreach ($f in @(Get-JulesLocalLaunchers $layout | Where-Object { $_.Known })) { Remove-Item -LiteralPath $f.Path -Force -ErrorAction SilentlyContinue } }
                foreach ($f in @(Get-JulesLocalLaunchers $layout)) { if ($f.Known) { $left += $f.Path } else { $unseen += $f.Path } }
            }
            if (-not $gone) { Add-Report 'MISS' "uv tool uninstall jules-local fehlgeschlagen (Code $($r.Code)): $((($r.Out -split "`r?`n") | Select-Object -Last 2) -join ' / ')" -Id 'jules-local' }
            elseif ($left.Count -or $unseen.Count) {
                $what = @(); if ($left.Count) { $what += "geblieben: $($left -join ', ')" }; if ($unseen.Count) { $what += "nicht zu prüfen: $($unseen -join ', ')" }
                Add-Report 'MISS' "jules-local nicht ganz entfernt, $($what -join '; ')" -Id 'jules-local'
            }
            else {
                if (Test-Path -LiteralPath $layout.Build) { Remove-Item -LiteralPath $layout.Build -Force }
                if ((Test-Path -LiteralPath $layout.BinDir) -and -not @(Get-ChildItem -LiteralPath $layout.BinDir -Force).Count) { Remove-Item -LiteralPath $layout.BinDir -Force }
                Add-Report 'OK' "jules-local entfernt ($($layout.BinDir))" -Kind 'change' -Id 'jules-local'
                Set-StateValue $state 'julesLocal' $null; Save-SetupState $state
            }
        }
    }
    # after jules-local, which works with this copy as long as it is there
    $cacheRec = Get-StateValue $state 'julesLocalCache'
    if ($cacheRec -and -not $WhatIfPreference -and (Get-StateValue $state 'julesLocal')) { Add-Report 'NOTE' "die Kopie des alten Speichers bleibt, solange jules-local da ist ($($cacheRec.path))" -Id 'jules-local-speicher' }
    elseif ($cacheRec) {
        $wal = Get-Item -LiteralPath "$($cacheRec.path)-wal" -Force -ErrorAction SilentlyContinue
        $done = $true
        if (-not (Test-Path -LiteralPath $cacheRec.path)) { Add-Report 'OK' "die Kopie des alten Speichers ist schon weg ($($cacheRec.path))" -Id 'jules-local-speicher' }
        elseif (($wal -and $wal.Length) -or -not (Test-Path -LiteralPath $cacheRec.old) -or (Get-FileSha $cacheRec.path) -ne $cacheRec.sha) { Add-Report 'NOTE' "jules-local hat seinen Speicher seither benutzt, er bleibt: $($cacheRec.path)" -Id 'jules-local-speicher' }
        elseif ($PSCmdlet.ShouldProcess($cacheRec.path, 'remove the copy step 45 made')) {
            Remove-Item -LiteralPath $cacheRec.path -Force
            Add-Report 'OK' "die Kopie des alten Speichers entfernt ($($cacheRec.path)); der alte ist da ($($cacheRec.old))" -Kind 'change' -Id 'jules-local-speicher'
        }
        else { Add-Report 'PLAN' "die Kopie des alten Speichers entfernen ($($cacheRec.path))" -Id 'jules-local-speicher'; $done = $false }
        if ($done -and -not $WhatIfPreference) { Set-StateValue $state 'julesLocalCache' $null; Save-SetupState $state }
    }
    $glowRec = Get-StateValue $state 'julesLocalGlow'
    if (-not $glowRec) { if (Test-Command 'glow') { Add-Report 'OK' 'glow bleibt (nicht von Schritt 45 installiert)' -Id 'glow' } }
    else {
        $wg = Get-Command winget -ErrorAction SilentlyContinue
        if (-not $wg) { Add-Report 'MISS' "winget fehlt, glow ($($glowRec.id)) nicht entfernt" }
        elseif (-not $PSCmdlet.ShouldProcess($glowRec.id, 'winget uninstall')) { Add-Report 'PLAN' "glow deinstallieren ($($glowRec.id), von Schritt 45 installiert)" -Id 'glow' }
        else {
            $r = Uninstall-ToolchainPackage $glowRec.id $wg.Source
            if ($r.Code -eq 0) { Add-Report 'OK' "glow deinstalliert ($($glowRec.id), von Schritt 45 installiert)" -Kind 'change' -Id 'glow'; Set-StateValue $state 'julesLocalGlow' $null; Save-SetupState $state }
            else { Add-Report 'MISS' "glow nicht deinstalliert, Code $($r.Code): $($r.Last)" }
        }
    }
    # the folders -Channel unpacked its downloads into, one per version: each is removed only when the state names it and
    # its name is the one Save-JulesLocalFromChannel gives (jules-local-<12 hex>), so a changed state file removes nothing
    # else. What stays keeps its record. Each folder has its own row: the newest jules-local-download, an earlier one
    # with its hex behind it.
    $dls = @(Get-JulesLocalDownloads (Get-StateValue $state 'julesLocalDownload'))
    $dlLeft = @()
    foreach ($dl in $dls) {
        $dlId = 'jules-local-download'; if ($dl -ne $dls[0]) { $dlId = ConvertTo-RowId "jules-local-download-$((Split-Path $dl -Leaf) -replace '^jules-local-', '')" }
        if ((Split-Path $dl -Leaf) -notmatch '\Ajules-local-[0-9a-f]{12}\z') { Add-Report 'NOTE' "der Download-Ordner im Zustand sieht anders aus als der, den -Channel anlegt; bleibt: $dl" -Id $dlId; $dlLeft += $dl }
        elseif (-not (Test-Path -LiteralPath $dl)) { Add-Report 'OK' "jules-local-Download schon weg ($dl)" -Id $dlId }
        elseif (-not $PSCmdlet.ShouldProcess($dl, 'remove the download step 45 unpacked')) { Add-Report 'PLAN' "jules-local-Download entfernen ($dl)" -Id $dlId; $dlLeft += $dl }
        else {
            Remove-Item -LiteralPath $dl -Recurse -Force -ErrorAction SilentlyContinue
            if (Test-Path -LiteralPath $dl) { Add-Report 'NOTE' "jules-local-Download nicht ganz entfernt: $dl" -Id $dlId; $dlLeft += $dl }
            else { Add-Report 'OK' "jules-local-Download entfernt ($dl)" -Kind 'change' -Id $dlId }
        }
    }
    if ($dls.Count) {
        $dlRec = $null; if ($dlLeft.Count) { $dlRec = [pscustomobject]@{ path = $dlLeft[0]; earlier = @($dlLeft | Select-Object -Skip 1) } }
        Set-StateValue $state 'julesLocalDownload' $dlRec; Save-SetupState $state
    }
    Write-Summary 'jules-local: Zusammenfassung' $start
    exit (Get-StepExitCode $start)
}

Write-Step 'jules-local (lokale Laufzeit, MCP-Server)'
# a cache file an earlier jules-local left in her vault, also in the one her configuration names
$cfgFiles = $ConfigPath; if (-not $PSBoundParameters.ContainsKey('ConfigPath')) { $cfgFiles = Get-JulesLocalConfigFiles }
$oldCache = Find-JulesLocalOldCache @($p.VaultPath, (Get-JulesLocalConfigVault $cfgFiles))
$planOldCache = {
    if ($oldCache -and -not (Test-Path -LiteralPath (Join-Path $env:LOCALAPPDATA 'jules\cache\jules-local.sqlite'))) { Add-Report 'PLAN' "alten Speicher von jules-local kopieren, der alte bleibt, wie er ist ($oldCache)" -Id 'jules-local-speicher' }
}
if ($Channel) {
    # the logged-in download: fetched, its sha256 checked, unpacked; the files are then checked as a bundle's are
    if (-not $KeyEnv) { $KeyEnv = "$($p.PlatformKeyEnv)"; if (-not $KeyEnv) { $KeyEnv = 'JULES_API_KEY' } }
    if (-not $DownloadDir) { $DownloadDir = Join-Path $env:LOCALAPPDATA 'JulesSolutions\installer\download' }
    if ($WhatIfPreference) {
        Add-Report 'PLAN' "jules-local laden ($Channel, sha256 geprüft) und mit uv tool install pro Benutzer installieren: die Programme nach $($layout.BinDir) (nicht im PATH)" -Id 'jules-local' -TextKey 'engine.45.laden_und_installieren' -Values @{ channel = $Channel; bin = $layout.BinDir }
        Add-Report 'PLAN' "den Download in einen eigenen Ordner unter $DownloadDir entpacken (-Uninstall entfernt ihn)" -Id 'jules-local-download'
        . $planOldCache
        if (-not (Test-Path -LiteralPath $ConfigPath)) { Add-Report 'PLAN' "jules-local-Konfiguration schreiben: $ConfigPath ([local] vault_path = $($p.VaultPath))" -Id 'jules-local-konfiguration' }
        $gpw = Get-ToolchainPackage 'glow'
        if (-not (Test-ToolchainPackage $gpw)) { Add-Report 'PLAN' "glow installieren ($($gpw.Id), für jules view)" -Id 'glow' }
        Write-Summary 'jules-local: Zusammenfassung' $start; exit (Get-StepExitCode $start)
    }
    try {
        $fetched = Save-JulesLocalFromChannel -Url $Channel -KeyEnv $KeyEnv -Dest $DownloadDir
        # -Uninstall removes it, and the folders of earlier versions with it, so the record keeps naming those
        $earlier = @(Get-JulesLocalDownloads (Get-StateValue $state 'julesLocalDownload') | Where-Object { $_ -ne $fetched })
        Set-StateValue $state 'julesLocalDownload' ([pscustomobject]@{ path = $fetched; earlier = $earlier }); Save-SetupState $state
        Add-Report 'OK' "jules-local geladen, sha256 stimmt: $fetched" -Kind 'change' -Id 'jules-local-download' -TextKey 'engine.45.geladen' -Values @{ dir = $fetched } -Undo '45-Install-JulesLocal.ps1 -Uninstall'
        $layout = Get-JulesLocalLayout $p $fetched $BinDir $ToolDir
    } catch { Add-Report 'MISS' "$($_.Exception.Message)" -Id 'jules-local' -TextKey 'engine.45.laden_fehlgeschlagen' -Values @{ channel = $Channel }; Write-Summary 'jules-local: Zusammenfassung' $start; exit 1 }
}
$m = $null
try { $m = Read-JulesLocalManifest $layout.Manifest } catch { Add-Report 'MISS' "$($_.Exception.Message)" }
if (-not $m -and (Get-StepExitCode $start) -eq 0) { Add-Report 'SKIP' "dieses Paket enthält kein jules-local ($($layout.VendorDir) fehlt); nichts installiert" }
if (-not $m) { Write-Summary 'jules-local: Zusammenfassung' $start; exit (Get-StepExitCode $start) }

$wheel = Join-Path $layout.VendorDir $m.wheel
$constraints = Join-Path $layout.VendorDir $m.constraints
$okFiles = $true
foreach ($f in @(@($wheel, $m.wheelSha256), @($constraints, $m.constraintsSha256))) {
    $have = Get-FileSha $f[0]
    if (-not $have) { Add-Report 'MISS' "fehlt im Paket: $($f[0])"; $okFiles = $false }
    elseif ($have -ne "$($f[1])".ToLowerInvariant()) { Add-Report 'MISS' "sha256 weicht vom Manifest ab, nichts installiert: $($f[0]) ($have, Manifest $($f[1]))"; $okFiles = $false }
}
if (-not $okFiles) { Write-Summary 'jules-local: Zusammenfassung' $start; exit 1 }
Add-Report 'OK' "Paket: jules-local $($m.version) aus Commit $("$($m.commit)".Substring(0, [Math]::Min(12, "$($m.commit)".Length))), Paketdatei und Versionsliste stimmen mit dem Manifest überein" -Id 'jules-local' -TextKey 'engine.45.paket_ok' -Values @{ version = "$($m.version)"; commit = "$($m.commit)" }

$rec = Get-StateValue $state 'julesLocal'
$have = Get-JulesLocalVersion $layout.Jules
$same = $have -and $have -eq $m.version -and $rec -and $rec.commit -eq $m.commit -and $rec.binDir -eq $layout.BinDir
$uv = Get-Command uv -ErrorAction SilentlyContinue
if ($same) { Add-Report 'OK' "jules-local $have schon aus diesem Commit installiert ($($layout.BinDir))" -Id 'jules-local' -TextKey 'engine.45.schon_installiert' -Values @{ version = "$have"; bin = $layout.BinDir } }
elseif (-not $uv) { Add-MissingToolReport 'uv' 'jules-local installieren (uv tool install)' }
elseif (-not $PSCmdlet.ShouldProcess($layout.BinDir, "uv tool install jules-local $($m.version) (Python $($m.python), pinned dependencies)")) {
    Add-Report 'PLAN' "uv tool install $($m.wheel) --constraints $($m.constraints) --python $($m.python): die Programme nach $($layout.BinDir) (nicht im PATH)" -Id 'jules-local' -TextKey 'engine.45.installieren' -Values @{ version = "$($m.version)"; bin = $layout.BinDir }
}
elseif (($held = @(Get-JulesLocalHolders $layout $uv.Source)).Count) {
    # before uv and before the state file: nothing has changed, and the installed version keeps working
    Add-Report 'MISS' "jules-local läuft gerade ($($held -join ', ')): nichts geändert. Claude Code schliessen und die Einrichtung nochmals starten." -Id 'jules-local' -TextKey 'engine.45.laeuft_noch'
}
else {
    New-Item -ItemType Directory -Force -Path $layout.BinDir | Out-Null
    $args2 = @('tool', 'install', $wheel, '--constraints', $constraints, '--python', "$($m.python)", '--force')
    if ($have) { $args2 += '--reinstall' }   # another version or commit: replace the environment, not only the programs
    Set-StateValue $state 'julesLocal' ([pscustomobject]@{ version = $m.version; commit = $m.commit; binDir = $layout.BinDir; toolDir = $layout.ToolDir; installed = $null })
    Save-SetupState $state   # recorded first, so -Uninstall finds a half install
    $r = Invoke-WithUvToolEnv $layout { Invoke-Native $uv.Source $args2 900 }
    $got = Get-JulesLocalVersion $layout.Jules
    if ($r.Code -ne 0 -or $got -ne $m.version) {
        $tail = (($r.Out -split "`r?`n") | Where-Object { $_.Trim() } | Select-Object -Last 3) -join ' / '
        # started while uv worked: the same cause, the same way out
        $late = @(Get-JulesLocalHolders $layout $uv.Source)
        if ($late.Count) { Add-Report 'MISS' "uv tool install jules-local fehlgeschlagen (Code $($r.Code), installiert '$got'), jules-local läuft gerade ($($late -join ', ')): Claude Code schliessen und die Einrichtung nochmals starten. $tail" -Id 'jules-local' -TextKey 'engine.45.laeuft_noch' }
        else { Add-Report 'MISS' "uv tool install jules-local fehlgeschlagen (Code $($r.Code), installiert '$got'): $tail" }
    }
    else {
        $rec = Get-StateValue $state 'julesLocal'; $rec.installed = $script:Today; Save-SetupState $state
        Add-Report 'OK' "jules-local $got installiert ($($layout.BinDir), nicht im PATH: sein Programm 'js' würde den Launcher verdecken)" -Kind 'change' -Id 'jules-local' -TextKey 'engine.45.installiert' -Values @{ version = "$got"; bin = $layout.BinDir } -Undo 'uv tool uninstall jules-local'
    }
}

if ($oldCache -and (Get-StepExitCode $start) -eq 0) {
    if ($WhatIfPreference) { . $planOldCache }
    else {
        # before the first start of the new version
        $envDir = ''; if ($uv) { $envDir = Get-JulesLocalEnvDir $uv $layout }
        if (-not $envDir) { $envDir = Join-Path $(if ($layout.ToolDir) { $layout.ToolDir } else { Join-Path $env:APPDATA 'uv\tools' }) 'jules-local' }
        $c = Copy-JulesLocalOldCache -Python (Join-Path $envDir 'Scripts\python.exe') -Old $oldCache -ConfigDir $(if ($PSBoundParameters.ContainsKey('ConfigPath')) { Split-Path $ConfigPath })
        if ($c.State -eq 'copied') {
            Set-StateValue $state 'julesLocalCache' ([pscustomobject]@{ path = $c.New; sha = (Get-FileSha $c.New); old = $oldCache }); Save-SetupState $state
            Add-Report 'OK' "alter Speicher von jules-local kopiert: $($c.New). Der alte bleibt, wie er ist ($oldCache)" -Kind 'change' -Id 'jules-local-speicher' -TextKey 'engine.45.speicher_kopiert' -Undo '45-Install-JulesLocal.ps1 -Uninstall'
            $jl = Join-Path $layout.BinDir 'jules.exe'   # it is not in the PATH
            if ($c.Waiting) { Add-Report 'NOTE' "noch nicht gesendet, aus der Zeit vor der Kopie: $($c.Waiting). Davon geht nichts von selbst hinaus. In PowerShell zeigt es «& `"$jl`" cache queue dead», und «& `"$jl`" cache queue revive <Nummer>» gibt einen Eintrag frei" -Id 'jules-local-speicher-wartend' -TextKey 'engine.45.speicher_wartend' -Values @{ anzahl = "$($c.Waiting)" } }
        }
        elseif ($c.State -eq 'damaged') { Add-Report 'NOTE' "der alte Speicher von jules-local ist beschädigt: er bleibt, wie er ist, und jules-local fängt leer an ($($oldCache): $($c.Error))" -Id 'jules-local-speicher' -TextKey 'engine.45.speicher_beschaedigt' }
        elseif ($c.State -ne 'there') { Add-Report 'MISS' "der alte Speicher von jules-local liess sich nicht kopieren, er ist unverändert: $oldCache ($($c.Error)). Das neue jules-local ist installiert und noch nie gestartet. Claude Code bis dahin geschlossen lassen und «jules» nicht starten; Jules fragen, dann die Einrichtung nochmals starten" -Id 'jules-local-speicher' -TextKey 'engine.45.speicher_nicht_kopiert' }
    }
}

# -WhatIf: the configuration file is planned where the real run would write it
if ($WhatIfPreference -and (Get-StepExitCode $start) -eq 0 -and -not (Test-Path -LiteralPath $ConfigPath)) { Add-Report 'PLAN' "jules-local-Konfiguration schreiben: $ConfigPath ([local] vault_path = $($p.VaultPath))" -Id 'jules-local-konfiguration' }
if (-not $WhatIfPreference -and (Get-StepExitCode $start) -eq 0) {
    Copy-Item -LiteralPath $layout.Manifest -Destination $layout.Build -Force
    $cfgRec = Get-StateValue $state 'julesLocalConfig'
    if ($cfgRec -and $cfgRec.path -eq $ConfigPath -and (Get-FileSha $cfgRec.path) -eq $cfgRec.sha256) { Add-Report 'OK' "jules-local-Konfiguration vorhanden ($($cfgRec.path), Arbeitsraum $($p.VaultPath))" -Id 'jules-local-konfiguration' }
    elseif (Test-Path -LiteralPath $ConfigPath) {
        if ((Read-Utf8 $ConfigPath) -match '(?m)^\s*vault_path\s*=') { Add-Report 'OK' "jules-local-Konfiguration hat schon einen eigenen vault_path, sie bleibt, wie sie ist ($ConfigPath)" -Id 'jules-local-konfiguration' }
        else { Add-Report 'NOTE' "jules-local-Konfiguration ohne vault_path, sie bleibt, wie sie ist: die jules-Befehle brauchen [local] vault_path = $($p.VaultPath) in $ConfigPath" }
    }
    else {
        New-Item -ItemType Directory -Force -Path (Split-Path $ConfigPath -Parent) | Out-Null
        Write-TextFile $ConfigPath (Get-JulesLocalConfigText $p.VaultPath) (New-Object Text.UTF8Encoding($false))
        Set-StateValue $state 'julesLocalConfig' ([pscustomobject]@{ path = $ConfigPath; sha256 = (Get-FileSha $ConfigPath) }); Save-SetupState $state
        Add-Report 'OK' "jules-local-Konfiguration geschrieben: $ConfigPath ([local] vault_path = $($p.VaultPath))" -Kind 'change' -Id 'jules-local-konfiguration' -Undo '45-Install-JulesLocal.ps1 -Uninstall'
    }
    if ($m.PSObject.Properties['branchBuild'] -and $m.branchBuild) {
        Add-Report 'NOTE' "Zweig-Build: jules-local $($m.version) aus $($m.ref) ($("$($m.commit)".Substring(0, 12))), noch nicht im Hauptzweig von jules-local; js status zeigt es an"
    }
    Write-Step 'jules-local: MCP-Server prüfen'
    $t = Test-JulesLocalMcp $layout.McpExe
    if ($t.Ok) { Add-Report 'OK' "MCP-Server antwortet: $($t.Server) $($t.Version), $($t.Tools.Count) Werkzeuge ($($t.Tools -join ', '))" -Id 'jules-local-mcp' -TextKey 'engine.45.mcp_antwortet' -Values @{ server = "$($t.Server)"; version = "$($t.Version)"; tools = "$($t.Tools.Count)" } }
    else { Add-Report 'MISS' "MCP-Server-Prüfung fehlgeschlagen: $($t.Error)" -Id 'jules-local-mcp' -TextKey 'engine.45.mcp_fehlgeschlagen' -Values @{ error = "$($t.Error)" } }
}

# glow: `jules view` renders notes with it. Step 20 installs it; a PC set up from a bundle before jules-local has
# none, so this step installs it the same way and records that it did (its -Uninstall removes only that).
Write-Step 'glow (für jules view)'
$gp = Get-ToolchainPackage 'glow'
if (Test-ToolchainPackage $gp) { Add-Report 'OK' 'glow vorhanden (jules view zeigt Notizen damit)' -Id 'glow' }
elseif (-not $PSCmdlet.ShouldProcess($gp.Id, 'winget install')) { Add-Report 'PLAN' "glow installieren ($($gp.Id), für jules view)" -Id 'glow' }
else {
    $wg = Get-Command winget -ErrorAction SilentlyContinue
    if (-not $wg) { Add-Report 'MISS' 'winget fehlt, also kein glow: jules view zeigt Notizen erst danach (Schritt 10 nennt die Lösung für winget)' }
    else {
        Write-Host "  installiere $($gp.Id) ..." -ForegroundColor Gray
        $g = Install-ToolchainPackage $gp $wg.Source
        if ($g.Status -in 'ok', 'nopath') {
            Set-StateValue $state 'julesLocalGlow' ([pscustomobject]@{ id = $gp.Id; installed = $script:Today }); Save-SetupState $state
            if ($g.Status -eq 'ok') { Add-Report 'OK' "glow installiert ($($gp.Id), für jules view)" -Kind 'change' -Id 'glow' -Undo '45-Install-JulesLocal.ps1 -Uninstall' }
            else { Add-Report 'NOTE' 'glow installiert; in dieser Sitzung noch nicht im PATH (zum Prüfen ein neues Terminal öffnen)' -Kind 'change' -Id 'glow' -Undo '45-Install-JulesLocal.ps1 -Uninstall' }
        }
        elseif ($g.Status -eq 'already') { Add-Report 'NOTE' 'glow: winget meldet es als installiert, in dieser Sitzung ist es aber noch nicht zu finden (ein neues Terminal öffnen)' }
        else { Add-Report 'MISS' "glow ($($gp.Id)) nicht installiert, winget-Code $($g.Code): $($g.Tail)" }
    }
}
Write-Summary 'jules-local: Zusammenfassung' $start
exit (Get-StepExitCode $start)
