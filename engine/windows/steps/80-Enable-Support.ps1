# 80-Enable-Support.ps1 - the support opt-in: lets Jules Solutions reach this computer over SSH through Tailscale, so
# later support needs no TeamViewer. Only with his explicit consent (-Consent), in an elevated shell, revocable by him
# at any time (`<launcher> support aus`, or -Uninstall here).
#   1. OpenSSH server (Windows capability), service sshd automatic and running.
#   2. sshd_config: PasswordAuthentication no, PubkeyAuthentication yes (backup first). Keys only. "Match Group
#      administrators" gets the group's local name (administratoren on a German Windows); sshd -T then confirms
#      which keys file it reads for him.
#   3. Jules's personal SSH public key (keys\jules-support.pub, his id_ed25519, labelled) in the authorized keys file that applies to him:
#      C:\ProgramData\ssh\administrators_authorized_keys for an administrator (ACL: Administrators and SYSTEM only),
#      else ~\.ssh\authorized_keys. Nothing else in the file is touched.
#   4. Default SSH shell: PowerShell 7 from its install folder (an MSIX alias under WindowsApps does not count), else
#      5.1; the previous value recorded.
#   5. Firewall: port 22 only from Tailscale addresses (100.64.0.0/10, fd7a:115c:a1e0::/48); the capability's
#      open-to-all rule disabled (its previous state recorded).
#   6. Tailscale: signed in with HIS account (`tailscale up --unattended`, browser); then he shares this machine with
#      Jules in the Tailscale admin console (the script opens it). Customer enrollment gives us no admin rights in his
#      tailnet; the share is his to revoke.
# -Uninstall: sshd stopped and disabled, Jules's key line removed, shell, firewall and sshd_config restored. Tailscale stays
# signed in; the share is revoked by him in the admin console. -RemoveCapability also removes the OpenSSH server.
#
#   (elevated) powershell -NoProfile -ExecutionPolicy Bypass -File setup\steps\80-Enable-Support.ps1 -Client <client> -Consent [-WhatIf]
#   (elevated) ... -Uninstall [-RemoveCapability]

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [switch]$Consent,
    [switch]$SkipTailscale,
    [switch]$Uninstall,
    [switch]$RemoveCapability
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
$start = $global:JulesSetupReport.Count
$p = Import-ClientProfile $Client
$keyFile = Join-Path $script:BundleRoot $p.SupportKeyFile
$label = $p.SupportKeyLabel
$sshDir = Join-Path $env:ProgramData 'ssh'
$sshdConfig = Join-Path $sshDir 'sshd_config'
$adminKeys = Join-Path $sshDir 'administrators_authorized_keys'
$userKeys = Join-Path $env:USERPROFILE '.ssh\authorized_keys'
$ruleName = 'Jules Solutions SSH (Tailscale only)'
$defaultRule = 'OpenSSH-Server-In-TCP'
$state = Get-SetupState
$rec = Get-StateValue $state 'support'
if (-not $rec) { $rec = [pscustomobject]@{} }

function Get-TailscaleExe {
    $c = Get-Command tailscale -ErrorAction SilentlyContinue
    if ($c) { return $c.Source }
    $f = Join-Path $env:ProgramFiles 'Tailscale\tailscale.exe'
    if (Test-Path $f) { return $f }
    return $null
}
function Get-KeysFile { if (Test-IsAdminMember) { return $adminKeys } else { return $userKeys } }
function Get-AdminGroupName {
    # The local name of the Administrators group (SID S-1-5-32-544) in this Windows' language, lower case as the
    # Win32-OpenSSH docs ask: "administrators", "administratoren" on a German Windows.
    try { return ((New-Object Security.Principal.SecurityIdentifier 'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value -split '\\')[-1].ToLowerInvariant() } catch { return $null }
}
function Set-SshdAdminGroup([string]$Text, [string]$Name) {
    # The default sshd_config says "Match Group administrators". Win32-OpenSSH up to 8.1 (Windows 10's) resolves that
    # name only by LookupAccountName, so on a German Windows the block never matches and an administrator's key in
    # administrators_authorized_keys is never read. From 8.6 the word falls back to the SID. The local name works in
    # every version, so the line gets it; on an English Windows nothing changes.
    if (-not $Name -or $Name -eq 'administrators') { return $Text }
    $q = $Name; if ($Name -match '\s') { $q = '"' + $Name + '"' }
    return [regex]::Replace($Text, '(?im)^([ \t]*Match[ \t]+Group[ \t]+)"?administrators"?([ \t]*\r?)$', { param($m) $m.Groups[1].Value + $q + $m.Groups[2].Value })
}
function Get-SshdExe {
    $svc = Get-CimInstance Win32_Service -Filter "Name='sshd'" -ErrorAction SilentlyContinue
    if ($svc -and $svc.PathName -match '^\s*"?([^"]+?\.exe)') { return $Matches[1] }
    return (Join-Path $env:SystemRoot 'System32\OpenSSH\sshd.exe')
}
function Test-SshdKeysFile([int]$Code, [string]$Out, [bool]$Admin, [string]$User) {
    # sshd -T -C user=...: the authorizedkeysfile sshd uses for him. Returns @(status, text): OK, MISS (the wrong
    # file: our key would not be read), NOTE (sshd did not answer: could not check).
    $line = @($Out -split "`r?`n" | Where-Object { $_ -match '^authorizedkeysfile\s' } | Select-Object -First 1)
    if ($Code -ne 0 -or -not $line.Count) { return @('NOTE', "sshd -T hat für $User nicht geantwortet (Code $Code): $(@($Out -split "`r?`n" | Where-Object { $_.Trim() } | Select-Object -Last 1))") }
    $akf = $line[0].Trim()
    if ($Admin -and $akf -match 'administrators_authorized_keys') { return @('OK', "sshd liest die Schlüssel von $User aus administrators_authorized_keys ($akf)") }
    if (-not $Admin -and $akf -match '\.ssh/authorized_keys' -and $akf -notmatch 'administrators_authorized_keys') { return @('OK', "sshd liest die Schlüssel von $User aus ~\.ssh\authorized_keys ($akf)") }
    return @('MISS', "sshd liest die Schlüssel von $User aus '$akf', nicht aus der Datei mit unserem Schlüssel ($(if ($Admin) { 'administrators_authorized_keys' } else { '~\.ssh\authorized_keys' }))")
}
function Get-SshShellPath([string[]]$Pwsh) {
    # The shell sshd starts. PowerShell 7 only from a real install folder: winget installs it as MSIX, and then pwsh is
    # an app execution alias under his ...\Microsoft\WindowsApps, a per-user link sshd should not rely on (the package
    # folder itself changes with every update). Otherwise Windows PowerShell 5.1, which is always there.
    foreach ($c in @($Pwsh)) { if ($c -and $c -notmatch '\\WindowsApps\\' -and (Test-Path -LiteralPath $c -PathType Leaf)) { return $c } }
    return (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe')
}

# Consent is the first gate (before elevation, before anything is read): no consent, nothing happens. Revoking
# (-Uninstall) needs no consent.
if (-not $Uninstall -and -not $Consent) {
    Add-Report 'MISS' 'keine Zustimmung: dieser Schritt läuft nur mit -Consent, nachdem Sie Ja gesagt haben zu SSH über Tailscale mit dem persönlichen Schlüssel von Jules, der sich mit Ihrem Konto und Ihren Administratorrechten anmeldet (RUNBOOK Schritt 12)'
    Write-Summary 'Fernwartung: Zusammenfassung' $start; exit 1
}
if (-not $WhatIfPreference -and -not (Test-IsElevated)) {
    Add-Report 'MISS' 'dieser Schritt braucht eine Shell mit Administratorrechten: Start-Process powershell -Verb RunAs, dann nochmals (oder mit -WhatIf als Vorschau)'
    Write-Summary 'Fernwartung: Zusammenfassung' $start; exit 1
}

if ($Uninstall) {
    Write-Step 'Fernwartung: zurücknehmen'
    $svc = Get-Service sshd -ErrorAction SilentlyContinue
    if ($svc) {
        if ($PSCmdlet.ShouldProcess('sshd', 'stop and disable')) { Stop-Service sshd -ErrorAction SilentlyContinue; Set-Service sshd -StartupType Disabled; Add-Report 'OK' 'sshd gestoppt und ausgeschaltet' } else { Add-Report 'PLAN' 'sshd stoppen und ausschalten' }
    }
    foreach ($kf in @($adminKeys, $userKeys)) {
        if (-not (Test-Path $kf)) { continue }
        $r = Read-TextFile $kf
        $lines = @($r.Text -split "`r?`n")
        $keep = @($lines | Where-Object { $_ -notmatch [regex]::Escape($label) })
        if ($keep.Count -eq $lines.Count) { continue }
        if ($PSCmdlet.ShouldProcess($kf, 'remove the Jules Solutions key line')) {
            Backup-Once $kf "bak-jules-setup-$($script:Today)" | Out-Null
            Write-TextFile $kf (($keep -join "`r`n").TrimEnd() + "`r`n") $r.Encoding
            Add-Report 'OK' "Schlüssel entfernt aus $kf"
        } else { Add-Report 'PLAN' "die Schlüsselzeile aus $kf entfernen" }
    }
    if ($rec.PSObject.Properties['shellBefore']) {
        if ($PSCmdlet.ShouldProcess('HKLM:\SOFTWARE\OpenSSH DefaultShell', 'restore')) {
            if ($rec.shellBefore) { Set-ItemProperty 'HKLM:\SOFTWARE\OpenSSH' -Name DefaultShell -Value $rec.shellBefore } else { Remove-ItemProperty 'HKLM:\SOFTWARE\OpenSSH' -Name DefaultShell -ErrorAction SilentlyContinue }
            Add-Report 'OK' 'Standard-Shell für SSH zurückgestellt'
        }
    }
    if (Get-NetFirewallRule -DisplayName $ruleName -ErrorAction SilentlyContinue) {
        if ($PSCmdlet.ShouldProcess($ruleName, 'remove firewall rule')) { Remove-NetFirewallRule -DisplayName $ruleName; Add-Report 'OK' "Firewall-Regel entfernt: $ruleName" }
    }
    if ($rec.PSObject.Properties['defaultRuleEnabled'] -and $rec.defaultRuleEnabled -and (Get-NetFirewallRule -Name $defaultRule -ErrorAction SilentlyContinue)) {
        if ($PSCmdlet.ShouldProcess($defaultRule, 'enable again (as before)')) { Enable-NetFirewallRule -Name $defaultRule; Add-Report 'OK' "Firewall-Regel $defaultRule wieder eingeschaltet (wie vor der Einrichtung)" }
    }
    if ($rec.PSObject.Properties['configBackup'] -and (Test-Path $rec.configBackup)) {
        if ($PSCmdlet.ShouldProcess($sshdConfig, "restore from $($rec.configBackup)")) { Copy-Item $rec.configBackup $sshdConfig -Force; Add-Report 'OK' 'sshd_config zurückgestellt' }
    }
    if ($RemoveCapability) {
        if ($PSCmdlet.ShouldProcess('OpenSSH.Server', 'remove Windows capability')) {
            Get-WindowsCapability -Online -Name 'OpenSSH.Server*' | Where-Object State -eq 'Installed' | Remove-WindowsCapability -Online | Out-Null
            Add-Report 'OK' 'Windows-Feature OpenSSH-Server entfernt'
        }
    }
    Add-Report 'NOTE' 'Tailscale bleibt angemeldet; die Freigabe nehmen Sie in https://login.tailscale.com/admin/machines zurück (dieser Computer, Sharing)'
    if (-not $WhatIfPreference) { Set-StateValue $state 'support' $null; Save-SetupState $state }
    Write-Summary 'Fernwartung: Zusammenfassung' $start
    exit (Get-StepExitCode $start)
}

if (-not (Test-Path $keyFile)) { Add-Report 'MISS' "Schlüssel für die Fernwartung fehlt: $keyFile"; Write-Summary 'Fernwartung: Zusammenfassung' $start; exit 1 }
$pub = ((Read-Utf8 $keyFile).Trim() -split "`r?`n")[0]
$parts = $pub -split '\s+'
if ($parts.Count -lt 2 -or $parts[0] -notmatch '^ssh-(ed25519|rsa)$|^ecdsa-') { Add-Report 'MISS' "Schlüssel für die Fernwartung ist kein öffentlicher SSH-Schlüssel: $keyFile"; Write-Summary 'Fernwartung: Zusammenfassung' $start; exit 1 }
$keyLine = "$($parts[0]) $($parts[1]) $label"

# An Entra ID account takes no SSH key login (Win32-OpenSSH issue 1787). Said first, as a MISS; the rest still runs:
# administrators_authorized_keys applies to every administrator of this PC, so a local support account stays possible.
if (Test-EntraUser) { Add-Report 'MISS' "$env:USERDOMAIN\$env:USERNAME ist ein Entra-ID-Konto: Windows OpenSSH lässt dafür keine Anmeldung mit Schlüssel zu (Win32-OpenSSH Issue 1787), die Fernwartung kann sich also nicht mit Ihrem Konto anmelden (Jules entscheidet: ein lokales Konto für die Fernwartung oder nur TeamViewer)" }

# ---------------------------------------------------------------- 1. OpenSSH server
Write-Step 'OpenSSH-Server'
# Get-WindowsCapability autoloads the Dism module; under -WhatIf its import prints 19 "What if: ... Set Alias" lines.
# Import-Module has no -WhatIf switch, so the preference is off for the import only.
if (Test-IsElevated) { $wiSaved = $WhatIfPreference; $WhatIfPreference = $false; try { Import-Module Dism -ErrorAction SilentlyContinue } finally { $WhatIfPreference = $wiSaved } }
$cap = $null
if (-not (Test-IsElevated)) { Add-Report 'PLAN' 'Windows-Feature OpenSSH.Server prüfen und installieren (das Lesen braucht eine Shell mit Administratorrechten)' }
else { $cap = Get-WindowsCapability -Online -Name 'OpenSSH.Server*' -ErrorAction SilentlyContinue | Select-Object -First 1 }
if (-not (Test-IsElevated)) { }
elseif ($cap -and $cap.State -eq 'Installed') { Add-Report 'OK' "OpenSSH-Server installiert ($($cap.Name))" }
elseif (Get-Service sshd -ErrorAction SilentlyContinue) { Add-Report 'OK' 'OpenSSH-Server vorhanden (Dienst sshd nicht aus dem Windows-Feature, z. B. Microsoft.OpenSSH.Preview; gleiches C:\ProgramData\ssh)' }
elseif (-not $cap) { Add-Report 'MISS' 'dieses Windows bietet das Feature OpenSSH-Server nicht an (verwaltete Update-Quelle?); die IT des Unternehmens fragen oder Microsoft.OpenSSH.Preview mit winget installieren' }
elseif ($PSCmdlet.ShouldProcess($cap.Name, 'Add-WindowsCapability (a few minutes)')) {
    try { Add-WindowsCapability -Online -Name $cap.Name -ErrorAction Stop | Out-Null; Add-Report 'OK' "OpenSSH-Server installiert ($($cap.Name))" }
    catch {
        # 0x800f0954 is the authoritative signal: Windows found no source for the feature (WSUS without optional
        # features). The policy values (Get-FodSource) only make the preflight's guess; the message is in his language.
        $hint = ''
        if ($_.Exception.HResult -eq -2146498220 -or "$($_.Exception.Message)" -match '0x800f0954') { $hint = '; 0x800f0954: die Update-Quelle (WSUS) bietet keine optionalen Features an: die IT des Unternehmens bitten, sie von Windows Update zuzulassen, oder Microsoft.OpenSSH.Preview mit winget installieren (Administrator) und nochmals ausführen' }
        Add-Report 'MISS' "OpenSSH-Server nicht installiert: $($_.Exception.Message)$hint"
    }
}
else { Add-Report 'PLAN' "Windows-Feature $($cap.Name) installieren" }
$svc = Get-Service sshd -ErrorAction SilentlyContinue
if ($svc) {
    if ($svc.StartType -ne 'Automatic' -or $svc.Status -ne 'Running') {
        if ($PSCmdlet.ShouldProcess('sshd', 'StartupType Automatic, start')) { Set-Service sshd -StartupType Automatic; Start-Service sshd; Add-Report 'OK' 'sshd startet automatisch und läuft' } else { Add-Report 'PLAN' 'sshd: automatisch starten, jetzt starten' }
    } else { Add-Report 'OK' 'sshd startet automatisch und läuft' }
} elseif (-not $WhatIfPreference) { Add-Report 'MISS' 'Dienst sshd nach der Installation nicht gefunden' }

# ---------------------------------------------------------------- 2. sshd_config: keys only
Write-Step 'sshd_config: nur Schlüssel'
if (Test-Path $sshdConfig) {
    $r = Read-TextFile $sshdConfig
    $text = $r.Text
    $want = [ordered]@{ PasswordAuthentication = 'no'; PubkeyAuthentication = 'yes' }
    $changed = $false
    foreach ($k in $want.Keys) {
        $rx = "(?m)^\s*$k\s+(\S+)\s*$"
        $m = [regex]::Match($text, $rx)
        if ($m.Success -and $m.Groups[1].Value -eq $want[$k]) { continue }
        if ($m.Success) { $text = [regex]::Replace($text, $rx, "$k $($want[$k])", 1) }
        else { $text = "$k $($want[$k])`r`n" + $text }   # at the top: before any Match block, so it applies globally
        $changed = $true
    }
    $adminGroup = Get-AdminGroupName
    $t2 = Set-SshdAdminGroup $text $adminGroup
    $groupFix = $t2 -ne $text
    if ($groupFix) { $text = $t2; $changed = $true }
    $what = 'PasswordAuthentication no, PubkeyAuthentication yes'; if ($groupFix) { $what += ", Match Group $adminGroup (die Administratorgruppe in der Sprache dieses Windows)" }
    if (-not $changed) { Add-Report 'OK' 'sshd_config schon nur mit Schlüsseln' }
    elseif ($PSCmdlet.ShouldProcess($sshdConfig, $what)) {
        $bak = Backup-Once $sshdConfig "bak-jules-setup-$($script:Today)"
        if (-not $rec.PSObject.Properties['configBackup']) { Set-StateValue $rec 'configBackup' $bak }
        $enc = $r.Encoding; if ($adminGroup -match '[^\x00-\x7F]') { $enc = New-Object Text.UTF8Encoding($false) }   # sshd reads its config as UTF-8
        Write-TextFile $sshdConfig $text $enc
        Restart-Service sshd -ErrorAction SilentlyContinue
        Add-Report 'OK' "sshd_config: $what; sshd neu gestartet (Sicherungskopie $bak)"
    } else { Add-Report 'PLAN' "sshd_config: $what" }
    # Which keys file sshd reads for him, asked of sshd itself (sshd -T evaluates the Match blocks for this user).
    if ((Test-IsElevated) -and -not $WhatIfPreference) {
        $sshUser = $env:USERNAME; if ($env:USERDOMAIN -and $env:USERDOMAIN -ne $env:COMPUTERNAME) { $sshUser = "$env:USERDOMAIN\$env:USERNAME" }
        $sshUser = $sshUser.ToLowerInvariant()
        $sshdExe = Get-SshdExe
        $tq = @{ Code = -1; Out = "sshd.exe nicht gefunden: $sshdExe" }
        if (Test-Path -LiteralPath $sshdExe) { try { $tq = Invoke-Native $sshdExe @('-T', '-C', "user=$sshUser,host=localhost,addr=127.0.0.1") 30 } catch { $tq = @{ Code = -1; Out = "$($_.Exception.Message)" } } }
        $kv = Test-SshdKeysFile $tq.Code $tq.Out (Test-IsAdminMember) $sshUser
        Add-Report $kv[0] $kv[1]
    } elseif ($WhatIfPreference) { Add-Report 'PLAN' 'sshd -T fragen, welche Schlüsseldatei es für Ihr Konto liest' }
} elseif ($WhatIfPreference) { Add-Report 'PLAN' 'sshd_config: PasswordAuthentication no, PubkeyAuthentication yes (die Datei entsteht beim ersten Start von sshd)' }
else { Add-Report 'MISS' "sshd_config nicht gefunden: $sshdConfig" }

# ---------------------------------------------------------------- 3. authorized key
Write-Step 'Zugelassener Schlüssel'
$kf = Get-KeysFile
$haveText = ''; $enc = New-Object Text.UTF8Encoding($false)
if (Test-Path $kf) {
    try { $rr = Read-TextFile $kf; $haveText = $rr.Text; $enc = $rr.Encoding }
    catch { Add-Report 'NOTE' "$kf ist aus dieser Shell nicht lesbar (Berechtigung: nur Administratoren und SYSTEM)" }
}
if ($haveText -match [regex]::Escape($parts[1])) { Add-Report 'OK' "Schlüssel für die Fernwartung schon in $kf" }
elseif ($PSCmdlet.ShouldProcess($kf, "append the key '$label'")) {
    if ($haveText) { Backup-Once $kf "bak-jules-setup-$($script:Today)" | Out-Null }
    $newText = $haveText.TrimEnd(); if ($newText) { $newText += "`r`n" }
    Write-TextFile $kf ($newText + $keyLine + "`r`n") $enc
    if ($kf -eq $adminKeys) {
        & icacls.exe $kf /inheritance:r /grant '*S-1-5-32-544:F' /grant '*S-1-5-18:F' | Out-Null
        Add-Report 'OK' "Schlüssel für die Fernwartung eingetragen in $kf (Berechtigung: Administratoren, SYSTEM)"
    } else { Add-Report 'OK' "Schlüssel für die Fernwartung eingetragen in $kf" }
} else { Add-Report 'PLAN' "den Schlüssel für die Fernwartung in $kf eintragen" }

# ---------------------------------------------------------------- 4. default shell
Write-Step 'Standard-Shell für SSH'
$shellExe = Get-SshShellPath (@(Get-Command pwsh -All -CommandType Application -ErrorAction SilentlyContinue | ForEach-Object { $_.Source }) + (Join-Path $env:ProgramFiles 'PowerShell\7\pwsh.exe'))
$cur = (Get-ItemProperty 'HKLM:\SOFTWARE\OpenSSH' -Name DefaultShell -ErrorAction SilentlyContinue).DefaultShell
if ($cur -eq $shellExe) { Add-Report 'OK' "Standard-Shell für SSH schon $shellExe" }
elseif ($PSCmdlet.ShouldProcess('HKLM:\SOFTWARE\OpenSSH DefaultShell', $shellExe)) {
    if (-not $rec.PSObject.Properties['shellBefore']) { Set-StateValue $rec 'shellBefore' $cur }
    if (-not (Test-Path 'HKLM:\SOFTWARE\OpenSSH')) { New-Item 'HKLM:\SOFTWARE\OpenSSH' -Force | Out-Null }
    New-ItemProperty 'HKLM:\SOFTWARE\OpenSSH' -Name DefaultShell -Value $shellExe -PropertyType String -Force | Out-Null
    Add-Report 'OK' "Standard-Shell für SSH: $shellExe"
} else { Add-Report 'PLAN' "Standard-Shell für SSH: $shellExe" }

# ---------------------------------------------------------------- 5. firewall: Tailscale only
Write-Step 'Firewall: SSH nur aus Tailscale'
if (Get-NetFirewallRule -DisplayName $ruleName -ErrorAction SilentlyContinue) { Add-Report 'OK' "Firewall-Regel vorhanden: $ruleName" }
elseif ($PSCmdlet.ShouldProcess($ruleName, 'allow TCP 22 from 100.64.0.0/10 and fd7a:115c:a1e0::/48')) {
    New-NetFirewallRule -DisplayName $ruleName -Direction Inbound -Protocol TCP -LocalPort 22 -RemoteAddress '100.64.0.0/10', 'fd7a:115c:a1e0::/48' -Action Allow -Profile Any | Out-Null
    Add-Report 'OK' "Firewall-Regel angelegt: $ruleName"
} else { Add-Report 'PLAN' "Firewall-Regel $ruleName (TCP 22 nur von Tailscale-Adressen)" }
$dr = Get-NetFirewallRule -Name $defaultRule -ErrorAction SilentlyContinue
if ($dr -and $dr.Enabled -eq 'True') {
    if ($PSCmdlet.ShouldProcess($defaultRule, 'disable (open to every network)')) {
        if (-not $rec.PSObject.Properties['defaultRuleEnabled']) { Set-StateValue $rec 'defaultRuleEnabled' $true }
        Disable-NetFirewallRule -Name $defaultRule
        Add-Report 'OK' "Firewall-Regel $defaultRule ausgeschaltet (SSH nicht mehr für jedes Netz offen)"
    } else { Add-Report 'PLAN' "Firewall-Regel $defaultRule ausschalten" }
} elseif ($dr) { Add-Report 'OK' "Firewall-Regel $defaultRule schon ausgeschaltet" }

Set-StateValue $state 'support' $rec
Save-SetupState $state

# ---------------------------------------------------------------- 6. Tailscale
if (-not $SkipTailscale) {
    Write-Step 'Tailscale (Ihr Konto)'
    $ts = Get-TailscaleExe
    if (-not $ts) { Add-MissingToolReport 'tailscale' 'die Anmeldung bei Tailscale und die Freigabe' }
    else {
        $st = $null; try { $st = (& $ts status --json 2>$null) -join "`n" | ConvertFrom-Json } catch { }
        if ($st -and $st.BackendState -eq 'Running') { Add-Report 'OK' "Tailscale läuft als $($st.Self.HostName) ($(($st.Self.TailscaleIPs | Select-Object -First 1)))" }
        elseif ($PSCmdlet.ShouldProcess('tailscale', 'up --unattended (browser login with HIS account)')) {
            Write-Host '  Melden Sie sich mit Ihrem eigenen Konto bei Tailscale an: im Browserfenster, das sich öffnet, oder über die Anmelde-URL, die tailscale unten ausgibt.' -ForegroundColor Yellow
            $r = Invoke-NativeLive $ts @('up', '--unattended', '--timeout', '300s')   # shown live: the URL is there while it waits
            $st = $null; try { $st = (& $ts status --json 2>$null) -join "`n" | ConvertFrom-Json } catch { }
            if ($st -and $st.BackendState -eq 'Running') { Add-Report 'OK' "Tailscale läuft als $($st.Self.HostName) ($(($st.Self.TailscaleIPs | Select-Object -First 1)))" }
            else { Add-Report 'MISS' "Tailscale läuft nach 'up' nicht (Zustand $(Get-StatusWord "$($st.BackendState)")): $(($r.Out -split "`n" | Select-Object -Last 1))" }
        } else { Add-Report 'PLAN' 'tailscale up --unattended (Sie melden sich mit Ihrem eigenen Konto an)' }
        if (-not $WhatIfPreference) {
            Start-Process 'https://login.tailscale.com/admin/machines'
            Add-Report 'NOTE' 'jetzt geben SIE diesen Computer frei: Admin-Konsole, dieser Computer, "..." > Share > Jules einladen (E-Mail); Jules nimmt die Einladung an'
        } else { Add-Report 'PLAN' 'die Admin-Konsole von Tailscale für die Freigabe öffnen' }
    }
}

# ---------------------------------------------------------------- check
if (-not $WhatIfPreference -and (Get-Service sshd -ErrorAction SilentlyContinue)) {
    $t = Test-NetConnection -ComputerName localhost -Port 22 -WarningAction SilentlyContinue
    if ($t.TcpTestSucceeded) { Add-Report 'OK' 'Port 22 antwortet lokal' } else { Add-Report 'MISS' 'Port 22 antwortet lokal nicht' }
    $sshdExe = Join-Path $env:SystemRoot 'System32\OpenSSH\sshd.exe'
    if (Test-Path $sshdExe) {
        $eff = (& $sshdExe -T 2>$null) -join "`n"
        if ($eff -match '(?m)^passwordauthentication no') { Add-Report 'OK' 'wirksame sshd-Einstellung: passwordauthentication no' } else { Add-Report 'MISS' 'wirksame sshd-Einstellung lässt noch Passwörter zu' }
    }
}
Write-Summary 'Fernwartung: Zusammenfassung' $start
Write-Host "`nPrüfung durch Jules: ssh $env:USERNAME@<tailscale-ip> hostname   (zurücknehmen: $($p.LauncherName) support aus)" -ForegroundColor DarkYellow
exit (Get-StepExitCode $start)
