# Signing.ps1 - script policy and code signing for jules-setup: what the machine's execution policy, download mark,
# language mode, AppLocker and App Control (WDAC) let our scripts do, and the per-machine code-signing certificate
# that makes them run where a group policy demands signed scripts (AllSigned).
#
# Dot-source it after Common.ps1 in a step (. (Join-Path $PSScriptRoot '..\lib\Signing.ps1')). The launcher also
# dot-sources an installed copy (<vault>\.jules\bin\Signing.ps1) for `js update`; the functions it uses there
# (Get-JulesSigningCert, Set-JulesSignature, Add-MicrosoftPublisherTrust, Update-JulesSignatures) need nothing else.
# Runs in Windows PowerShell 5.1 and PowerShell 7. UTF-8 with BOM: it carries the German report text.
#
# The certificate: "Jules Solutions Setup" (FriendlyName), CN=Jules Solutions Setup (<computer>), created on HIS
# machine by the runbook's signing block (RUNBOOK-pro-setup.md, "Wenn Skripte blockiert sind"): RSA 3072, key not
# exportable, code signing only, Basic Constraints CA=false (it cannot issue certificates, so it cannot vouch for a
# website), trusted in CurrentUser Root and TrustedPublisher (LocalMachine when an admin runs the block). The
# setup never creates it on its own: a group policy AllSigned stops every unsigned script, this toolkit's included,
# so the first signature has to come from commands typed at the prompt.
# Tests point the functions at a test certificate: JULES_SIGNING_NAME (its FriendlyName).

$script:JulesSigningName = 'Jules Solutions Setup'
if ($env:JULES_SIGNING_NAME) { $script:JulesSigningName = $env:JULES_SIGNING_NAME }

function Write-SigningReport([string]$Status, [string]$Text, [string]$Id, [string]$TextKey, [hashtable]$Values, [string]$Kind) {
    # In a setup step: Add-Report (OK, NOTE, MISS, PLAN), with the protocol line's row, key and fill-ins when given; the row
    # is normalized there (ConvertTo-RowId, Common.ps1), so a caller passes a plain string and the launcher needs nothing else.
    # In the launcher: Say (OK, HINWEIS, FEHLT, INFO).
    if (Get-Command Add-Report -ErrorAction SilentlyContinue) { Add-Report $Status $Text -Id $(if ($Id) { ConvertTo-RowId $Id }) -TextKey $TextKey -Values $Values -Kind $Kind; return }
    $word = @{ OK = 'OK'; NOTE = 'HINWEIS'; MISS = 'FEHLT'; PLAN = 'INFO'; SKIP = 'INFO' }[$Status]
    if (Get-Command Say -ErrorAction SilentlyContinue) { Say $word $Text; return }
    Write-Host ('  {0,-8} {1}' -f $word, $Text)
}

# ------------------------------------------------------------------ signature blocks
function Remove-SignatureBlock([string]$Text) {
    # The text without its trailing Authenticode block. Set-AuthenticodeSignature appends one line break and the
    # block after the content; both go, so signed and unsigned copies of one script compare equal.
    if (-not $Text) { return $Text }
    $i = $Text.LastIndexOf('# SIG # Begin signature block')
    if ($i -lt 0 -or $Text.Substring($i) -notmatch '# SIG # End signature block\s*$') { return $Text }
    $head = $Text.Substring(0, $i)
    if ($head.EndsWith("`r`n")) { $head = $head.Substring(0, $head.Length - 2) } elseif ($head.EndsWith("`n")) { $head = $head.Substring(0, $head.Length - 1) }
    return $head
}

function Clear-StaleSignatureBlock([string]$Path) {
    # Before re-signing a changed file: every old signature block goes, wherever it sits. A line appended after the
    # block leaves it in the middle, where Set-AuthenticodeSignature refuses the file. The file keeps its encoding.
    $bytes = [IO.File]::ReadAllBytes($Path)
    $enc = New-Object Text.UTF8Encoding($false); $skip = 0
    if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) { $enc = New-Object Text.UTF8Encoding($true); $skip = 3 }
    elseif ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFF -and $bytes[1] -eq 0xFE) { $enc = [Text.Encoding]::Unicode; $skip = 2 }
    $text = $enc.GetString($bytes, $skip, $bytes.Length - $skip)
    if ($text -notmatch '# SIG # Begin signature block') { return }
    $clean = [regex]::Replace($text, '(?ms)(\r?\n)?# SIG # Begin signature block\r?\n.*?# SIG # End signature block[ \t]*(\r?\n)?', "`r`n")
    $clean = $clean.TrimEnd("`r", "`n") + "`r`n"
    [IO.File]::WriteAllText($Path, $clean, $enc)
}

# ------------------------------------------------------------------ the per-machine certificate
function Get-JulesSigningCert {
    # Our code-signing certificate in CurrentUser\My: the newest one with our FriendlyName, its private key present,
    # not expired. $null when there is none (then signing is off and nothing here changes any file).
    $now = Get-Date
    $all = @(Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert -ErrorAction SilentlyContinue | Where-Object { $_.FriendlyName -eq $script:JulesSigningName -and $_.HasPrivateKey -and $_.NotAfter -gt $now })
    if (-not $all.Count) { return $null }
    return ($all | Sort-Object NotAfter -Descending | Select-Object -First 1)
}

function Test-JulesCertTrusted($Certificate) {
    # Trusted for AllSigned: in Root (the chain ends in a trusted root) and in TrustedPublisher (no prompt, so the
    # scheduled backup runs unattended). The CurrentUser views include the LocalMachine stores.
    if (-not $Certificate) { return $false }
    $t = $Certificate.Thumbprint
    $root = [bool](Get-ChildItem Cert:\CurrentUser\Root -ErrorAction SilentlyContinue | Where-Object { $_.Thumbprint -eq $t })
    $pub = [bool](Get-ChildItem Cert:\CurrentUser\TrustedPublisher -ErrorAction SilentlyContinue | Where-Object { $_.Thumbprint -eq $t })
    return ($root -and $pub)
}

function Set-JulesSignature {
    # Signs each file with our certificate when it is unsigned, or signed by us and changed since. A file signed by
    # someone else is never re-signed (reported). Returns the files it signed (call it inside @()).
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string[]]$Path, $Certificate)
    $signed = @()
    if (-not $Certificate) { return $signed }
    foreach ($f in @($Path | Where-Object { $_ })) {
        if (-not (Test-Path -LiteralPath $f -PathType Leaf)) { continue }
        if ((Get-Item -LiteralPath $f).Length -lt 4) { continue }   # Authenticode needs 4 bytes; an empty file runs nothing
        $s = Get-AuthenticodeSignature -LiteralPath $f
        $ours = $s.SignerCertificate -and $s.SignerCertificate.Thumbprint -eq $Certificate.Thumbprint
        if ($ours -and $s.Status -eq 'Valid') { continue }
        if ($s.SignerCertificate -and -not $ours) {
            Write-SigningReport 'NOTE' "von «$($s.SignerCertificate.Subject)» signiert ($($s.Status)), nicht neu signiert: $f"
            continue
        }
        if ($ours -and $s.Status -ne 'HashMismatch') {
            # ours, intact, but not Valid: the certificate itself is not trusted here; re-signing would not help
            Write-SigningReport 'NOTE' "mit unserem Zertifikat signiert, aber dieser PC vertraut ihm nicht ($($s.Status)): $f"
            continue
        }
        if (-not $PSCmdlet.ShouldProcess($f, 'sign with the per-machine certificate')) { Write-SigningReport 'PLAN' "signieren: $f" -Id "signatur-$(Split-Path $f -Leaf)"; continue }
        Clear-StaleSignatureBlock $f
        $r = Set-AuthenticodeSignature -LiteralPath $f -Certificate $Certificate -HashAlgorithm SHA256
        if ($r.Status -eq 'Valid') { $signed += $f; Write-SigningReport 'OK' "signiert: $f" -Id "signatur-$(Split-Path $f -Leaf)" }
        elseif ($r.SignerCertificate) { $signed += $f; Write-SigningReport 'NOTE' "signiert, aber noch nicht vertraut ($($r.Status)): $f" }
        else { Write-SigningReport 'MISS' "nicht signiert: $f ($($r.StatusMessage))" }
    }
    return $signed
}

function Test-CertInStore([string]$Name, [string]$Location, [string]$Thumbprint) {
    # Whether a store lists the certificate (read-only; any user may read LocalMachine stores).
    $st = New-Object Security.Cryptography.X509Certificates.X509Store($Name, $Location)
    try { $st.Open('ReadOnly'); return (@($st.Certificates | Where-Object { $_.Thumbprint -eq $Thumbprint }).Count -gt 0) }
    catch { return $false }
    finally { $st.Close() }
}

function Remove-JulesSigningCert {
    # Removes our certificate from TrustedPublisher, Root (Windows asks to confirm) and My, its private key with it.
    # LocalMachine copies only from an elevated shell.
    [CmdletBinding(SupportsShouldProcess = $true)]
    param($Certificate)
    if (-not $Certificate) { Write-SigningReport 'OK' 'kein Signatur-Zertifikat von jules-setup vorhanden' -Id 'signatur'; return }
    $t = $Certificate.Thumbprint
    if (-not $PSCmdlet.ShouldProcess("certificate $t", 'remove from TrustedPublisher, Root and My, delete the key')) { Write-SigningReport 'PLAN' "Signatur-Zertifikat $t entfernen (Windows fragt beim Stammzertifikat nach)" -Id 'signatur'; return }
    # LocalMachine first: CurrentUser's view of TrustedPublisher and Root also lists the LocalMachine copies, and
    # removing one of those through CurrentUser is refused ("Access is denied"), elevated or not (VM 106, case B).
    $locs = @()
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    if ((New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { $locs += 'LocalMachine' }
    $locs += 'CurrentUser'
    foreach ($loc in $locs) {
        foreach ($name in 'TrustedPublisher', 'Root') {
            $st = New-Object Security.Cryptography.X509Certificates.X509Store($name, $loc)
            try {
                $st.Open('ReadWrite')
                foreach ($c in @($st.Certificates | Where-Object { $_.Thumbprint -eq $t })) { $st.Remove($c); Write-SigningReport 'OK' "entfernt aus $loc\${name}: $t" -Kind 'change' -Id "signatur-$loc-$name" }
            } catch {
                if ($loc -eq 'CurrentUser' -and (Test-CertInStore $name 'LocalMachine' $t)) { Write-SigningReport 'MISS' "noch in LocalMachine\${name}: $t (Fall B: nur in einem Fenster als Administrator zu entfernen)" }
                else { Write-SigningReport 'MISS' "nicht entfernt aus $loc\${name}: $($_.Exception.Message)" }
            }
            finally { $st.Close() }
        }
    }
    try {
        $rsa = [Security.Cryptography.X509Certificates.RSACertificateExtensions]::GetRSAPrivateKey($Certificate)
        if ($rsa -is [Security.Cryptography.RSACng]) { $rsa.Key.Delete() }
        elseif ($rsa -is [Security.Cryptography.RSACryptoServiceProvider]) { $rsa.PersistKeyInCsp = $false; $rsa.Clear() }
    } catch { Write-SigningReport 'NOTE' "privater Schlüssel nicht gelöscht: $($_.Exception.Message)" }
    $st = New-Object Security.Cryptography.X509Certificates.X509Store('My', 'CurrentUser')
    try { $st.Open('ReadWrite'); foreach ($c in @($st.Certificates | Where-Object { $_.Thumbprint -eq $t })) { $st.Remove($c) }; Write-SigningReport 'OK' "Signatur-Zertifikat und Schlüssel entfernt: $t" -Kind 'change' -Id 'signatur' }
    catch { Write-SigningReport 'MISS' "Zertifikat nicht aus CurrentUser\My entfernt: $($_.Exception.Message)" }
    finally { $st.Close() }
}

# ------------------------------------------------------------------ Microsoft as a trusted publisher (PowerShell 7, PSReadLine)
function Get-Pwsh7Home {
    # PowerShell 7's own folder ($PSHOME), asked of pwsh itself. The pwsh on PATH can be an app alias: winget installs
    # 7.7 as an MSIX package, so %LOCALAPPDATA%\Microsoft\WindowsApps\pwsh.exe points into
    # C:\Program Files\WindowsApps\Microsoft.PowerShell_<version>_..., where its module files are (VM 106).
    $pw = Get-Command pwsh -ErrorAction SilentlyContinue
    if (-not $pw) { return $null }
    $h = $null
    try { $h = @(& $pw.Source -NoProfile -NonInteractive -Command '$PSHOME' 2>$null | Where-Object { $_ })[0] } catch { }
    if ($h -and (Test-Path -LiteralPath $h)) { return "$h" }
    return (Split-Path $pw.Source)
}

function Get-MicrosoftSignerCerts {
    # The certificates that sign PowerShell 7's own module files and the PSReadLine we install. Under AllSigned,
    # PowerShell 7 refuses to load its own modules (even Get-ExecutionPolicy) until their publisher is trusted:
    # interactively it asks ("Do you want to run software from this untrusted publisher?"), unattended it fails.
    # Windows PowerShell 5.1's own modules are catalog-signed by Windows and need nothing.
    $dirs = @()
    $home7 = Get-Pwsh7Home
    if ($home7) { $dirs += $home7 }
    $docs = [Environment]::GetFolderPath('MyDocuments')
    $dirs += @((Join-Path $docs 'WindowsPowerShell\Modules\PSReadLine'), (Join-Path $docs 'PowerShell\Modules\PSReadLine'), (Join-Path $env:ProgramFiles 'WindowsPowerShell\Modules\PSReadLine'))
    $seen = @{}
    foreach ($d in $dirs) {
        if (-not (Test-Path -LiteralPath $d)) { continue }
        # -Include is ignored with -LiteralPath in Windows PowerShell 5.1: filter by extension
        foreach ($f in @(Get-ChildItem -LiteralPath $d -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Extension -in '.ps1xml', '.psd1', '.psm1', '.ps1' })) {
            $s = Get-AuthenticodeSignature -LiteralPath $f.FullName
            if ($s.Status -ne 'Valid' -or "$($s.SignatureType)" -ne 'Authenticode' -or -not $s.SignerCertificate) { continue }
            if ($s.SignerCertificate.Subject -notlike 'CN=Microsoft Corporation, O=Microsoft Corporation,*') { continue }
            $seen[$s.SignerCertificate.Thumbprint] = $s.SignerCertificate
        }
    }
    return @($seen.Values)
}

function Add-MicrosoftPublisherTrust {
    # Adds the Microsoft signers found by Get-MicrosoftSignerCerts to CurrentUser\TrustedPublisher: what answering
    # "[A] Always run" at PowerShell's prompt does, once, before the call needs it. Returns the thumbprints it added
    # (setup-state.json records them; -Uninstall of step 60 removes exactly those).
    [CmdletBinding(SupportsShouldProcess = $true)]
    param()
    $added = @()
    $have = @{}
    foreach ($c in @(Get-ChildItem Cert:\CurrentUser\TrustedPublisher -ErrorAction SilentlyContinue)) { $have[$c.Thumbprint] = $true }
    $want = @(Get-MicrosoftSignerCerts | Where-Object { -not $have[$_.Thumbprint] })
    if (-not $want.Count) { Write-SigningReport 'OK' 'Microsoft (PowerShell 7, PSReadLine) ist schon vertrauenswürdiger Herausgeber' -Id 'signatur-microsoft'; return $added }
    if (-not $PSCmdlet.ShouldProcess('CurrentUser\TrustedPublisher', "add $($want.Count) Microsoft signing certificate(s)")) { Write-SigningReport 'PLAN' "Microsoft als Herausgeber eintragen ($($want.Count) Zertifikate von PowerShell 7 und PSReadLine)" -Id 'signatur-microsoft'; return $added }
    $st = New-Object Security.Cryptography.X509Certificates.X509Store('TrustedPublisher', 'CurrentUser')
    try {
        $st.Open('ReadWrite')
        foreach ($c in $want) { $st.Add($c); $added += $c.Thumbprint }
        Write-SigningReport 'OK' "Microsoft als vertrauenswürdiger Herausgeber eingetragen ($($added.Count) Zertifikate von PowerShell 7 und PSReadLine)" -Id 'signatur-microsoft'
    } catch { Write-SigningReport 'MISS' "Microsoft nicht eingetragen: $($_.Exception.Message)" }
    finally { $st.Close() }
    return $added
}

function Remove-MicrosoftPublisherTrust {
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string[]]$Thumbprint)
    $Thumbprint = @($Thumbprint | Where-Object { $_ })
    if (-not $Thumbprint.Count) { return }
    if (-not $PSCmdlet.ShouldProcess('CurrentUser\TrustedPublisher', "remove $($Thumbprint.Count) Microsoft certificate(s) added by jules-setup")) { Write-SigningReport 'PLAN' "Microsoft-Einträge entfernen ($($Thumbprint.Count))" -Id 'signatur-microsoft'; return }
    $st = New-Object Security.Cryptography.X509Certificates.X509Store('TrustedPublisher', 'CurrentUser')
    try {
        $st.Open('ReadWrite')
        $n = 0
        foreach ($c in @($st.Certificates | Where-Object { $Thumbprint -contains $_.Thumbprint })) { $st.Remove($c); $n++ }
        if ($n) { Write-SigningReport 'OK' "Microsoft-Einträge von jules-setup entfernt ($n)" -Kind 'change' -Id 'signatur-microsoft' }
        else { Write-SigningReport 'OK' 'Microsoft-Einträge von jules-setup schon weg' -Id 'signatur-microsoft' }
    } catch { Write-SigningReport 'MISS' "Microsoft-Einträge nicht entfernt: $($_.Exception.Message)" }
    finally { $st.Close() }
}

function Add-SigningStateEntries([string[]]$Thumbprint) {
    # The launcher has no setup library: it merges the Microsoft entries `js update` added into setup-state.json
    # itself, so step 60's -Uninstall removes those too. (A setup step keeps its state in memory: step 60 records
    # through Set-StateValue instead.)
    $p = $env:JULES_SETUP_STATE; if (-not $p) { $p = Join-Path $env:LOCALAPPDATA 'JulesSolutions\setup-state.json' }
    try {
        $s = [pscustomobject]@{ version = 1 }
        if (Test-Path -LiteralPath $p) { $s = [IO.File]::ReadAllText($p) | ConvertFrom-Json }
        if (-not $s.PSObject.Properties['signing'] -or -not $s.signing) { $s | Add-Member -Force -NotePropertyName signing -NotePropertyValue ([pscustomobject]@{ msPublishers = @() }) }
        $s.signing.msPublishers = @(@($s.signing.msPublishers) + $Thumbprint | Where-Object { $_ } | Select-Object -Unique)
        [IO.File]::WriteAllText($p, ($s | ConvertTo-Json -Depth 32), (New-Object Text.UTF8Encoding($false)))
    } catch { Write-SigningReport 'NOTE' "setup-state.json nicht ergänzt: $($_.Exception.Message)" }
}

# ------------------------------------------------------------------ the scripts we install, and js update
function Get-JulesScriptFiles([string]$Vault, [string[]]$ProfilePath) {
    # Every script this toolkit installs: <vault>\.jules\**\*.ps1 (launcher, theme, Signing.ps1 and what other
    # commands add there) and each edition's $PROFILE that carries our block (-ProfilePath: copies, for tests).
    $files = @()
    $j = Join-Path $Vault '.jules'
    if (Test-Path -LiteralPath $j) { $files += @(Get-ChildItem -LiteralPath $j -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Extension -in '.ps1', '.psm1' } | ForEach-Object { $_.FullName }) }
    $docs = [Environment]::GetFolderPath('MyDocuments')
    if (-not $ProfilePath) { $ProfilePath = @((Join-Path $docs 'WindowsPowerShell\Microsoft.PowerShell_profile.ps1'), (Join-Path $docs 'PowerShell\Microsoft.PowerShell_profile.ps1')) }
    foreach ($pf in $ProfilePath) {
        if ((Test-Path -LiteralPath $pf) -and (Select-String -LiteralPath $pf -SimpleMatch '# >>> Jules Solutions terminal' -Quiet)) { $files += $pf }
    }
    return $files
}

function Update-JulesSignatures {
    # For `js update` and every command that writes a script: signs what is unsigned or changed since we signed it,
    # and trusts the Microsoft signers of a PowerShell 7 that an update brought. Does nothing without our certificate.
    # -Ask: list the files and ask before signing (a changed launcher should be a change he or Claude made).
    param([string]$Vault, [switch]$Ask, [string[]]$ProfilePath)
    $cert = Get-JulesSigningCert
    if (-not $cert) { return 0 }
    $files = @(Get-JulesScriptFiles $Vault $ProfilePath)
    $todo = @($files | Where-Object {
        $s = Get-AuthenticodeSignature -LiteralPath $_
        $s.Status -eq 'NotSigned' -or ($s.Status -eq 'HashMismatch' -and $s.SignerCertificate -and $s.SignerCertificate.Thumbprint -eq $cert.Thumbprint)
    })
    if ($todo.Count) {
        foreach ($f in $todo) { Write-SigningReport 'NOTE' "neu oder geändert, ohne gültige Signatur: $f" }
        $go = $true
        if ($Ask) { $go = (Read-Host '  Diese Skripte mit dem Zertifikat dieses PCs signieren? Nur, wenn Sie oder Claude sie geändert haben. [j/n]') -match '^[jJyY]' }
        if ($go) { [void](Set-JulesSignature -Path $todo -Certificate $cert) } else { Write-SigningReport 'NOTE' 'nicht signiert: unter AllSigned laufen diese Skripte nicht' }
    } else { Write-SigningReport 'OK' "Signaturen in Ordnung ($($files.Count) Skripte)" -Id 'signatur' }
    $added = @(Add-MicrosoftPublisherTrust)
    if ($added.Count) { Add-SigningStateEntries $added }
    if ($cert.NotAfter -lt (Get-Date).AddDays(60)) { Write-SigningReport 'NOTE' ("Signatur-Zertifikat läuft am {0:dd.MM.yyyy} ab: Jules Solutions erneuert es" -f $cert.NotAfter) }
    return 0
}

# ------------------------------------------------------------------ the download mark (Mark of the Web)
function Get-DownloadMarkedFiles([string]$Root) {
    # Files under $Root that carry the download mark (an NTFS stream Zone.Identifier). RemoteSigned refuses such a
    # script unless it is signed; Unblock-File removes the mark.
    if (-not (Test-Path -LiteralPath $Root)) { return }
    return @(Get-ChildItem -LiteralPath $Root -Recurse -File -Force -ErrorAction SilentlyContinue | Where-Object { Get-Item -LiteralPath $_.FullName -Stream Zone.Identifier -ErrorAction SilentlyContinue })
}

# ------------------------------------------------------------------ what the policies let our scripts do
function Invoke-PsEdition([string]$Exe, [string]$Command, [string]$File, [int]$TimeoutSec = 60) {
    # Runs a command or a script file in a fresh process of that edition, no profile, non-interactive. A script
    # runs the way our launcher and the scheduled task run it (-ExecutionPolicy Bypass, which a group policy
    # overrides). Returns @{ Code; Out }. Windows PowerShell gets its own module path.
    $saved = $env:PSModulePath
    try {
        if ($Exe -like '*WindowsPowerShell*') { $env:PSModulePath = [IO.Path]::Combine([Environment]::GetFolderPath('MyDocuments'), 'WindowsPowerShell\Modules') + ';' + [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine') }
        else { $env:PSModulePath = $null }
        $psi = New-Object Diagnostics.ProcessStartInfo
        $psi.FileName = $Exe
        if ($File) { $psi.Arguments = "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File `"$File`"" }
        else { $psi.Arguments = '-NoProfile -NonInteractive -EncodedCommand ' + [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($Command)) }
        $psi.UseShellExecute = $false; $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true; $psi.CreateNoWindow = $true
        $proc = [Diagnostics.Process]::Start($psi)
        $o = $proc.StandardOutput.ReadToEndAsync(); $e = $proc.StandardError.ReadToEndAsync()
        if (-not $proc.WaitForExit($TimeoutSec * 1000)) { try { $proc.Kill() } catch { }; return @{ Code = -999; Out = "Zeitüberschreitung nach $TimeoutSec s" } }
        return @{ Code = $proc.ExitCode; Out = ($o.Result + $e.Result).Trim() }
    }
    catch { return @{ Code = -1; Out = $_.Exception.Message } }
    finally { $env:PSModulePath = $saved }
}

function Get-RegistryPolicy([string]$Edition) {
    # The group policy for scripts as the registry holds it (MachinePolicy from HKLM, UserPolicy from HKCU), for when
    # the edition cannot run Get-ExecutionPolicy itself. Windows PowerShell's policy does not reach PowerShell 7: only
    # its own PowerShellCore policy does, which can defer to Windows PowerShell's (UseWindowsPowerShellPolicySetting).
    $r = [ordered]@{ MachinePolicy = 'Undefined'; UserPolicy = 'Undefined' }
    foreach ($pair in @(@('MachinePolicy', 'HKLM:'), @('UserPolicy', 'HKCU:'))) {
        $key = "$($pair[1])\SOFTWARE\Policies\Microsoft\Windows\PowerShell"
        if ($Edition -eq '7') {
            $core = Get-ItemProperty "$($pair[1])\SOFTWARE\Policies\Microsoft\PowerShellCore" -ErrorAction SilentlyContinue
            if (-not $core) { continue }
            if ($core.UseWindowsPowerShellPolicySetting -ne 1) { $key = "$($pair[1])\SOFTWARE\Policies\Microsoft\PowerShellCore" }
        }
        $v = Get-ItemProperty $key -ErrorAction SilentlyContinue
        if ($v -and $null -ne $v.EnableScripts) {
            if ($v.EnableScripts -eq 0) { $r[$pair[0]] = 'Restricted' } elseif ($v.ExecutionPolicy) { $r[$pair[0]] = "$($v.ExecutionPolicy)" }
        }
    }
    return $r
}

function Get-ScriptPolicyFacts {
    # Everything that decides whether our scripts run here, read-only apart from one probe script in %TEMP%
    # (-Probe; written, run, removed). -BundleRoot: where to count download-marked files.
    param([string]$BundleRoot, [switch]$Probe)
    $f = [ordered]@{}
    $editions = @()
    $ps51 = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    if (Test-Path $ps51) { $editions += [pscustomobject]@{ Edition = '5'; Name = 'Windows PowerShell 5.1'; Exe = $ps51 } }
    $pw = Get-Command pwsh -ErrorAction SilentlyContinue
    if ($pw) { $editions += [pscustomobject]@{ Edition = '7'; Name = 'PowerShell 7'; Exe = $pw.Source } }
    $probeFile = $null
    if ($Probe) {
        $probeFile = Join-Path $env:TEMP ("jules-setup-probe-{0}.ps1" -f ([guid]::NewGuid().ToString('N').Substring(0, 8)))
        [IO.File]::WriteAllText($probeFile, "# jules-setup probe: which language mode does a script from a user folder get?`r`n`$ExecutionContext.SessionState.LanguageMode`r`n", (New-Object Text.ASCIIEncoding))
    }
    $cert = Get-JulesSigningCert
    $list = @()
    foreach ($e in $editions) {
        $x = [ordered]@{ Edition = $e.Edition; Name = $e.Name; Exe = $e.Exe; Scopes = [ordered]@{}; ListRead = $false }
        $r = Invoke-PsEdition $e.Exe 'Get-ExecutionPolicy -List | ForEach-Object { "{0}={1}" -f $_.Scope, $_.ExecutionPolicy }'
        foreach ($line in ($r.Out -split "`r?`n")) { if ($line -match '^(MachinePolicy|UserPolicy|Process|CurrentUser|LocalMachine)=(\w+)$') { $x.Scopes[$Matches[1]] = $Matches[2] } }
        $x.ListRead = $x.Scopes.Count -ge 5
        if (-not $x.ListRead) {
            $reg = Get-RegistryPolicy $e.Edition
            $x.Scopes = [ordered]@{ MachinePolicy = $reg.MachinePolicy; UserPolicy = $reg.UserPolicy; Process = '?'; CurrentUser = '?'; LocalMachine = '?' }
            $x.ListError = (($r.Out -split "`r?`n") | Where-Object { $_ } | Select-Object -First 1)
        }
        $x.Gpo = $null; $x.GpoScope = $null
        foreach ($s in 'MachinePolicy', 'UserPolicy') { if (-not $x.Gpo -and $x.Scopes[$s] -and $x.Scopes[$s] -ne 'Undefined') { $x.Gpo = $x.Scopes[$s]; $x.GpoScope = $s } }
        # a terminal's profile runs under the first defined of these; a process started with -ExecutionPolicy Bypass
        # (launcher shim, scheduled task, setup steps) under the group policy if there is one, else Bypass
        $x.ProfilePolicy = 'Restricted'
        foreach ($s in 'MachinePolicy', 'UserPolicy', 'CurrentUser', 'LocalMachine') { if ($x.Scopes[$s] -and $x.Scopes[$s] -notin 'Undefined', '?') { $x.ProfilePolicy = $x.Scopes[$s]; break } }
        if ($x.Gpo) { $x.ProfilePolicy = $x.Gpo }
        $x.LauncherPolicy = 'Bypass'; if ($x.Gpo) { $x.LauncherPolicy = $x.Gpo }
        $lm = Invoke-PsEdition $e.Exe '$ExecutionContext.SessionState.LanguageMode'
        $x.SessionLanguage = (($lm.Out -split "`r?`n") | Where-Object { $_ -match 'Language' } | Select-Object -First 1)
        if (-not $x.SessionLanguage) { $x.SessionLanguage = "unbekannt ($($lm.Out))" }
        if ($probeFile) {
            $pr = Invoke-PsEdition $e.Exe -File $probeFile
            $x.Probe = Get-ProbeResult $pr.Out
            if ($x.Probe -eq 'refused-unsigned' -and $cert) {
                [void](Set-AuthenticodeSignature -LiteralPath $probeFile -Certificate $cert -HashAlgorithm SHA256)
                $pr = Invoke-PsEdition $e.Exe -File $probeFile
                $x.ProbeSigned = Get-ProbeResult $pr.Out
            }
        } else { $x.Probe = 'skipped' }
        $list += [pscustomobject]$x
    }
    if ($probeFile -and (Test-Path $probeFile)) { Remove-Item -LiteralPath $probeFile -Force }
    $f.Editions = $list
    $f.Marked = @()
    if ($BundleRoot) { $m = Get-DownloadMarkedFiles $BundleRoot; $f.Marked = @($m | ForEach-Object { $_.FullName.Substring($BundleRoot.Length).TrimStart('\') }) }
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    $f.Elevated = (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    $f.AdminMember = [bool]((& "$env:SystemRoot\System32\whoami.exe" /groups 2>$null) -match 'S-1-5-32-544')
    $f.ThisLanguage = "$($ExecutionContext.SessionState.LanguageMode)"
    $f.Lockdown = [Environment]::GetEnvironmentVariable('__PSLockdownPolicy', 'Machine')
    $al = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\SrpV2\Script' -ErrorAction SilentlyContinue
    $f.AppLockerScript = 'none'
    if ($al -and $null -ne $al.EnforcementMode) { $f.AppLockerScript = @{ 0 = 'audit'; 1 = 'enforced' }[[int]$al.EnforcementMode]; if (-not $f.AppLockerScript) { $f.AppLockerScript = "mode $($al.EnforcementMode)" } }
    elseif ($al) { $f.AppLockerScript = 'rules' }
    $svc = Get-Service AppIDSvc -ErrorAction SilentlyContinue
    $f.AppIdSvc = if ($svc) { "$($svc.Status)" } else { 'missing' }
    $f.Wdac = 'unknown'
    try {
        $dg = Get-CimInstance -Namespace root\Microsoft\Windows\DeviceGuard -ClassName Win32_DeviceGuard -ErrorAction Stop
        $f.Wdac = @{ 0 = 'off'; 1 = 'audit'; 2 = 'enforced' }[[int]$dg.UsermodeCodeIntegrityPolicyEnforcementStatus]
    } catch { }
    $pr = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\SystemCertificates\Root\ProtectedRoots' -ErrorAction SilentlyContinue
    $f.UserRootsDisabled = [bool]($pr -and $null -ne $pr.Flags -and ([int]$pr.Flags -band 1))   # CERT_PROT_ROOT_DISABLE_CURRENT_USER_FLAG
    $f.PublisherTrust = 'user'
    foreach ($k in 'HKLM:\SOFTWARE\Policies\Microsoft\SystemCertificates\TrustedPublisher\Safer', 'HKLM:\SOFTWARE\Microsoft\SystemCertificates\TrustedPublisher\Safer') {
        $v = Get-ItemProperty $k -ErrorAction SilentlyContinue
        if ($v -and $null -ne $v.AuthenticodeFlags) { $f.PublisherTrust = @{ 0 = 'user'; 1 = 'admin'; 2 = 'enterprise' }[([int]$v.AuthenticodeFlags -band 3)]; break }
    }
    $f.Cert = $cert
    $f.CertTrusted = Test-JulesCertTrusted $cert
    return $f
}

function Get-ProbeResult([string]$Out) {
    if ($Out -match '(?m)^FullLanguage\s*$') { return 'FullLanguage' }
    if ($Out -match '(?m)^ConstrainedLanguage\s*$') { return 'ConstrainedLanguage' }
    if ($Out -match 'not digitally signed|nicht digital signiert') { return 'refused-unsigned' }
    if ($Out -match 'not trusted|nicht vertrauensw|untrusted publisher') { return 'refused-untrusted' }
    if ($Out -match 'disabled on this system|deaktiviert') { return 'refused-restricted' }
    if ($Out -match 'blocked by group policy|Gruppenrichtlinie blockiert') { return 'blocked' }
    return "unknown: $(($Out -split "`r?`n" | Where-Object { $_ } | Select-Object -First 1))"
}

function Write-ScriptPolicyReport($Facts) {
    # The facts in plain German, then what will and will not work. Returns the case: 'open', 'signed', 'needs-signing',
    # 'needs-admin' or 'blocked' (nothing of ours can run; RUNBOOK "Wenn nichts läuft").
    $rank = @{ open = 0; signed = 1; 'needs-signing' = 2; 'needs-admin' = 3; blocked = 4 }
    $st = @{ case = 'open' }
    $worst = { param($c) if ($rank[$c] -gt $rank[$st.case]) { $st.case = $c } }   # $st is a reference: the block updates it
    $words = @{ AllSigned = 'nur signierte Skripte'; RemoteSigned = 'lokale Skripte, heruntergeladene nur signiert'; Restricted = 'keine Skripte'; Unrestricted = 'alle Skripte (fragt bei heruntergeladenen)'; Bypass = 'alle Skripte'; Undefined = 'nicht gesetzt' }
    foreach ($e in $Facts.Editions) {
        $scopes = ($e.Scopes.Keys | ForEach-Object { "$_=$($e.Scopes[$_])" }) -join ', '
        if (-not $e.ListRead) { Write-SigningReport 'NOTE' "$($e.Name): Get-ExecutionPolicy läuft nicht ($($e.ListError)); aus der Registry: $scopes" }
        else { Write-SigningReport 'OK' "$($e.Name): Richtlinie $scopes" -Id "skripte-$($e.Name)-richtlinie" }
        if ($e.Gpo) { Write-SigningReport 'NOTE' "$($e.Name): per Gruppenrichtlinie ($($e.GpoScope)) gilt $($e.Gpo): $($words[$e.Gpo]); -ExecutionPolicy Bypass hebt das nicht auf" }
        $lang = "$($e.SessionLanguage)"
        if ($lang -match 'Constrained') { Write-SigningReport 'MISS' "$($e.Name): eingeschränkter Sprachmodus in einer neuen Sitzung ($lang): AppLocker oder App Control sperrt Skripte"; & $worst 'blocked' }
        if ($e.Probe -eq 'ConstrainedLanguage') { Write-SigningReport 'MISS' "$($e.Name): ein Skript aus einem Benutzerordner läuft nur eingeschränkt (ConstrainedLanguage): unsere Skripte scheitern daran"; & $worst 'blocked' }
        elseif ($e.Probe -eq 'FullLanguage') { Write-SigningReport 'OK' "$($e.Name): Test-Skript aus %TEMP% läuft voll (FullLanguage)" -Id "skripte-$($e.Name)-test" }
        elseif ($e.Probe -eq 'skipped') { Write-SigningReport 'SKIP' "$($e.Name): Test-Skript nicht ausgeführt (-WhatIf)" }
        elseif ($e.Probe -eq 'refused-restricted') { Write-SigningReport 'MISS' "$($e.Name): Test-Skript abgelehnt: Skripte sind ganz gesperrt"; & $worst 'blocked' }
        elseif ($e.Probe -like 'refused-*') {
            if ($e.ProbeSigned -eq 'FullLanguage') { Write-SigningReport 'OK' "$($e.Name): unsigniertes Test-Skript abgelehnt, signiert läuft es (FullLanguage)" -Id "skripte-$($e.Name)-test" }
            else { Write-SigningReport 'NOTE' "$($e.Name): unsigniertes Test-Skript abgelehnt ($($e.Probe))$(if ($e.ProbeSigned) { ", signiert: $($e.ProbeSigned)" })" }
        }
        else { Write-SigningReport 'NOTE' "$($e.Name): Test-Skript: $($e.Probe)" }
        switch ("$($e.Gpo)") {
            'Restricted' { Write-SigningReport 'MISS' "$($e.Name): Skripte per Gruppenrichtlinie verboten, auch signierte: nur wer den PC verwaltet, kann das ändern"; & $worst 'blocked' }
            'AllSigned' {
                if ($Facts.Cert -and $Facts.CertTrusted) { Write-SigningReport 'OK' "$($e.Name): unsere Skripte tragen die Signatur dieses PCs ($($Facts.Cert.Subject)) und laufen" -Id "skripte-$($e.Name)-lauf"; & $worst 'signed' }
                elseif ($Facts.Cert) { Write-SigningReport 'MISS' "$($e.Name): Signatur-Zertifikat vorhanden, aber nicht vertraut (Stammzertifikat oder vertrauenswürdiger Herausgeber fehlt)"; & $worst 'needs-signing' }
                else { Write-SigningReport 'MISS' "$($e.Name): noch kein Signatur-Zertifikat: Runbook, «Wenn Skripte blockiert sind», Fall A"; & $worst 'needs-signing' }
            }
            'RemoteSigned' {
                if ($Facts.Marked.Count) { Write-SigningReport 'NOTE' "$($e.Name): RemoteSigned per Gruppenrichtlinie und $($Facts.Marked.Count) Dateien mit Download-Markierung: Invoke-ProSetup entfernt sie (Unblock-File)" }
                else { Write-SigningReport 'OK' "$($e.Name): RemoteSigned per Gruppenrichtlinie; keine Datei mit Download-Markierung, alles läuft" -Id "skripte-$($e.Name)-lauf" }
            }
            '' {
                if ($e.ProfilePolicy -in 'RemoteSigned', 'Unrestricted', 'Bypass') { Write-SigningReport 'OK' "$($e.Name): keine Gruppenrichtlinie; Profil und Launcher laufen ($($e.ProfilePolicy))" -Id "skripte-$($e.Name)-lauf" }
                else { Write-SigningReport 'NOTE' "$($e.Name): keine Gruppenrichtlinie, Profil-Richtlinie $($e.ProfilePolicy): Schritt 10 setzt CurrentUser auf RemoteSigned" }
            }
        }
    }
    if ($Facts.Marked.Count) { Write-SigningReport 'NOTE' "Download-Markierung auf $($Facts.Marked.Count) Dateien des Pakets (z. B. $($Facts.Marked[0])): Get-ChildItem -Recurse -File | Unblock-File" }
    else { Write-SigningReport 'OK' 'keine Datei des Pakets trägt die Download-Markierung' -Id 'skripte-markierung' }
    if ($Facts.AdminMember) { Write-SigningReport 'OK' "Administrator: ja (jetzt erhöht: $(if ($Facts.Elevated) { 'ja' } else { 'nein' }))" -Id 'skripte-admin' }
    else { Write-SigningReport 'NOTE' 'Administrator: nein; Vertrauen für den ganzen PC (LocalMachine) und Ausnahmen in AppLocker kann nur ein Administrator einrichten' }
    $al = @{ none = 'keine Skript-Regeln'; audit = 'Skript-Regeln nur protokolliert'; enforced = 'Skript-Regeln erzwungen'; rules = 'Skript-Regeln vorhanden' }[$Facts.AppLockerScript]
    if (-not $al) { $al = $Facts.AppLockerScript }
    if ($Facts.AppLockerScript -eq 'enforced' -and $Facts.AppIdSvc -eq 'Running') { Write-SigningReport 'NOTE' "AppLocker: $al (Dienst AppIDSvc läuft): Skripte ausserhalb erlaubter Ordner laufen eingeschränkt" }
    else { Write-SigningReport 'OK' "AppLocker: $al (AppIDSvc: $($Facts.AppIdSvc))" -Id 'skripte-applocker' }
    $wd = @{ off = 'aus'; audit = 'nur protokolliert'; enforced = 'erzwungen'; unknown = 'nicht lesbar' }[$Facts.Wdac]
    if ($Facts.Wdac -eq 'enforced') { Write-SigningReport 'NOTE' "App Control (WDAC) für Benutzerprogramme: $wd" } else { Write-SigningReport 'OK' "App Control (WDAC) für Benutzerprogramme: $wd" -Id 'skripte-wdac' }
    if ($Facts.Lockdown) { Write-SigningReport 'NOTE' "__PSLockdownPolicy=$($Facts.Lockdown) gesetzt (erzwingt den eingeschränkten Sprachmodus, wenn 4)" }
    if ($Facts.ThisLanguage -ne 'FullLanguage') { Write-SigningReport 'MISS' "diese Sitzung läuft im Sprachmodus $($Facts.ThisLanguage)"; & $worst 'blocked' }
    $gpoAll = @($Facts.Editions | Where-Object { $_.Gpo -eq 'AllSigned' }).Count
    if ($Facts.UserRootsDisabled) {
        Write-SigningReport 'NOTE' 'Zertifikat-Richtlinie: eigene Stammzertifikate des Benutzers gelten nicht; das Signatur-Zertifikat muss in LocalMachine (Administrator)'
        if ($gpoAll -and -not ($Facts.AdminMember) -and -not $Facts.CertTrusted) { & $worst 'needs-admin' }
    } else { Write-SigningReport 'OK' 'Zertifikat-Richtlinie: eigene Stammzertifikate des Benutzers erlaubt' -Id 'signatur-richtlinie' }
    if ($Facts.PublisherTrust -ne 'user') { Write-SigningReport 'NOTE' "Zertifikat-Richtlinie: vertrauenswürdige Herausgeber bestimmt nur $(if ($Facts.PublisherTrust -eq 'admin') { 'ein Administrator' } else { 'die Firmen-IT' }); CurrentUser reicht dann vielleicht nicht" }
    if ($Facts.Cert) { Write-SigningReport 'OK' ("Signatur-Zertifikat: {0}, gültig bis {1:dd.MM.yyyy}, vertraut: {2}" -f $Facts.Cert.Subject, $Facts.Cert.NotAfter, $(if ($Facts.CertTrusted) { 'ja' } else { 'nein' })) -Id 'signatur-zertifikat' }
    elseif ($gpoAll) { Write-SigningReport 'NOTE' 'Signatur-Zertifikat: keins (unter AllSigned nötig)' }
    $case = $st.case
    $say = @{
        open           = 'Skripte: frei. Einrichtung, Launcher, Sicherung und Terminal-Design laufen.'
        signed         = 'Skripte: nur signiert, und unsere sind signiert. Alles läuft; Terminal-Icons und posh-git bleiben aus (nicht signiert).'
        'needs-signing'= 'Skripte: nur signiert, unsere noch nicht. Vor Schritt 10: Runbook, «Wenn Skripte blockiert sind», Fall A.'
        'needs-admin'  = 'Skripte: nur signiert, und eigene Zertifikate gelten nicht. Ein Administrator muss das Zertifikat für den PC eintragen: Fall B.'
        blocked        = 'Skripte: gesperrt. Von uns läuft nichts, bis die IT es freigibt: Runbook, «Wenn nichts läuft».'
    }[$case]
    # The one line page 3 shows (row skripte). The installer runs unsigned scripts (signing is phase p8, design 4.5),
    # so a policy that wants signed scripts stops it as surely as one that forbids them: both are a MISS here.
    if ($case -in 'open', 'signed') {
        $later = @($Facts.Editions | Where-Object { -not $_.Gpo -and "$($_.ProfilePolicy)" -notin 'RemoteSigned', 'Unrestricted', 'Bypass' }).Count
        if ($case -eq 'open' -and $later) { Write-SigningReport 'OK' $say -Id 'skripte' -TextKey 'engine.00.skripte_wird_erlaubt' }
        else { Write-SigningReport 'OK' $say -Id 'skripte' -TextKey 'engine.00.skripte_erlaubt' }
    }
    else {
        $grund = @(@($Facts.Editions | Where-Object { $_.Gpo } | ForEach-Object { "$($_.Gpo)" }) +
            @($Facts.Editions | Where-Object { "$($_.SessionLanguage)" -match 'Constrained' -or $_.Probe -eq 'ConstrainedLanguage' } | ForEach-Object { 'ConstrainedLanguage' }) +
            @(if ($Facts.ThisLanguage -ne 'FullLanguage') { "$($Facts.ThisLanguage)" })) | Select-Object -First 1
        Write-SigningReport 'MISS' $say -Id 'skripte' -TextKey 'engine.00.skripte_gesperrt' -Values @{ grund = "$grund" }
    }
    return $case
}
