# Common.ps1 - shared helpers for the jules-setup steps. Dot-source it at the top of a step script:
#     . (Join-Path $PSScriptRoot '..\lib\Common.ps1')
# Runs in Windows PowerShell 5.1 and PowerShell 7. UTF-8 with BOM: his report lines carry umlauts, and 5.1 reads a
# file without BOM as ANSI. Every text he reads is German, Sie form, Swiss spelling (ss); Test-Sandbox checks it.
#
# Conventions every step keeps:
#   - [CmdletBinding(SupportsShouldProcess)]: -WhatIf prints every change and makes none. Helpers here that change
#     anything are advanced functions with SupportsShouldProcess, so they inherit -WhatIf from the calling step.
#   - Idempotent: a second run changes nothing that is already in place and reports OK.
#   - Never destructive on the client's own files: an existing file is backed up before an edit, never replaced
#     wholesale; a file we did not create is never deleted. -Uninstall reverts only what setup-state.json says we did.
#   - Report lines: OK (in place), NOTE (worth knowing, not a failure), MISS (a failure; the step exits 1),
#     SKIP (not applicable here), PLAN (what -WhatIf would do). He reads them as OK, HINWEIS, FEHLT, INFO and PLAN.

# Windows PowerShell 5.1 started from a shell that carries PowerShell 7's module folders (Git Bash, some terminals)
# resolves Microsoft.PowerShell.Utility wrongly: Import-PowerShellDataFile is then missing (seen on 27 Nov; another
# terminal kit saw the same on 26 Nov). Reset the module path to 5.1's own before the first cmdlet runs. .NET only up to here.
# In the elevated phase (the program sets JULES_ENGINE_MACHINE) the user's Documents stays off the path: a step that
# runs as an administrator loads modules only from folders an administrator alone can write to.
if ($PSVersionTable.PSVersion.Major -lt 6) {
    $__mods = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')
    if ($env:JULES_ENGINE_MACHINE -ne '1') { $__mods = [IO.Path]::Combine([Environment]::GetFolderPath('MyDocuments'), 'WindowsPowerShell\Modules') + ';' + $__mods }
    $env:PSModulePath = $__mods
    Remove-Variable __mods -WhatIf:$false
}
$ErrorActionPreference = 'Continue'
$ProgressPreference    = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor 3072   # TLS 1.2

$script:SetupRoot  = Split-Path $PSScriptRoot -Parent                                       # the engine folder (this file: lib)
$script:BundleRoot = Split-Path $script:SetupRoot -Parent                                   # the folder above it
# The library's one home is the installer's engine (guided-installer contracts.md section 2): a profile step of
# jules-setup gets -EngineLib <engine lib> and dot-sources this file from there. Its templates, themes and clients\
# live in its own profile bundle, so it names that folder first:
#     $JulesProfileBundleRoot = Split-Path (Split-Path $PSScriptRoot -Parent) -Parent
#     . (Join-Path $EngineLib 'Common.ps1')
# Unset (the engine's own steps, every step before t40), the folders are found from this file's place, as before.
if ($JulesProfileBundleRoot) { $script:BundleRoot = "$JulesProfileBundleRoot" }
$script:Today      = Get-Date -Format 'yyyy-MM-dd'

if (-not (Get-Variable -Name JulesSetupReport -Scope Global -ErrorAction SilentlyContinue)) {
    $global:JulesSetupReport = New-Object System.Collections.Generic.List[string]
}

function Write-Step([string]$Text) { Write-Host "`n==== $Text ====" -ForegroundColor DarkYellow }

# The steps report with the codes OK, NOTE, MISS, PLAN and SKIP; he reads the German labels, the same words the
# launcher prints (Say: OK, HINWEIS, FEHLT, INFO). PLAN is what -WhatIf would do; SKIP is a switch that left a part out.
$script:ReportLabel = @{ OK = 'OK'; NOTE = 'HINWEIS'; MISS = 'FEHLT'; PLAN = 'PLAN'; SKIP = 'INFO' }

function Get-ReportLabel([string]$Status) {
    if ($script:ReportLabel.ContainsKey($Status)) { return $script:ReportLabel[$Status] }
    return $Status
}

# ------------------------------------------------------------------ the engine protocol (guided-installer contracts.md s1)
# The guided program runs each step as
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File <step>.ps1 -Report json -Scope User|Machine [-WhatIf] ...
# With -Report json every report line is also written to stdout as one machine line, beside the labelled line:
#   ##JS {"v":1,"step":"20","kind":"change","id":"git","text_key":"engine.20.installiert","args":{...},"undo":"...",
#         "label":"OK","text":"..."}
# kind: change (something was changed; undo says how to revert it; a change she keeps, and every line of an -Uninstall
# run, carries none; what -Uninstall removes or restores is a change too), check (found in place), plan (what -WhatIf
# would change), note, miss (a failure: the step exits 1). text_key points into the program's catalog (du and Sie); text is
# the step's own German line, for the log and for a key the catalog does not have yet. The line is ASCII: anything
# beyond is escaped (\uXXXX), so no console code page can mangle it. Exit codes stay: 0 done, 1 failed.
# Scope: a step run with -Scope Machine (only from the elevated phase) never writes HKCU or the user's profile; it
# gets -TargetUserSid and -TargetProfile instead. -Scope User is the default and how the steps ran in jules-setup.
$script:Protocol = @{ Step = ''; Json = $false; Scope = 'User'; TargetUserSid = ''; TargetProfile = '' }
$script:ReportKind = @{ OK = 'check'; NOTE = 'note'; MISS = 'miss'; PLAN = 'plan'; SKIP = 'note' }
$script:ProtocolKinds = @('change', 'check', 'plan', 'note', 'miss')
# The profile bundle's interim shim (jules-setup setup/profile/Protocol.ps1, contracts.md r4.2) stays silent once the
# engine's library emits the lines itself, which it does; t42 removes the shim.
$script:EngineEmitsJs = $true

function Set-StepContext {
    # Each step calls it right after dot-sourcing this file: its id ('00', '20'), its -Report and -Scope values, and in
    # machine scope the user it works for. A machine-scope run without a valid user SID or an existing profile folder
    # stops here (exit 1) before anything else runs.
    param([string]$Step, [string]$Report, [string]$Scope = 'User', [string]$TargetUserSid, [string]$TargetProfile)
    $script:Protocol.Step = $Step
    $script:Protocol.Json = ($Report -eq 'json')
    $script:Protocol.Scope = $(if ($Scope) { $Scope } else { 'User' })
    $script:Protocol.TargetUserSid = "$TargetUserSid"
    $script:Protocol.TargetProfile = "$TargetProfile"
    if ($Report -and $Report -ne 'json') { Add-Report 'MISS' "unbekanntes Berichtsformat: -Report $Report (nur json)"; exit 1 }
    if ($script:Protocol.Scope -notin @('User', 'Machine')) { Add-Report 'MISS' "unbekannter Bereich: -Scope $Scope (zulässig sind der Benutzer- und der Computerbereich)"; exit 1 }
    if ($script:Protocol.Scope -eq 'Machine') {
        if (-not (Test-TargetUserSid $TargetUserSid)) { Add-Report 'MISS' "Bereich Machine ohne gültige Benutzerkennung: -TargetUserSid '$TargetUserSid'"; exit 1 }
        if (-not $TargetProfile -or -not (Test-Path -LiteralPath $TargetProfile -PathType Container)) { Add-Report 'MISS' "Bereich Machine ohne Benutzerordner: -TargetProfile '$TargetProfile'"; exit 1 }
    }
}

function Test-TargetUserSid([string]$Sid) {
    # A local, Microsoft or AD account (S-1-5-21-...) or an Entra ID account (S-1-12-1-...); nothing else.
    return [bool]("$Sid" -match '^S-1-(5-21|12-1)(-\d{1,10}){3,7}$')
}

function Test-MachineScope { return ($script:Protocol.Scope -eq 'Machine') }

function ConvertTo-AsciiJson($Value) {
    # Compressed JSON with every character beyond ASCII escaped, the same in 5.1 and 7.
    $json = ConvertTo-Json -InputObject $Value -Compress -Depth 6
    $sb = New-Object System.Text.StringBuilder
    foreach ($ch in $json.ToCharArray()) { if ([int]$ch -gt 126) { [void]$sb.AppendFormat('\u{0:x4}', [int]$ch) } else { [void]$sb.Append($ch) } }
    return $sb.ToString()
}

function Get-ReportKind([string]$Status, [string]$Kind) {
    # A line's protocol kind: the one given (-Kind change), else the one its status maps to.
    if ($Kind) { return $Kind }
    if ($script:ReportKind.ContainsKey($Status)) { return $script:ReportKind[$Status] }
    return 'note'
}

function ConvertTo-RowId([string]$Text) {
    # A row id from a name: lower case, letters and digits, '-' between ('JS-MCP' gives 'js-mcp').
    return (("$Text".ToLowerInvariant() -replace '[^a-z0-9]+', '-').Trim('-'))
}

# Each report line's kind and row, by its index in $global:JulesSetupReport: a step asks what it has changed or
# planned so far (Get-ReportRows), for example step 50 before it plans the commit of the files it writes.
$script:ReportRows = New-Object System.Collections.Generic.List[object]

function Get-ReportRows([int]$Since = 0) { return @($script:ReportRows | Where-Object { $_.Index -ge $Since }) }

function Write-ProtocolLine {
    param([string]$Status, [string]$Text, [string]$Kind, [string]$Id, [string]$TextKey, [hashtable]$Values, [string]$Undo)
    if (-not $script:Protocol.Json) { return }
    $o = [ordered]@{ v = 1; step = $script:Protocol.Step; kind = (Get-ReportKind $Status $Kind) }
    if ($Id) { $o.id = $Id }
    if ($TextKey) { $o.text_key = $TextKey }
    $a = [ordered]@{}
    if ($Values -and $Values.Count) { foreach ($n in ($Values.Keys | Sort-Object)) { $a[$n] = "$($Values[$n])" } }
    if (-not $TextKey) { $a.text = $Text }   # contracts.md r4.2: the script's own text, shown only where a key is missing
    if ($a.Count) { $o.args = $a }
    if ($Undo) { $o.undo = $Undo }
    $o.label = Get-ReportLabel $Status
    $o.text = $Text
    [Console]::Out.WriteLine('##JS ' + (ConvertTo-AsciiJson $o))
}

function Add-Report {
    # Positional as before: Add-Report 'OK' "text". The named parameters feed the protocol line (-Report json):
    # -Kind change marks a change (with -Undo, how to revert it), -Id names the window's row (a package, a setting),
    # -TextKey and -Values name the catalog text and its fill-ins. A key is always a literal in the source, so the
    # program's catalog test (internal/i18n) finds every one.
    param([string]$Status, [string]$Text, [string]$Kind, [string]$Id, [string]$TextKey, [hashtable]$Values, [string]$Undo)
    $line = '{0,-7} {1}' -f (Get-ReportLabel $Status), $Text
    $global:JulesSetupReport.Add($line)
    $script:ReportRows.Add([pscustomobject]@{ Index = $global:JulesSetupReport.Count - 1; Kind = (Get-ReportKind $Status $Kind); Id = $Id })
    $color = 'Gray'
    switch ($Status) { 'OK' { $color = 'White' } 'MISS' { $color = 'Red' } 'NOTE' { $color = 'Yellow' } 'PLAN' { $color = 'Cyan' } }
    Write-Host "  $line" -ForegroundColor $color
    Write-ProtocolLine -Status $Status -Text $Text -Kind $Kind -Id $Id -TextKey $TextKey -Values $Values -Undo $Undo
}

function Get-StepExitCode {
    # 1 when any MISS line (label FEHLT) was reported since $Since (an index into the report), else 0.
    param([int]$Since = 0)
    $lines = @($global:JulesSetupReport)
    if ($lines.Count -le $Since) { return 0 }
    $miss = (Get-ReportLabel 'MISS') + ' *'
    if (@($lines[$Since..($lines.Count - 1)] | Where-Object { $_ -like $miss }).Count) { return 1 }
    return 0
}

function Get-StatusWord([string]$Word) {
    # A state word from Windows (service status and start type) or from Tailscale (BackendState) in his German.
    # The same map as Get-StatusWord in templates\launcher\launcher.ps1.tmpl; Test-Sandbox fails when the two differ.
    $map = @{
        Ready = 'bereit'; Running = 'läuft'; Disabled = 'ausgeschaltet'; Queued = 'wartet'; Unknown = 'unbekannt'
        Stopped = 'gestoppt'; StartPending = 'startet'; StopPending = 'stoppt'; Paused = 'angehalten'; PausePending = 'hält an'; ContinuePending = 'setzt fort'
        Automatic = 'startet automatisch'; AutomaticDelayedStart = 'startet automatisch, verzögert'; Manual = 'startet von Hand'; Boot = 'startet mit Windows'; System = 'startet mit Windows'
        NeedsLogin = 'Anmeldung nötig'; NeedsMachineAuth = 'Gerät muss in Tailscale freigegeben werden'; Starting = 'startet'; NoState = 'kein Zustand'
    }
    if (-not $Word) { return 'keine Antwort' }
    if ($map.ContainsKey($Word)) { return $map[$Word] }
    return $Word
}

function Test-AdminOnlyFolder([string]$Dir) {
    # $true when no standard user can put or change a program in $Dir: it is a folder, its owner is SYSTEM, the
    # Administrators or TrustedInstaller, and no allow entry of its DACL (an entry only its files inherit included) gives
    # anyone else a right to create, write, delete, or change the permissions or the owner. CREATOR OWNER counts as
    # neither: it reaches only an entry its creator was already allowed to create. A folder that is missing or cannot be
    # read is $false.
    $admins = @('S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464')
    # WriteData, AppendData, DeleteSubdirectoriesAndFiles, Delete, ChangePermissions, TakeOwnership, GENERIC_ALL, GENERIC_WRITE
    $write = 0x2 -bor 0x4 -bor 0x40 -bor 0x10000 -bor 0x40000 -bor 0x80000 -bor 0x10000000 -bor 0x40000000
    try {
        if (-not [IO.Directory]::Exists($Dir)) { return $false }
        $acl = Get-Acl -LiteralPath $Dir -ErrorAction Stop
        if ($admins -notcontains $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value) { return $false }
        foreach ($r in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
            if ("$($r.AccessControlType)" -ne 'Allow') { continue }
            $sid = $r.IdentityReference.Value
            if ($admins -contains $sid -or $sid -eq 'S-1-3-0') { continue }
            if (([int64]$r.FileSystemRights -band $write) -ne 0) { return $false }
        }
        return $true
    } catch { return $false }
}

function Update-SessionPath {
    # This process's PATH, then every folder of the machine and user PATH (the registry) it does not have yet. A shell
    # opened before step 20 keeps its old PATH, and so does every step it starts; this makes the tools step 20 has
    # installed since then visible to the step. The process's own entries keep their order and come first.
    # JULES_SETUP_PATH_EXCLUDE (folders, ';'-separated; tests only) keeps folders out: their tools count as missing.
    $exclude = @{}
    foreach ($d in ("$env:JULES_SETUP_PATH_EXCLUDE" -split ';')) { if ($d.Trim()) { $exclude[$d.Trim().TrimEnd('\').ToLowerInvariant()] = $true } }
    $seen = @{}; $parts = New-Object System.Collections.Generic.List[string]
    # In the elevated phase (the program sets JULES_ENGINE_MACHINE) an administrator's step finds no program in a folder a
    # standard user can write to: the user PATH stays out, and of every other PATH folder only the ones Test-AdminOnlyFolder
    # accepts are kept (a machine PATH folder such as C:\tools or an old C:\Python27 inherits C:\'s write for every
    # signed-in user). Review of #13, finding 7.
    $machine = $env:JULES_ENGINE_MACHINE -eq '1'
    $sources = @($env:Path, [Environment]::GetEnvironmentVariable('Path', 'Machine'))
    if (-not $machine) { $sources += [Environment]::GetEnvironmentVariable('Path', 'User') }
    foreach ($src in $sources) {
        foreach ($d in ("$src" -split ';')) {
            $d = $d.Trim(); if (-not $d) { continue }
            $k = $d.TrimEnd('\').ToLowerInvariant()
            if ($seen.ContainsKey($k) -or $exclude.ContainsKey($k)) { continue }
            $seen[$k] = $true
            if ($machine -and -not (Test-AdminOnlyFolder ([Environment]::ExpandEnvironmentVariables($d)))) { continue }
            $parts.Add($d)
        }
    }
    $env:Path = $parts -join ';'
}
Update-SessionPath   # every step starts with it, whether the orchestrator or a shell of his started the step

function Get-WingetCommand {
    # winget for this run. In the elevated phase (JULES_ENGINE_MACHINE) only App Installer's own winget.exe from its
    # all-users folder under %ProgramFiles%\WindowsApps (written by TrustedInstaller), never the alias in a user's
    # %LOCALAPPDATA%\Microsoft\WindowsApps, which that user can write. Elsewhere the one on PATH. -AppxQuery: tests.
    param([scriptblock]$AppxQuery = { Get-AppxPackage -AllUsers -Name 'Microsoft.DesktopAppInstaller' -ErrorAction SilentlyContinue })
    if ($env:JULES_ENGINE_MACHINE -ne '1') { return (Get-Command winget -ErrorAction SilentlyContinue) }
    $apps = Join-Path ([Environment]::GetFolderPath('ProgramFiles')) 'WindowsApps'
    $pkgs = @(try { & $AppxQuery } catch { }) | Where-Object { $_ -and $_.InstallLocation -and "$($_.InstallLocation)".StartsWith($apps + '\', [StringComparison]::OrdinalIgnoreCase) }
    foreach ($pkg in @($pkgs | Sort-Object { try { [version]"$($_.Version)" } catch { [version]'0.0' } } -Descending)) {
        $exe = Join-Path $pkg.InstallLocation 'winget.exe'
        if (Test-Path -LiteralPath $exe) { return (Get-Command -Name $exe -CommandType Application -ErrorAction SilentlyContinue) }
    }
    return $null
}

function Test-Command([string]$Name) { return [bool](Get-Command $Name -ErrorAction SilentlyContinue) }

# ------------------------------------------------------------------ the toolchain: what step 20 installs (the one list)
# Name, winget id, how to detect it: a command on PATH (Cmd), or a scriptblock returning $true (Test). Each id is spelt
# exactly as winget has it: with -e the match is case-sensitive ('tailscale.tailscale' finds nothing).
# Scope: where the package installs. User (the default) runs as her, `winget install --scope user`, into her profile;
# Machine runs only in the elevated phase (-Scope Machine), `--scope machine`. Measured with `winget show --id <id> -e
# --scope user|machine` on 30 Nov: Node LTS and Tailscale have no per-user installer (wix only); every other package
# has one (inno, msix, nullsoft or a portable zip).
$script:Toolchain = @(
    @{ Name = 'git';            Id = 'Git.Git';                   Cmd = 'git' }
    @{ Name = 'pwsh';           Id = 'Microsoft.PowerShell';      Cmd = 'pwsh' }
    @{ Name = 'terminal';       Id = 'Microsoft.WindowsTerminal'; Test = { [bool](Get-AppxPackage -Name Microsoft.WindowsTerminal -ErrorAction SilentlyContinue) } }
    @{ Name = 'node';           Id = 'OpenJS.NodeJS.LTS';         Cmd = 'node'; Scope = 'Machine' }
    # uv: winget's manifest pulls Microsoft.VCRedist.2015+.x64, a machine-wide install that needs an admin, but uv.exe
    # links its C runtime statically (no VCRUNTIME140 import) and uv's Pythons carry their own vcruntime140.dll.
    @{ Name = 'uv';             Id = 'astral-sh.uv';              Cmd = 'uv'; WingetArgs = @('--skip-dependencies') }
    @{ Name = 'claude';         Id = 'Anthropic.ClaudeCode';      Cmd = 'claude' }
    @{ Name = '1password';      Id = 'AgileBits.1Password';       Test = { [bool](Get-AppxPackage -Name '*1Password*' -ErrorAction SilentlyContinue) -or (Test-Path "$env:LOCALAPPDATA\1Password\app\8\1Password.exe") -or (Test-Path "$env:ProgramFiles\1Password\app\8\1Password.exe") } }   # winget installs it as MSIX
    @{ Name = 'op';             Id = 'AgileBits.1Password.CLI';   Cmd = 'op' }
    @{ Name = 'gh';             Id = 'GitHub.cli';                Cmd = 'gh' }
    @{ Name = 'tailscale';      Id = 'Tailscale.Tailscale';       Test = { (Test-Command 'tailscale') -or (Test-Path "$env:ProgramFiles\Tailscale\tailscale.exe") }; Scope = 'Machine' }
    @{ Name = 'fastfetch';      Id = 'Fastfetch-cli.Fastfetch';   Cmd = 'fastfetch' }
    @{ Name = 'oh-my-posh';     Id = 'JanDeDobbeleer.OhMyPosh';   Cmd = 'oh-my-posh' }
    # glow: jules-local's `jules view` renders markdown through it (step 45). Portable zip, per user, no admin.
    @{ Name = 'glow';           Id = 'charmbracelet.glow';        Cmd = 'glow' }
)
# Programs beyond the toolchain that a client profile asks for by name (ExtraPackages = @('obsidian')); step 20
# installs them the same way, only for that client. Each id checked with `winget show --id <id> -e`.
$script:ToolchainExtras = @(
    # Obsidian: a per-user nullsoft installer (no admin), into %LOCALAPPDATA%\Programs\Obsidian; no command on PATH.
    @{ Name = 'obsidian';       Id = 'Obsidian.Obsidian';         Test = { (Test-Path "$env:LOCALAPPDATA\Programs\Obsidian\Obsidian.exe") -or (Test-Path "$env:ProgramFiles\Obsidian\Obsidian.exe") } }
)
# winget exit codes that mean "nothing to do": already installed, no applicable upgrade.
$script:WingetAlreadyCodes = @(-1978335135, -1978335189)

function Get-ClientExtraPackages($ClientProfile) {
    # The extra packages the profile names (ExtraPackages), from $script:ToolchainExtras; a name not in that list
    # comes back in Unknown, for the step to report.
    $known = @(); $unknown = @()
    foreach ($n in @($ClientProfile.ExtraPackages | Where-Object { $_ })) {
        $pkg = @($script:ToolchainExtras | Where-Object { $_.Name -eq "$n" }) | Select-Object -First 1
        if ($pkg) { $known += $pkg } else { $unknown += "$n" }
    }
    return [pscustomobject]@{ Packages = $known; Unknown = $unknown }
}

function Get-ToolchainPackage([string]$Name) { return (@($script:Toolchain | Where-Object { $_.Name -eq $Name }) | Select-Object -First 1) }

function Get-PackageScope($Pkg) {
    # User unless the package says Machine (the toolchain table above).
    if ($Pkg.Scope -eq 'Machine') { return 'Machine' }
    return 'User'
}

function Test-ToolchainPackage($Pkg) {
    if ($Pkg.Test) { return [bool](& $Pkg.Test) }
    return (Test-Command $Pkg.Cmd)
}

function Install-ToolchainPackage {
    # One package of the toolchain with winget, as step 20 installs each (step 45 installs glow the same way): the
    # exact id, silent, the package's own arguments; then this session's PATH again. Status: ok (found now), nopath
    # (winget 0, not found in this session yet), already (winget says installed, not found), fail. The caller reports
    # and records it.
    param($Pkg, [string]$Winget)
    $wgArgs = @('install', '--id', $Pkg.Id, '-e', '--silent', '--accept-source-agreements', '--accept-package-agreements', '--disable-interactivity')
    $wgArgs += @('--scope', (Get-PackageScope $Pkg).ToLowerInvariant())   # per user into her profile, or machine-wide
    if ($Pkg.WingetArgs) { $wgArgs += $Pkg.WingetArgs }   # uv: --skip-dependencies
    $r = Invoke-Native $Winget $wgArgs 900
    Update-SessionPath
    $status = if (Test-ToolchainPackage $Pkg) { 'ok' } elseif ($script:WingetAlreadyCodes -contains $r.Code) { 'already' } elseif ($r.Code -eq 0) { 'nopath' } else { 'fail' }
    return [pscustomobject]@{ Status = $status; Code = $r.Code; Tail = (($r.Out -split "`n" | Where-Object { $_.Trim() } | Select-Object -Last 2) -join ' / ') }
}

function Uninstall-ToolchainPackage([string]$Id, [string]$Winget) {
    # winget uninstall of a package jules-setup installed: steps 20 and 45 call it only for an id they recorded.
    $r = Invoke-Native $Winget @('uninstall', '--id', $Id, '-e', '--silent', '--disable-interactivity', '--accept-source-agreements') 600
    return [pscustomobject]@{ Code = $r.Code; Last = (($r.Out -split "`n" | Select-Object -Last 1) -join '') }
}

function Add-MissingToolReport {
    # A tool the step needs is not installed. Under -WhatIf, when step 20 installs it, the preview plans the action
    # with it (PLAN) and goes on: in the real run step 20 has installed it by then. Otherwise a MISS.
    # -Id names the action's row (the plan is that row's); without it the row is the tool's.
    param([string]$Name, [string]$Action, [string]$Id)
    if (-not $Id) { $Id = ConvertTo-RowId $Name }
    $pkg = @($script:Toolchain | Where-Object { $_.Name -eq $Name -or $_.Cmd -eq $Name }) | Select-Object -First 1
    if ($pkg -and $WhatIfPreference) { Add-Report 'PLAN' "$Action (mit $Name, das Schritt 20 vorher installiert: $($pkg.Id))" -Id $Id; return }
    if ($pkg) { Add-Report 'MISS' "$Name nicht installiert, also nicht: $Action (Schritt 20 installiert es: $($pkg.Id))" -Id $Id; return }
    Add-Report 'MISS' "$Name nicht installiert, also nicht: $Action" -Id $Id
}

function Test-IsElevated {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    return (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Test-IsAdminMember {
    # In the local Administrators group (S-1-5-32-544), elevated or not. A non-elevated UAC token carries that SID as
    # "deny only", which WindowsIdentity.Groups leaves out; whoami lists it. Match the SID, not the (localized) text.
    $out = & "$env:SystemRoot\System32\whoami.exe" /groups 2>$null
    return [bool]($out -match 'S-1-5-32-544')
}

function Test-EntraUser {
    # Signed in with an Entra ID (Azure AD, M365 work) account: its SID starts with S-1-12-1- (USERDOMAIN AzureAD).
    # Windows OpenSSH accepts no key login for such an account (Win32-OpenSSH wiki, issue 1787: it gets a token only by
    # S4U, which reaches local and AD domain accounts, not Entra ones). Local, Microsoft and AD accounts are S-1-5-21-.
    # -Sid is the test seam; default: the account this shell runs as.
    param([string]$Sid)
    if (-not $PSBoundParameters.ContainsKey('Sid')) { $Sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value }
    return [bool]("$Sid" -like 'S-1-12-1-*')
}

# ------------------------------------------------------------------ text files: keep the encoding they came with
function Read-TextFile([string]$Path) {
    $bytes = [IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) {
        return @{ Text = [Text.Encoding]::UTF8.GetString($bytes, 3, $bytes.Length - 3); Encoding = (New-Object Text.UTF8Encoding($true)) }
    }
    if ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFF -and $bytes[1] -eq 0xFE) {
        return @{ Text = [Text.Encoding]::Unicode.GetString($bytes, 2, $bytes.Length - 2); Encoding = [Text.Encoding]::Unicode }
    }
    $strict = New-Object Text.UTF8Encoding($false, $true)
    try   { return @{ Text = $strict.GetString($bytes); Encoding = (New-Object Text.UTF8Encoding($false)) } }
    catch {
        $ansi = [Text.Encoding]::GetEncoding([Globalization.CultureInfo]::CurrentCulture.TextInfo.ANSICodePage)
        return @{ Text = $ansi.GetString($bytes); Encoding = $ansi }
    }
}

function Write-TextFile([string]$Path, [string]$Text, [Text.Encoding]$Encoding) {
    if (-not $Encoding) { $Encoding = New-Object Text.UTF8Encoding($false) }
    $dir = Split-Path $Path
    if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
    [IO.File]::WriteAllText($Path, $Text, $Encoding)
}

function Read-Utf8([string]$Path) { return [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8) }

function Backup-Once([string]$Path, [string]$Suffix) {
    $bak = "$Path.$Suffix"
    if ((Test-Path $Path) -and -not (Test-Path $bak)) { Copy-Item $Path $bak }
    return $bak
}

function Remove-McpEntry {
    # Removes one .mcp.json entry jules-setup added ($StateKey in the state says so), backup first; every other entry
    # stays, and the file goes when it then holds nothing. Step 50 removes its entries with it, step 45 jules-local's.
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string]$Entry, [string]$StateKey, [string]$McpFile, $State)
    $rowId = ConvertTo-RowId $Entry   # the entry's row: js-mcp, jules-local, ms365
    if (-not (Get-StateValue $State $StateKey)) { Add-Report 'OK' "$Entry wurde nicht von jules-setup eingetragen" -Id $rowId; return }
    if (-not (Test-Path $McpFile)) { Add-Report 'OK' '.mcp.json schon weg' -Id $rowId; return }
    $cfg = Read-Utf8 $McpFile | ConvertFrom-Json
    if (-not ($cfg.PSObject.Properties['mcpServers'] -and $cfg.mcpServers.PSObject.Properties[$Entry])) { Add-Report 'OK' "$Entry steht schon nicht mehr in .mcp.json" -Id $rowId; Set-StateValue $State $StateKey $false; Save-SetupState $State; return }
    if (-not $PSCmdlet.ShouldProcess($McpFile, "remove $Entry")) { Add-Report 'PLAN' "$Entry aus .mcp.json entfernen" -Id $rowId; return }
    $bak = Backup-Once $McpFile "bak-jules-setup-$($script:Today)"
    $cfg.mcpServers.PSObject.Properties.Remove($Entry)
    if (@($cfg.mcpServers.PSObject.Properties).Count -eq 0 -and @($cfg.PSObject.Properties).Count -eq 1) { Remove-Item $McpFile; Add-Report 'OK' ".mcp.json entfernt (es stand nur $Entry darin; Sicherungskopie $bak)" -Kind 'change' -Id $rowId }
    else { Write-TextFile $McpFile (($cfg | ConvertTo-Json -Depth 16) + "`n"); Add-Report 'OK' "$Entry aus .mcp.json entfernt (Sicherungskopie $bak)" -Kind 'change' -Id $rowId }
    Set-StateValue $State $StateKey $false; Save-SetupState $State
}

function Get-TextHash([string]$Text) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($Text)))).Replace('-', '').ToLower() }
    finally { $sha.Dispose() }
}

function Get-FileSha([string]$Path) {
    if (-not (Test-Path $Path)) { return $null }
    $sha = [Security.Cryptography.SHA256]::Create()
    $fs = [IO.File]::OpenRead($Path)
    try { return ([BitConverter]::ToString($sha.ComputeHash($fs))).Replace('-', '').ToLower() }
    finally { $fs.Dispose(); $sha.Dispose() }
}

# ------------------------------------------------------------------ client profile and templates
function Import-ClientProfile([string]$Client) {
    # A full path to the .psd1, or a bare client id (contracts.md section 1, "-Client"): an id is looked up in the
    # unpacked profile bundle the program names in JULES_PROFILE_BUNDLE, else beside the steps as in jules-setup. An id
    # is letters, digits, - and _ only, so it never names a folder elsewhere, and it is judged before the disk is asked:
    # a file or folder of that name in the current folder never stands in for the client. A path counts only from its
    # root on. Both are taken literally, so a bundle under a folder such as "profile [1]" is found.
    if (-not $Client) { throw 'Kundenprofil fehlt: -Client mit dem Kürzel oder dem Pfad der .psd1 angeben' }
    if ($Client -match '\A[A-Za-z0-9_-]+\z') {
        $root = $script:BundleRoot; if ($env:JULES_PROFILE_BUNDLE) { $root = $env:JULES_PROFILE_BUNDLE }
        $file = [IO.Path]::Combine("$root", "clients\$Client.psd1")
    }
    elseif ($Client -match '\A([A-Za-z]:[\\/]|\\\\)') { $file = $Client }
    else { throw "Kundenprofil: '$Client' ist weder ein Kürzel (Buchstaben, Ziffern, - und _) noch ein voller Pfad" }
    if (-not (Test-Path -LiteralPath $file -PathType Leaf)) { throw "Kundenprofil nicht gefunden: $Client (gesucht: $file)" }
    $p = Import-PowerShellDataFile -LiteralPath $file
    $p.VaultParent = [Environment]::ExpandEnvironmentVariables($p.VaultParent)
    if (-not $p.VaultPath) { $p.VaultPath = Join-Path $p.VaultParent $p.VaultName }
    $p.ProfileFile = (Resolve-Path -LiteralPath $file).Path
    return $p
}

function Read-StepClientProfile([string]$Client) {
    # The client profile of an engine step. One that is missing or refused is the step's FEHLT line, with a key for the
    # window, and exit 1 (contracts.md section 1: the FEHLT lines say what failed), never only an error on stderr.
    try { return (Import-ClientProfile $Client) }
    catch { Add-Report 'MISS' "$($_.Exception.Message)" -Id 'kundenprofil' -TextKey 'engine.schritt.kundenprofil_fehlt'; exit 1 }
}

function Expand-Template([string]$Text, [hashtable]$Values) {
    # A script template signed in the bundle (AllSigned, RUNBOOK case A) carries a signature that no longer fits once
    # rendered: it goes (lib\Signing.ps1), and step 70 signs the rendered file.
    if (Get-Command Remove-SignatureBlock -ErrorAction SilentlyContinue) { $Text = Remove-SignatureBlock $Text }
    foreach ($k in $Values.Keys) { $Text = $Text.Replace('{{' + $k + '}}', [string]$Values[$k]) }
    return $Text
}

function Get-TemplateValues($ClientProfile) {
    $v = @{}
    foreach ($k in $ClientProfile.Keys) { if ($ClientProfile[$k] -is [string]) { $v[$k] = $ClientProfile[$k] } }
    $v.Date = $script:Today
    return $v
}

function Get-Palette([string]$Theme) {
    $f = Join-Path $script:BundleRoot "themes\$Theme\palette.json"
    if (-not (Test-Path $f)) { throw "Farbpalette des Designs nicht gefunden: $f" }
    return (Read-Utf8 $f | ConvertFrom-Json)
}

# ------------------------------------------------------------------ state: what this toolkit did, for -Uninstall
function Get-StatePath {
    # User scope: her %LOCALAPPDATA%\JulesSolutions\setup-state.json, as in jules-setup. Machine scope never writes her
    # profile: its record is %ProgramData%\Jules Solutions\engine\setup-state-machine.json (the elevated phase's), which the
    # program folds into hers. JULES_SETUP_STATE overrides both for tests, never in the elevated phase (the program sets
    # JULES_ENGINE_MACHINE): there a planted variable would point an administrator's write at a path of her choosing.
    if ($env:JULES_SETUP_STATE -and $env:JULES_ENGINE_MACHINE -ne '1') { return $env:JULES_SETUP_STATE }
    if (Test-MachineScope) { return (Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'Jules Solutions\engine\setup-state-machine.json') }   # the known folder: her environment can set $env:ProgramData
    return (Join-Path $env:LOCALAPPDATA 'JulesSolutions\setup-state.json')
}
function Get-SetupState {
    $p = Get-StatePath
    if (Test-Path $p) { try { return (Read-Utf8 $p | ConvertFrom-Json) } catch { Add-Report 'NOTE' "Zustand der Einrichtung nicht lesbar, es geht frisch los: $p" } }
    return [pscustomobject]@{ version = 1; created = $script:Today }
}
function Save-SetupState {
    param($State)
    $p = Get-StatePath
    if ($WhatIfPreference) { return }   # -WhatIf runs record nothing
    Write-TextFile $p ($State | ConvertTo-Json -Depth 32) (New-Object Text.UTF8Encoding($false))
}
function Set-StateValue($State, [string]$Name, $Value) {
    if ($State.PSObject.Properties[$Name]) { $State.$Name = $Value } else { $State | Add-Member -NotePropertyName $Name -NotePropertyValue $Value }
}
function Get-StateValue($State, [string]$Name) {
    if ($State.PSObject.Properties[$Name]) { return $State.$Name }
    return $null
}

# ------------------------------------------------------------------ files: create, never clobber
function Install-NewFile {
    # Writes $Text to $Path when the file is missing. An identical file is OK; a different existing file is kept as
    # it is (his version wins) and reported. Returns 'created', 'same', 'kept' or 'planned'.
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string]$Path, [string]$Text, [Text.Encoding]$Encoding, [string]$Label)
    if (-not $Label) { $Label = $Path }
    if (-not $Encoding) { $Encoding = New-Object Text.UTF8Encoding($false) }
    if (Test-Path -LiteralPath $Path) {
        $have = (Read-TextFile $Path).Text
        if (Get-Command Remove-SignatureBlock -ErrorAction SilentlyContinue) { $have = Remove-SignatureBlock $have }   # lib\Signing.ps1: our signature is not content
        if ($have.Replace("`r`n", "`n") -eq $Text.Replace("`r`n", "`n")) { Add-Report 'OK' "schon da: $Label" -Id $(ConvertTo-RowId $Label); return 'same' }
        Add-Report 'NOTE' "existiert und weicht ab, bleibt, wie es ist: $Label"
        return 'kept'
    }
    if (-not $PSCmdlet.ShouldProcess($Path, 'create')) { Add-Report 'PLAN' "anlegen: $Label" -Id $(ConvertTo-RowId $Label); return 'planned' }
    Write-TextFile $Path $Text $Encoding
    Add-Report 'OK' "angelegt: $Label" -Id $(ConvertTo-RowId $Label)
    return 'created'
}

function Install-NewBinaryFile {
    # Copies $Source to $Path when $Path is missing ('created'). An existing file stays as it is ('same', 'kept'),
    # unless -OwnSha is the hash recorded when the setup installed it and the file still has it: then it is ours,
    # unchanged, and a newer $Source replaces it ('updated'). A file he changed is never replaced.
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string]$Source, [string]$Path, [string]$Label, [string]$OwnSha)
    if (-not $Label) { $Label = $Path }
    if (Test-Path -LiteralPath $Path) {
        $have = Get-FileSha $Path
        if ($have -eq (Get-FileSha $Source)) { Add-Report 'OK' "schon da: $Label" -Id $(ConvertTo-RowId $Label); return 'same' }
        if ($OwnSha -and $have -eq $OwnSha) {
            if (-not $PSCmdlet.ShouldProcess($Path, 'update (unchanged since setup)')) { Add-Report 'PLAN' "aktualisieren: $Label" -Id $(ConvertTo-RowId $Label); return 'planned' }
            Copy-Item -LiteralPath $Source -Destination $Path -Force
            Unblock-File -LiteralPath $Path -ErrorAction SilentlyContinue
            Add-Report 'OK' "aktualisiert: $Label" -Id $(ConvertTo-RowId $Label)
            return 'updated'
        }
        Add-Report 'NOTE' "existiert und weicht ab, bleibt, wie es ist: $Label"; return 'kept'
    }
    if (-not $PSCmdlet.ShouldProcess($Path, 'copy')) { Add-Report 'PLAN' "kopieren: $Label" -Id $(ConvertTo-RowId $Label); return 'planned' }
    $dir = Split-Path $Path; if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
    Copy-Item -LiteralPath $Source -Destination $Path
    Unblock-File -LiteralPath $Path -ErrorAction SilentlyContinue
    Add-Report 'OK' "angelegt: $Label" -Id $(ConvertTo-RowId $Label)
    return 'created'
}

function Get-TemplateFiles([string]$Root) {
    # Template trees store dot-files as dot-<name> (so they do not act inside this repo); rendered as .<name>.
    $Root = (Resolve-Path -LiteralPath $Root).Path.TrimEnd('\')
    Get-ChildItem -LiteralPath $Root -Recurse -File -Force | Sort-Object FullName | ForEach-Object {
        $rel = $_.FullName.Substring($Root.Length).TrimStart('\', '/')
        $parts = $rel -split '[\\/]' | ForEach-Object { if ($_ -like 'dot-*') { '.' + $_.Substring(4) } else { $_ } }
        [pscustomobject]@{ Source = $_.FullName; Rel = ($parts -join '\') }
    }
}

function Install-TemplateTree {
    # Renders every file of $Source into $Dest ({{Key}} placeholders from $Values), creating only missing files.
    # Returns the files it created with their hash, for setup-state.json and -Uninstall.
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string]$Source, [string]$Dest, [hashtable]$Values)
    $created = @()
    foreach ($f in @(Get-TemplateFiles $Source)) {
        $target = Join-Path $Dest $f.Rel
        $text = Expand-Template (Read-Utf8 $f.Source) $Values
        $r = Install-NewFile -Path $target -Text $text -Label $f.Rel
        if ($r -eq 'created') { $created += [pscustomobject]@{ path = $f.Rel; sha = (Get-FileSha $target) } }
    }
    return , $created
}

function Remove-OwnFile {
    # Deletes a file only when its content still has the hash we recorded when we created it (he has not changed it).
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string]$Path, [string]$Sha, [string]$Label)
    if (-not $Label) { $Label = $Path }
    if (-not (Test-Path -LiteralPath $Path)) { Add-Report 'OK' "schon weg: $Label" -Id $(ConvertTo-RowId $Label); return }
    if ((Get-FileSha $Path) -ne $Sha) { Add-Report 'NOTE' "seit der Einrichtung geändert, bleibt: $Label"; return }
    if (-not $PSCmdlet.ShouldProcess($Path, 'remove (unchanged since setup)')) { Add-Report 'PLAN' "entfernen: $Label" -Id $(ConvertTo-RowId $Label); return }
    Remove-Item -LiteralPath $Path -Force
    Add-Report 'OK' "entfernt: $Label" -Kind 'change' -Id $(ConvertTo-RowId $Label)
}

function Add-UserPath {
    [CmdletBinding(SupportsShouldProcess = $true)] param([string]$Dir)
    $user = [Environment]::GetEnvironmentVariable('Path', 'User')
    $parts = @(); if ($user) { $parts = $user -split ';' | Where-Object { $_ } }
    if ($parts -contains $Dir) { Add-Report 'OK' "Benutzer-PATH enthält schon $Dir" -Id $('pfad-' + (ConvertTo-RowId $Dir)); return $false }
    if (-not $PSCmdlet.ShouldProcess('user PATH', "append $Dir")) { Add-Report 'PLAN' "$Dir an den Benutzer-PATH anhängen" -Id $('pfad-' + (ConvertTo-RowId $Dir)); return $false }
    [Environment]::SetEnvironmentVariable('Path', (($parts + $Dir) -join ';'), 'User')
    Update-SessionPath
    Add-Report 'OK' "Benutzer-PATH: $Dir angehängt" -Id $('pfad-' + (ConvertTo-RowId $Dir))
    return $true
}

function Remove-UserPath {
    [CmdletBinding(SupportsShouldProcess = $true)] param([string]$Dir)
    $user = [Environment]::GetEnvironmentVariable('Path', 'User')
    $parts = @(); if ($user) { $parts = $user -split ';' | Where-Object { $_ } }
    if ($parts -notcontains $Dir) { Add-Report 'OK' "Benutzer-PATH enthält kein $Dir" -Id $('pfad-' + (ConvertTo-RowId $Dir)); return }
    if (-not $PSCmdlet.ShouldProcess('user PATH', "remove $Dir")) { Add-Report 'PLAN' "$Dir aus dem Benutzer-PATH entfernen" -Id $('pfad-' + (ConvertTo-RowId $Dir)); return }
    [Environment]::SetEnvironmentVariable('Path', (($parts | Where-Object { $_ -ne $Dir }) -join ';'), 'User')
    Add-Report 'OK' "Benutzer-PATH: $Dir entfernt" -Kind 'change' -Id $('pfad-' + (ConvertTo-RowId $Dir))
}

# ------------------------------------------------------------------ external commands
function Invoke-Native {
    # Runs an exe with a timeout; returns @{ Code; Out } (stdout and stderr merged). Never prints secrets: callers
    # must not pass a secret as an argument.
    # Output is read as UTF-8: every tool called here (git, gh, winget, claude, npm, oh-my-posh, tailscale) writes UTF-8
    # when redirected, and the console's code page (850 on a Swiss German Windows) turns "Juerg" with an umlaut into
    # "J" + two box characters. A tool that writes the console code page passes -Encoding ([Console]::OutputEncoding).
    param([string]$Exe, [string[]]$Arguments, [int]$TimeoutSec = 120, [string]$WorkingDirectory, [Text.Encoding]$Encoding)
    if (-not $Encoding) { $Encoding = New-Object Text.UTF8Encoding($false) }
    $psi = New-Object Diagnostics.ProcessStartInfo
    $psi.FileName = $Exe
    $psi.Arguments = ($Arguments | ForEach-Object { if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ } }) -join ' '
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = $Encoding
    $psi.StandardErrorEncoding = $Encoding
    $psi.CreateNoWindow = $true
    if ($WorkingDirectory) { $psi.WorkingDirectory = $WorkingDirectory }
    $proc = [Diagnostics.Process]::Start($psi)
    $outTask = $proc.StandardOutput.ReadToEndAsync()
    $errTask = $proc.StandardError.ReadToEndAsync()
    if (-not $proc.WaitForExit($TimeoutSec * 1000)) {
        try { $proc.Kill() } catch { }
        return @{ Code = -999; Out = "Zeitüberschreitung nach $TimeoutSec s" }
    }
    return @{ Code = $proc.ExitCode; Out = ($outTask.Result + $errTask.Result).Trim() }
}

function Invoke-NativeLive {
    # Runs an exe and shows its output while it runs: a tool that prints a login URL and then waits for the login
    # (tailscale up) must be seen at once, not when it exits. Returns @{ Code; Out }. No timeout of its own: pass the
    # tool's own (tailscale up --timeout). Same rule as Invoke-Native: never a secret as an argument.
    param([string]$Exe, [string[]]$Arguments)
    $lines = @(& $Exe @Arguments 2>&1 | ForEach-Object { $s = "$_"; Write-Host "    $s"; $s })
    return @{ Code = $LASTEXITCODE; Out = ($lines -join "`n").Trim() }
}

function Get-WinHttpProxy {
    # The machine-wide WinHTTP proxy (netsh winhttp set proxy) from the registry, not from netsh's text: netsh prints
    # in the display language ("DirectAccess (kein Proxyserver)." on a German Windows). Returns the proxy server, or ''
    # when WinHTTP goes direct. WinHttpSettings: DWORD size, DWORD counter, DWORD flags, DWORD length + proxy (ASCII).
    param([byte[]]$Blob)
    if (-not $PSBoundParameters.ContainsKey('Blob')) {
        $Blob = (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Internet Settings\Connections' -Name WinHttpSettings -ErrorAction SilentlyContinue).WinHttpSettings
    }
    if (-not $Blob -or $Blob.Length -lt 16) { return '' }
    $len = [BitConverter]::ToInt32($Blob, 12)
    if ($len -le 0 -or $Blob.Length -lt (16 + $len)) { return '' }
    return [Text.Encoding]::ASCII.GetString($Blob, 16, $len).Trim()
}

function Get-FodSource {
    # Where Windows fetches a Feature on Demand (step 80's OpenSSH server) under group policy. A company PC whose updates
    # come from WSUS (UseWUServer 1 and a WUServer) gets none from Windows Update unless "Specify settings for optional
    # component installation and component repair" says "directly from Windows Update" (RepairContentServerSource 2);
    # UseWindowsUpdate 2 ("never") blocks it on any PC. Then Add-WindowsCapability fails with 0x800f0954.
    # Windows 11 25H2's own Servicing.admx defines only LocalSourcePath (VM 106: no UseWindowsUpdate, no
    # RepairContentServerSource in any .admx); an older template in a domain's central store can still set both, so
    # they are read. Blocked is a guess from the policy values, for the preflight; step 80's 0x800f0954 is the proof.
    # Returns Wsus, Server, Blocked. -Values (the four registry values by name) is the test seam.
    param([hashtable]$Values)
    if (-not $PSBoundParameters.ContainsKey('Values')) {
        $wu = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate' -ErrorAction SilentlyContinue
        $au = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -ErrorAction SilentlyContinue
        $sv = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\Servicing' -ErrorAction SilentlyContinue
        $Values = @{ WUServer = $(if ($wu) { $wu.WUServer }); UseWUServer = $(if ($au) { $au.UseWUServer }); RepairContentServerSource = $(if ($sv) { $sv.RepairContentServerSource }); UseWindowsUpdate = $(if ($sv) { $sv.UseWindowsUpdate }) }
    }
    $wsus = ("$($Values.UseWUServer)" -eq '1') -and [bool]"$($Values.WUServer)".Trim()
    $blocked = ($wsus -and "$($Values.RepairContentServerSource)" -ne '2') -or ("$($Values.UseWindowsUpdate)" -eq '2')
    return [pscustomobject]@{ Wsus = $wsus; Server = "$($Values.WUServer)".Trim(); Blocked = $blocked }
}

function Get-OmpFontInstallArgs {
    # The arguments for `oh-my-posh font install <Font>`: --headless (no TUI) only when this oh-my-posh lists it in
    # `font install --help`. 29.x has the flag; 33.x refuses it ("unknown flag: --headless") and installs without a TUI.
    param([string]$Help, [string]$Font = 'CascadiaCode')
    $a = @('font', 'install', $Font)
    if ($Help -match '(?m)^\s*--headless\b') { $a += '--headless' }
    return , $a
}

function Get-ToolVersion([string]$Command, [string[]]$VersionArgs = @('--version')) {
    $c = Get-Command $Command -ErrorAction SilentlyContinue
    if (-not $c) { return $null }
    $exe = $c.Source
    if ($c.CommandType -eq 'Application' -or $exe -like '*.exe') {
        try { $r = Invoke-Native $exe $VersionArgs 20; return (($r.Out -split "`r?`n") | Select-Object -First 1) } catch { return 'present' }
    }
    return 'present'
}

function Write-Summary([string]$Title = 'Zusammenfassung', [int]$Since = 0) {
    Write-Step $Title
    $lines = @($global:JulesSetupReport)
    if ($lines.Count -gt $Since) { $lines[$Since..($lines.Count - 1)] | ForEach-Object { Write-Host "  $_" } }
}
