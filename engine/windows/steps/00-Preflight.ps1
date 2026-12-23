# 00-Preflight.ps1 - field diagnostics before anything is installed. Read-only: it changes nothing on the machine
# (one probe script in %TEMP% is written, run and removed; -WhatIf skips it).
# Reports OS, rights, device management, PowerShell, disk, RAM, winget, network reach, proxy, existing installs and
# existing configuration that a later step must respect, and whether our scripts may run here (execution policy,
# download mark, language mode, AppLocker, App Control, signing: in German, from lib\Signing.ps1). Saves the result
# as JSON for the record (skipped by -WhatIf).
#
# Smart App Control and the remote access already on this PC (lib\Preflight.ps1) are read too: the guided installer
# shows them before the consent. -Scope Machine (the elevated phase only) reads what needs an administrator, CiTool's
# list of loaded policies, and records it under %ProgramData%; it never writes her profile.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File steps\00-Preflight.ps1 -Client <id or .psd1 path> [-Report json] [-Scope User|Machine -TargetUserSid <sid> -TargetProfile <dir>] [-OutFile <path>]
#
# Exit 0: no blocker. Exit 1: a MISS line names a blocker (a later step would fail). NOTE lines decide the call's plan.

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [string]$OutFile,
    [switch]$SkipNetwork,
    [string]$Report,
    [string]$Scope = 'User',
    [string]$TargetUserSid,
    [string]$TargetProfile
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
. (Join-Path $PSScriptRoot '..\lib\Signing.ps1')
. (Join-Path $PSScriptRoot '..\lib\Preflight.ps1')
Set-StepContext -Step '00' -Report $Report -Scope $Scope -TargetUserSid $TargetUserSid -TargetProfile $TargetProfile
$start = $global:JulesSetupReport.Count

function Write-SmartAppControlReport($Sac) {
    # One line for page 3; the reading behind it goes into the record.
    $v = @{ state = $Sac.State; source = $Sac.Source }
    switch ($Sac.State) {
        'Off'        { Add-Report 'OK' "Intelligente App-Steuerung (Smart App Control): aus ($($Sac.Source))" -Id 'sac' -TextKey 'engine.00.sac_aus' -Values $v }
        'Evaluation' { Add-Report 'NOTE' "Intelligente App-Steuerung im Auswertungsmodus: Windows kann sie später selbst einschalten; dann blockiert sie unsere noch nicht signierten Programme. Die Einrichtung geht weiter ($($Sac.Source))" -Id 'sac' -TextKey 'engine.00.sac_auswertung' -Values $v }
        'On'         { Add-Report 'MISS' "Intelligente App-Steuerung ist eingeschaltet: sie blockiert unsere noch nicht signierten Programme. Diese Version richtet nur Computer ein, auf denen sie aus ist ($($Sac.Source))" -Id 'sac' -TextKey 'engine.00.sac_ein' -Values $v }
        default      { Add-Report 'NOTE' "Intelligente App-Steuerung: Zustand nicht lesbar ($($Sac.Source)); in Windows-Sicherheit unter App- und Browsersteuerung nachsehen" -Id 'sac' -TextKey 'engine.00.sac_unbekannt' -Values $v }
    }
}

function Get-SacRecord($Sac) {
    return [ordered]@{ state = $Sac.State; source = $Sac.Source; registry = $Sac.Registry; defender = $Sac.Defender; umci = $Sac.Umci; citoolAnswered = $Sac.CiToolAnswered; citoolResult = $Sac.CiToolResult; citoolPolicies = $Sac.CiToolPolicies }
}

if (Test-MachineScope) {
    # The elevated phase: only the reading that needs an administrator. Her profile is not touched.
    Write-Step 'Intelligente App-Steuerung (mit Administratorrechten)'
    $sac = Get-SmartAppControlFacts
    if (-not $sac.CiToolAnswered) { Add-Report 'NOTE' "CiTool hat die geladenen Richtlinien nicht gemeldet (Ergebnis $($sac.CiToolResult)); der Zustand stammt aus der Registry" -Id 'sac-citool' -TextKey 'engine.00.citool_keine_antwort' -Values @{ result = "$($sac.CiToolResult)" } }
    Write-SmartAppControlReport $sac
    $mfacts = [ordered]@{ when = (Get-Date).ToString('s'); computer = $env:COMPUTERNAME; targetUserSid = $TargetUserSid; smartAppControl = (Get-SacRecord $sac) }
    if (-not $OutFile) { $OutFile = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) ("Jules Solutions\engine\preflight-machine-{0}.json" -f (Get-Date -Format 'yyyyMMdd-HHmmss')) }   # the known folder, not $env:ProgramData, which her environment can set
    if ($WhatIfPreference) { Add-Report 'PLAN' "Bestandesaufnahme speichern unter $OutFile" -Id 'bestandesaufnahme' -TextKey 'engine.00.record_plan' -Values @{ path = $OutFile } }
    else { Write-TextFile $OutFile ($mfacts | ConvertTo-Json -Depth 6) (New-Object Text.UTF8Encoding($false)); Add-Report 'OK' "Bestandesaufnahme: $OutFile" -Kind 'change' -Id 'bestandesaufnahme' -TextKey 'engine.00.record' -Values @{ path = $OutFile } }
    exit (Get-StepExitCode $start)
}

$p = Read-StepClientProfile $Client
$facts = [ordered]@{ client = $p.ClientId; when = (Get-Date).ToString('s'); computer = $env:COMPUTERNAME; user = $env:USERNAME }

# ---------------------------------------------------------------- system
Write-Step 'System'
$os = Get-CimInstance Win32_OperatingSystem
$cs = Get-CimInstance Win32_ComputerSystem
$build = [int]$os.BuildNumber
$facts.os = "$($os.Caption) $($os.Version) build $build ($env:PROCESSOR_ARCHITECTURE)"
if ($build -ge 22000) { Add-Report 'OK' "Windows: $($facts.os)" -Id 'windows' -TextKey 'engine.00.windows' -Values @{ os = $facts.os } }
elseif ($build -ge 17763) { Add-Report 'NOTE' -Id 'windows' -TextKey 'engine.00.windows10' -Values @{ os = $facts.os } -Text "Windows 10: $($facts.os); unterstützt, die Anleitung geht aber von Windows 11 aus" }
else { Add-Report 'MISS' -Id 'windows' -TextKey 'engine.00.windows_alt' -Values @{ os = $facts.os } -Text "Windows ist zu alt für Claude Code (nötig ist 10 1809 oder neuer): $($facts.os)" }
$ramGb = [math]::Round($cs.TotalPhysicalMemory / 1GB, 1); $facts.ramGb = $ramGb
if ($ramGb -ge 8) { Add-Report 'OK' "RAM $ramGb GB" -Id 'ram' -TextKey 'engine.00.ram' -Values @{ gb = "$ramGb" } } elseif ($ramGb -ge 4) { Add-Report 'NOTE' "RAM $ramGb GB (reicht; ab 8 GB ist es angenehm)" } else { Add-Report 'MISS' "RAM $ramGb GB (Claude Code braucht 4 GB)" }
$sys = Get-PSDrive -Name ($env:SystemDrive.TrimEnd(':')) -ErrorAction SilentlyContinue
if ($sys) {
    $freeGb = [math]::Round($sys.Free / 1GB, 1); $facts.freeGb = $freeGb
    $frei = "$freeGb"
    if ($freeGb -ge 20) { Add-Report 'OK' "frei auf ${env:SystemDrive}: $freeGb GB" -Id 'speicher' -TextKey 'engine.00.speicher_genug' -Values @{ frei = $frei } }
    elseif ($freeGb -ge 8) { Add-Report 'NOTE' "frei auf ${env:SystemDrive}: $freeGb GB (genug für die Installation; knapp für einen wachsenden Arbeitsraum)" -Id 'speicher' -TextKey 'engine.00.speicher_knapp' -Values @{ frei = $frei } }
    else { Add-Report 'MISS' "frei auf ${env:SystemDrive}: $freeGb GB (die Programme brauchen etwa 3 GB, dazu Reserve)" -Id 'speicher' -TextKey 'engine.00.speicher_zu_wenig' -Values @{ frei = $frei; noetig = '8' } }
}
$facts.culture = (Get-Culture).Name; $facts.uiCulture = (Get-UICulture).Name
Add-Report 'OK' "Region $($facts.culture), Anzeigesprache $($facts.uiCulture)" -Id 'windows-region'

# ---------------------------------------------------------------- rights and management
Write-Step 'Rechte und Geräteverwaltung'
$facts.elevated = Test-IsElevated; $facts.adminMember = Test-IsAdminMember
if ($facts.adminMember) { Add-Report 'OK' -Id 'admin' -TextKey 'engine.00.admin_ja' -Values @{ user = $env:USERNAME } -Text "Benutzer $env:USERNAME ist lokaler Administrator (jetzt mit Administratorrechten: $(if ($facts.elevated) { 'ja' } else { 'nein' }))" }
else { Add-Report 'NOTE' -Id 'admin' -TextKey 'engine.00.admin_nein' -Values @{ user = $env:USERNAME } -Text "Benutzer $env:USERNAME ist KEIN lokaler Administrator: Tailscale, der OpenSSH-Server, lange Pfade und Installationen für den ganzen Computer brauchen einen Administrator; den Weg pro Benutzer planen" }
$facts.entraUser = Test-EntraUser
if ($facts.entraUser) { Add-Report 'NOTE' -Id 'konto' -TextKey 'engine.00.konto_entra' -Text "Benutzer $env:USERDOMAIN\$env:USERNAME ist ein Entra-ID-Konto (M365): Windows OpenSSH lässt dafür keine Anmeldung mit Schlüssel zu (Win32-OpenSSH Issue 1787), die Fernwartung aus Schritt 80 kann sich also nicht mit Ihrem Konto anmelden; vor dem Termin entscheiden: ein lokales Konto für die Fernwartung oder nur TeamViewer" }
else { Add-Report 'OK' -Id 'konto' -TextKey 'engine.00.konto_lokal' -Text "Benutzer $env:USERNAME ist kein Entra-ID-Konto (Anmeldung mit SSH-Schlüssel ist möglich)" }
$dsreg = ''
try { $dsreg = (& "$env:SystemRoot\System32\dsregcmd.exe" /status) -join "`n" } catch { }
foreach ($k in 'AzureAdJoined', 'DomainJoined', 'WorkplaceJoined', 'EnterpriseJoined') {
    $m = [regex]::Match($dsreg, "(?m)^\s*$k\s*:\s*(\w+)"); if ($m.Success) { $facts[$k] = $m.Groups[1].Value }
}
$mdm = @(Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Enrollments' -ErrorAction SilentlyContinue | ForEach-Object { (Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue).ProviderID } | Where-Object { $_ })
$facts.mdm = ($mdm -join ', ')
function Get-JaNein([string]$Value) { if ($Value -eq 'YES') { return 'ja' }; if ($Value -eq 'NO') { return 'nein' }; if (-not $Value) { return 'unbekannt' }; return $Value }   # dsregcmd says YES or NO
$managed = ($facts.AzureAdJoined -eq 'YES') -or ($facts.DomainJoined -eq 'YES') -or ($mdm -match 'MS DM Server')
if ($managed) { Add-Report 'NOTE' -Id 'verwaltung' -TextKey 'engine.00.verwaltet' -Text "von der Firma verwaltetes Gerät (Entra: $(Get-JaNein $facts.AzureAdJoined), Domäne: $(Get-JaNein $facts.DomainJoined), MDM: $($facts.mdm)): Richtlinien können winget, Skripte oder Dienste sperren; vor Änderungen an Computer-Einstellungen nachfragen" }
else { Add-Report 'OK' -Id 'verwaltung' -TextKey 'engine.00.nicht_verwaltet' -Text "nicht von einer Firma verwaltet (Entra: $(Get-JaNein $facts.AzureAdJoined), Domäne: $(Get-JaNein $facts.DomainJoined), MDM: keines)" }
$pol = Get-ExecutionPolicy -List
$facts.executionPolicy = (($pol | ForEach-Object { "$($_.Scope)=$($_.ExecutionPolicy)" }) -join ' ')
$lp =(Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' -Name LongPathsEnabled -ErrorAction SilentlyContinue).LongPathsEnabled
$facts.longPaths = [bool]$lp
if ($lp -eq 1) { Add-Report 'OK' 'lange Pfade eingeschaltet' -Id 'langpfade' } else { Add-Report 'NOTE' 'lange Pfade ausgeschaltet (Schritt 10 schaltet sie mit Administratorrechten ein)' }
$av = @(Get-CimInstance -Namespace root/SecurityCenter2 -ClassName AntiVirusProduct -ErrorAction SilentlyContinue | ForEach-Object { $_.displayName })
$facts.antivirus = ($av -join ', ')
Add-Report 'OK' "Virenschutz: $(if ($av.Count) { $facts.antivirus } else { 'keiner gemeldet' })" -Id 'virenschutz'

# ---------------------------------------------------------------- scripts: may ours run here? (lib\Signing.ps1, German)
# Execution policy per edition and scope (a group policy wins over -ExecutionPolicy Bypass), the download mark on
# the bundle, admin rights, language mode (AppLocker, App Control), the certificate policies, our signing
# certificate; one probe script in %TEMP% shows what a script from a user folder gets (skipped by -WhatIf).
Write-Step 'Skripte: Richtlinie, Download-Markierung, Signatur'
$sp = Get-ScriptPolicyFacts -BundleRoot $script:BundleRoot -Probe:(-not $WhatIfPreference)
$facts.scriptCase = Write-ScriptPolicyReport $sp
$facts.scriptPolicy = [ordered]@{
    editions = @($sp.Editions | ForEach-Object { [ordered]@{ name = $_.Name; scopes = $_.Scopes; gpo = $_.Gpo; profile = $_.ProfilePolicy; launcher = $_.LauncherPolicy; session = "$($_.SessionLanguage)"; probe = $_.Probe; probeSigned = $_.ProbeSigned } })
    marked = $sp.Marked.Count; adminMember = $sp.AdminMember; elevated = $sp.Elevated; appLocker = $sp.AppLockerScript; wdac = $sp.Wdac
    userRootsDisabled = $sp.UserRootsDisabled; publisherTrust = $sp.PublisherTrust; cert = $(if ($sp.Cert) { $sp.Cert.Thumbprint } else { $null }); certTrusted = $sp.CertTrusted
}

# ---------------------------------------------------------------- Smart App Control (lib\Preflight.ps1)
# Unelevated: the registry and Defender decide; CiTool needs an administrator and runs in the elevated phase.
Write-Step 'Intelligente App-Steuerung'
$sac = Get-SmartAppControlFacts -SkipCiTool:(-not (Test-IsElevated))
$facts.smartAppControl = Get-SacRecord $sac
Write-SmartAppControlReport $sac

# ---------------------------------------------------------------- remote access already on (lib\Preflight.ps1)
# The support consent names every other door that is open; nothing here is changed or removed.
Write-Step 'Fernzugriff, der schon eingerichtet ist'
$ra = Get-RemoteAccessFacts
$facts.remoteAccess = [ordered]@{ tools = @($ra.Tools | ForEach-Object { [ordered]@{ name = $_.Name; running = $_.Running; startType = $_.StartType } }); rdpEnabled = $ra.RdpEnabled; sshd = $ra.Sshd; port22Rules = @($ra.Port22Rules); firewall = $ra.Firewall }
foreach ($t in $ra.Tools) { Add-Report 'NOTE' "$($t.Name) ist installiert$(if ($t.Running) { ' und läuft' }): damit kann jemand von aussen auf diesen Computer zugreifen; die Einrichtung ändert daran nichts" -Id ("fernzugriff-" + $t.Name.ToLowerInvariant().Replace(' ', '-')) -TextKey 'engine.00.fernzugriff_programm' -Values @{ name = $t.Name; running = "$($t.Running)" } }
if ($ra.RdpEnabled -eq $true) { Add-Report 'NOTE' 'Remotedesktop (RDP) ist eingeschaltet: damit kann sich jemand von aussen an diesem Computer anmelden; die Einrichtung ändert daran nichts' -Id 'fernzugriff-rdp' -TextKey 'engine.00.fernzugriff_rdp' }
if (@($ra.Port22Rules).Count) { Add-Report 'NOTE' "Firewall-Regeln lassen schon Verbindungen auf Port 22 (SSH) zu: $(@($ra.Port22Rules) -join ', ')" -Id 'fernzugriff-port22' -TextKey 'engine.00.fernzugriff_port22' -Values @{ rules = (@($ra.Port22Rules) -join ', ') } }
if ($ra.Firewall -ne 'read') { Add-Report 'NOTE' "Firewall-Regeln nicht lesbar: $($ra.Firewall)" -Id 'fernzugriff-firewall' -TextKey 'engine.00.firewall_unlesbar' }
if (-not @($ra.Tools).Count -and $ra.RdpEnabled -ne $true -and -not @($ra.Port22Rules).Count) { Add-Report 'OK' 'kein anderer Fernzugriff eingerichtet (TeamViewer, AnyDesk, RustDesk, Chrome Remote Desktop, Splashtop, Remotedesktop, Port 22)' -Id 'fernzugriff' -TextKey 'engine.00.fernzugriff_keiner' }

# ---------------------------------------------------------------- folders
Write-Step 'Ordner'
$docs = [Environment]::GetFolderPath('MyDocuments'); $desk = [Environment]::GetFolderPath('Desktop')
$facts.documents = $docs; $facts.desktop = $desk
if ($docs -match 'OneDrive' -or $desk -match 'OneDrive') { Add-Report 'NOTE' "Dokumente/Desktop liegen in OneDrive ($docs); der Arbeitsraum kommt nach $($p.VaultParent), ausserhalb von OneDrive; das PowerShell-Profil liegt unter Dokumente und wird synchronisiert" }
else { Add-Report 'OK' "Dokumente: $docs" -Id 'dokumente' }
$facts.vaultPath = $p.VaultPath
$cloneFrom = "$($p.VaultCloneFrom)".Trim()
if ($cloneFrom) {
    # Her vault exists on GitHub: step 30 clones it into an absent or empty folder, and keeps a clone it finds.
    $facts.vaultCloneFrom = $cloneFrom
    if (Test-Path $p.VaultPath) {
        $n = @(Get-ChildItem -LiteralPath $p.VaultPath -Force -ErrorAction SilentlyContinue).Count
        if (Test-Path (Join-Path $p.VaultPath '.jules\setup.json')) { Add-Report 'OK' "Arbeitsraum schon von jules-setup eingerichtet: $($p.VaultPath)" -Id 'vault' }
        elseif ($n -eq 0) { Add-Report 'OK' "Ordner des Arbeitsraums existiert und ist leer: Schritt 30 klont $cloneFrom hinein" -Id 'vault' }
        elseif (Test-Path (Join-Path $p.VaultPath '.git')) { Add-Report 'OK' "Ordner des Arbeitsraums ist ein Git-Repository: Schritt 30 prüft, ob es ein Klon von $cloneFrom ist, und lässt es, wie es ist" -Id 'vault' }
        else { Add-Report 'MISS' "Ordner des Arbeitsraums existiert mit $n Einträgen und ist kein Git-Repository: $($p.VaultPath); Schritt 30 kann $cloneFrom nicht hineinklonen. Einen anderen VaultParent wählen oder den Ordner beiseitelegen" }
    }
    else { Add-Report 'OK' "Ordner des Arbeitsraums ist frei: $($p.VaultPath); Schritt 30 klont $cloneFrom dorthin" -Id 'vault' }
    $needGb = 0.0
    [void][double]::TryParse("$($p.VaultCloneSizeGB)", [Globalization.NumberStyles]::Float, [Globalization.CultureInfo]::InvariantCulture, [ref]$needGb)
    if ($needGb -gt 0 -and -not (Test-Path (Join-Path $p.VaultPath '.git'))) {
        $root = [IO.Path]::GetPathRoot([IO.Path]::GetFullPath($p.VaultPath)); $freeV = $null
        try { $freeV = [math]::Round((New-Object IO.DriveInfo($root)).AvailableFreeSpace / 1GB, 1) } catch { }
        # the programs of step 20 take about 3 GB of the same drive when it is the system drive
        $needAll = $needGb; if ($root.TrimEnd('\') -ieq $env:SystemDrive) { $needAll = $needGb + 3 }
        if ($null -eq $freeV) { Add-Report 'NOTE' "freier Platz auf $root nicht lesbar; der Klon von $cloneFrom braucht etwa $needGb GB" }
        elseif ($freeV -lt $needAll) { Add-Report 'MISS' "zu wenig Platz auf ${root}: $freeV GB frei, der Klon von $cloneFrom braucht etwa $needGb GB, mit den Programmen etwa $needAll GB" }
        else { Add-Report 'OK' "Platz für den Klon auf ${root}: $freeV GB frei, nötig etwa $needAll GB (Klon $needGb GB)" -Id 'speicher-klon' }
    }
}
elseif (Test-Path $p.VaultPath) {
    $n = @(Get-ChildItem -LiteralPath $p.VaultPath -Force -ErrorAction SilentlyContinue).Count
    if (Test-Path (Join-Path $p.VaultPath '.jules\setup.json')) { Add-Report 'OK' "Arbeitsraum schon von jules-setup eingerichtet: $($p.VaultPath)" -Id 'vault' }
    elseif ($n -eq 0) { Add-Report 'OK' "Ordner des Arbeitsraums existiert und ist leer: $($p.VaultPath)" -Id 'vault' }
    else { Add-Report 'MISS' "Ordner des Arbeitsraums existiert mit $n Einträgen, die nicht von uns sind: $($p.VaultPath); einen anderen VaultParent/VaultName wählen oder Schritt 30 mit -Adopt ausführen" }
}
else { Add-Report 'OK' "Ordner des Arbeitsraums ist frei: $($p.VaultPath)" -Id 'vault' }

# ---------------------------------------------------------------- tools present
Write-Step 'Installierte Programme'
$facts.ps51 = $PSVersionTable.PSVersion.ToString()
$tools = [ordered]@{ winget = 'winget'; git = 'git'; pwsh = 'pwsh'; wt = 'wt'; node = 'node'; npm = 'npm'; uv = 'uv'; python = 'python'; claude = 'claude'; op = 'op'; tailscale = 'tailscale'; gh = 'gh'; fastfetch = 'fastfetch'; 'oh-my-posh' = 'oh-my-posh'; code = 'code'; ssh = 'ssh' }
$found = [ordered]@{}
foreach ($t in $tools.Keys) {
    $c = Get-Command $tools[$t] -ErrorAction SilentlyContinue
    if (-not $c) { $found[$t] = $null; continue }
    $v = 'vorhanden'
    if ($t -eq 'wt') { $v = 'vorhanden' }
    elseif ($t -eq 'winget') { $r = Invoke-Native $c.Source @('--version') 20; $v = $r.Out }
    elseif ($t -eq 'python' -and $c.Source -like '*WindowsApps*') { $found[$t] = $null; continue }   # the Store stub, not a Python
    else { $v = Get-ToolVersion $tools[$t] }
    $found[$t] = "$v ($($c.Source))"
}
$facts.tools = $found
foreach ($t in $found.Keys) { if ($found[$t]) { Add-Report 'OK' "$t $($found[$t])" -Id $(if ($t -eq 'wt') { 'terminal' } else { $t }) -TextKey 'engine.00.programm_vorhanden' -Values @{ name = $t; found = "$($found[$t])" } } else { Add-Report 'NOTE' "$t nicht installiert" -Id $(if ($t -eq 'wt') { 'terminal' } else { $t }) -TextKey 'engine.00.programm_fehlt' -Values @{ name = $t } } }
if (-not $found.winget) { Add-Report 'MISS' 'winget fehlt: "App-Installer" aus dem Microsoft Store installieren (ms-windows-store://pdp/?ProductId=9NBLGGH4NNS1), dann nochmals ausführen' }
$wtPkg = Get-AppxPackage -Name Microsoft.WindowsTerminal -ErrorAction SilentlyContinue
if ($wtPkg) { Add-Report 'OK' "Windows Terminal, Paket $($wtPkg.Version)" -Id 'terminal' } else { Add-Report 'NOTE' 'Windows Terminal nicht gefunden (Schritt 20 installiert es)' }

# ---------------------------------------------------------------- existing configuration a later step must respect
Write-Step 'Vorhandene Einstellungen'
$claudeDir = Join-Path $env:USERPROFILE '.claude'
$facts.claudeHome = Test-Path $claudeDir
if ($facts.claudeHome) { Add-Report 'NOTE' "~\.claude existiert (Claude Code wurde schon benutzt): Ihre Einstellungen bleiben unberührt; die Einrichtung schreibt nur Projektdateien in den Arbeitsraum" } else { Add-Report 'OK' 'noch kein ~\.claude (Claude Code zum ersten Mal)' -Id 'claude-einstellungen' }
foreach ($ed in @(@{ n = 'Windows PowerShell 5.1'; f = 'WindowsPowerShell' }, @{ n = 'PowerShell 7'; f = 'PowerShell' })) {
    $pf = Join-Path $docs "$($ed.f)\Microsoft.PowerShell_profile.ps1"
    if (Test-Path $pf) { $len = (Get-Item $pf).Length; Add-Report 'NOTE' "Profil von $($ed.n) existiert ($len Bytes): Schritt 60 fügt nach einer Sicherungskopie einen markierten Block an und ersetzt nie etwas" }
    else { Add-Report 'OK' "Profil von $($ed.n): noch keines" -Id $('profil-' + (ConvertTo-RowId $ed.n)) }
}
$wtSettings = Join-Path $env:LOCALAPPDATA 'Packages\Microsoft.WindowsTerminal_8wekyb3d8bbwe\LocalState\settings.json'
$facts.wtSettings = Test-Path $wtSettings
if ($facts.wtSettings) { Add-Report 'OK' 'Windows Terminal: settings.json existiert' -Id 'terminal-einstellungen' } else { Add-Report 'NOTE' 'Windows Terminal: settings.json fehlt; vor Schritt 60 Windows Terminal einmal öffnen' }
if ($found.git) {
    $gn = (Invoke-Native (Get-Command git).Source @('config', '--global', 'user.name') 10).Out
    $ge = (Invoke-Native (Get-Command git).Source @('config', '--global', 'user.email') 10).Out
    $facts.gitUser = "$gn <$ge>"
    if ($gn) { Add-Report 'OK' "Git-Identität: $gn <$ge> (bleibt)" -Id 'git-identitaet' } else { Add-Report 'NOTE' 'keine globale Git-Identität (Schritt 30 setzt Name und E-Mail, wenn Sie möchten)' }
}
$sshd = Get-Service sshd -ErrorAction SilentlyContinue
$facts.sshd = if ($sshd) { "$($sshd.Status)/$($sshd.StartType)" } else { 'not installed' }
Add-Report 'OK' "OpenSSH-Server: $(if ($sshd) { (Get-StatusWord "$($sshd.Status)") + ', ' + (Get-StatusWord "$($sshd.StartType)") } else { 'nicht installiert' })" -Id 'openssh'
$fod = Get-FodSource
$facts.updateSource = if ($fod.Wsus) { "WSUS $($fod.Server)" } else { 'Windows Update' }
# A guess from the policy values only (newer Windows templates do not set them all); step 80's install decides.
if (-not $sshd -and $fod.Blocked) { Add-Report 'NOTE' "Updates kommen von $($facts.updateSource), und kein Richtlinienwert lässt optionale Features von Windows Update zu: der OpenSSH-Server aus Schritt 80 kann scheitern (0x800f0954); dann die IT des Unternehmens fragen oder Microsoft.OpenSSH.Preview mit winget installieren (Administrator)" }
else { Add-Report 'OK' "Update-Quelle: $($facts.updateSource)$(if ($sshd) { ' (OpenSSH ist schon da)' } elseif ($fod.Wsus) { '; ein Richtlinienwert lässt optionale Features von Windows Update zu (Schritt 80 bestätigt es)' } else { '; keine Richtlinie hält optionale Features von Windows Update fern (Schritt 80 bestätigt es)' })" -Id 'openssh-quelle' }
$keys = @(Get-ChildItem (Join-Path $env:USERPROFILE '.ssh') -Filter '*.pub' -ErrorAction SilentlyContinue | ForEach-Object { $_.Name })
$facts.sshKeys = ($keys -join ', ')
Add-Report 'OK' "eigene öffentliche SSH-Schlüssel: $(if ($keys.Count) { $facts.sshKeys } else { 'keine' })" -Id 'ssh-schluessel'

# ---------------------------------------------------------------- network
if (-not $SkipNetwork) {
    Write-Step 'Netzwerk'
    $wh = Get-WinHttpProxy   # the registry, not netsh's text: netsh prints in his display language
    $ie = Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings' -ErrorAction SilentlyContinue
    $facts.proxy = if ($ie.ProxyEnable -eq 1) { "Benutzer-Proxy $($ie.ProxyServer)" } elseif ($ie.AutoConfigURL) { "PAC $($ie.AutoConfigURL)" } else { 'keiner' }
    $facts.winhttpProxy = if ($wh) { $wh } else { 'direkt' }
    if ($facts.proxy -ne 'keiner' -or $wh) { Add-Report 'NOTE' "Proxy in Gebrauch: $($facts.proxy); WinHTTP: $($facts.winhttpProxy); Claude Code braucht dann HTTPS_PROXY" }
    else { Add-Report 'OK' 'kein Proxy' -Id 'netz-proxy' }
    $targets = [ordered]@{
        'Claude (api.anthropic.com)'      = 'https://api.anthropic.com'
        'Claude login (claude.ai)'        = 'https://claude.ai'
        'Claude downloads'                = 'https://downloads.claude.ai'
        'GitHub'                          = 'https://github.com'
        'GitHub API'                      = 'https://api.github.com'
        'winget CDN'                      = 'https://cdn.winget.microsoft.com/cache'
        'npm registry'                    = 'https://registry.npmjs.org'
        'uv (astral.sh)'                  = 'https://astral.sh'
        '1Password'                       = 'https://my.1password.com'
        'Tailscale control'               = 'https://controlplane.tailscale.com'
        'Jules Solutions platform'        = $p.PlatformHealthUrl
    }
    $net = [ordered]@{}
    foreach ($name in $targets.Keys) {
        $url = $targets[$name]; $code = $null; $err = $null
        try { $r = Invoke-WebRequest -Uri $url -Method Head -UseBasicParsing -TimeoutSec 10 -MaximumRedirection 5 -ErrorAction Stop; $code = [int]$r.StatusCode }
        catch {
            if ($_.Exception.Response) { $code = [int]$_.Exception.Response.StatusCode } else { $err = $_.Exception.Message }
        }
        $net[$name] = if ($code) { $code } else { "error: $err" }
        if ($code) { Add-Report 'OK' "$name erreichbar (HTTP $code)" -Id ('netz-' + (($name -replace '[^A-Za-z0-9]+', '-').Trim('-').ToLowerInvariant())) -TextKey 'engine.00.netz_erreichbar' -Values @{ name = $name; code = "$code" } } else { Add-Report 'MISS' "$name NICHT erreichbar: $err" -Id ('netz-' + (($name -replace '[^A-Za-z0-9]+', '-').Trim('-').ToLowerInvariant())) -TextKey 'engine.00.netz_nicht_erreichbar' -Values @{ name = $name; error = "$err" } }
    }
    $facts.network = $net
}

# ---------------------------------------------------------------- record
$exit = Get-StepExitCode $start
if (-not $OutFile) { $OutFile = Join-Path $env:LOCALAPPDATA ("JulesSolutions\preflight-{0}.json" -f (Get-Date -Format 'yyyyMMdd-HHmmss')) }
if ($WhatIfPreference) { Add-Report 'PLAN' "Bestandesaufnahme speichern unter $OutFile" -Id 'bestandesaufnahme' -TextKey 'engine.00.record_plan' -Values @{ path = $OutFile } }
else { Write-TextFile $OutFile ($facts | ConvertTo-Json -Depth 8) (New-Object Text.UTF8Encoding($false)); Add-Report 'OK' "Bestandesaufnahme: $OutFile" -Kind 'change' -Id 'bestandesaufnahme' -TextKey 'engine.00.record' -Values @{ path = $OutFile } }
Write-Host ''
if ($exit) { Write-Host 'Die Vorprüfung hat ein Hindernis gefunden (FEHLT oben). Vor Schritt 10 beheben oder den Plan anpassen.' -ForegroundColor Red }
else { Write-Host 'Vorprüfung: kein Hindernis. Lesen Sie die HINWEIS-Zeilen: sie bestimmen den Plan für den Termin.' -ForegroundColor White }
exit $exit
