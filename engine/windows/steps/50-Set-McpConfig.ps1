# 50-Set-McpConfig.ps1 - the MCP configuration of the vault: .mcp.json with the Jules Solutions platform (JS-MCP,
# HTTP, the key from the environment variable the launcher fills from his 1Password). An existing .mcp.json keeps
# every server it has; JS-MCP is added only when absent (backup first). Never writes a key into a file.
# Checks: the platform health endpoint answers; with -TestKey and the key in the environment, an MCP initialize
# with that key answers 200 (proves URL, header name and key together).
# -KeyItem "<1Password item title or id>" [-KeyVault <vault>]: finds his platform key in 1Password and writes its exact
# reference (op://<vault id>/<item id>/<field id>: ids, language-independent) into the client profile, so the launcher
# (step 70) reads the right item. The JSON `op item get` returns CONTAINS the secret: it is parsed in memory, only
# the ids leave this script. With -TestKey the key is then loaded into this process only, for the initialize check.
# Microsoft 365 (ms365): only when the client profile holds M365ClientId and M365TenantId (the app registration by the client's IT,
# as the client profile's runbook describes). Then @softeria/ms-365-mcp-server is installed from
# the committed lockfile (setup\mcp\ms365: every package pinned with its integrity hash) with `npm ci --ignore-scripts
# --omit=optional` into -McpDir (default %LOCALAPPDATA%\JulesSolutions\mcp), the entry runs node on that copy
# (read-only, org mode, exactly the mail read tools below), and WebFetch in his .claude\settings.json moves from
# allow to ask, because mail is now readable. While either value is empty the step reports SKIP and writes nothing.
# -M365Login signs him in once (browser, the client's Microsoft 365 account) with the settings the entry carries; the server's own login
# tools are filtered out, so sign-in never goes through Claude.
# jules-local (the local runtime step 45 installs from the bundle): its stdio MCP server as the entry "jules-local",
# run by its full path (lib\JulesLocal.ps1), with the platform key from the variable the launcher fills, the platform
# URL, JULES_AGENT_NAME (his callsign on the platform, from the profile) and his vault. Only when step 45 installed it.
# -Uninstall removes what this step added (backups first): the entries, the installed server, the WebFetch change and
# jules-local's settings.json entries; .mcp.json goes when it then holds nothing. Step 45 -Uninstall takes out
# jules-local's parts alone (its entry and its settings.json entries), and leaves JS-MCP.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File setup\steps\50-Set-McpConfig.ps1 -Client <client> [-KeyItem "Jules Solutions Platform"] [-TestKey] [-M365Login] [-McpDir <dir>] [-WhatIf] [-Uninstall]

[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [string]$Client = '',
    [string]$VaultParent,
    [string]$KeyItem,
    [string]$KeyVault,
    [switch]$TestKey,
    [switch]$M365Login,
    [string]$McpDir,
    [switch]$Uninstall,
    [string]$Report,
    [string]$Scope = 'User',
    [string]$TargetUserSid,
    [string]$TargetProfile
)
. (Join-Path $PSScriptRoot '..\lib\Common.ps1')
. (Join-Path $PSScriptRoot '..\lib\JulesLocal.ps1')
Set-StepContext -Step '50' -Report $Report -Scope $Scope -TargetUserSid $TargetUserSid -TargetProfile $TargetProfile
$start = $global:JulesSetupReport.Count
if (Test-MachineScope) { Add-Report 'SKIP' '.mcp.json gehört zum Arbeitsraum des Benutzers: im Bereich Machine nichts zu tun' -TextKey 'engine.50.nur_benutzer'; exit 0 }
$p = Read-StepClientProfile $Client

if ($KeyItem -and -not $Uninstall) {
    Write-Step "Plattform-Schlüssel in 1Password: '$KeyItem'"
    $op = Get-Command op -ErrorAction SilentlyContinue
    if (-not $op) { Add-MissingToolReport 'op' "die Suche nach '$KeyItem' in Ihrem 1Password" }
    else {
        $opArgs = @('item', 'get', $KeyItem, '--format', 'json'); if ($KeyVault) { $opArgs += @('--vault', $KeyVault) }
        $raw = & $op.Source @opArgs 2>$null
        $ok = ($LASTEXITCODE -eq 0) -and $raw
        $ref = $null
        if ($ok) {
            $j = ($raw -join "`n") | ConvertFrom-Json
            $fld = @($j.fields | Where-Object { $_.type -eq 'CONCEALED' }) | Select-Object -First 1
            if ($fld) { $ref = "op://$($j.vault.id)/$($j.id)/$($fld.id)" }
        }
        Remove-Variable raw, j, fld -ErrorAction SilentlyContinue -WhatIf:$false   # the JSON held the value; drop it now
        if (-not $ok) { Add-Report 'MISS' "1Password-Eintrag '$KeyItem' nicht gefunden (App entsperrt? Einstellungen > Entwickler > 'Mit 1Password CLI integrieren' eingeschaltet? Titel des Eintrags richtig?)" }
        elseif (-not $ref) { Add-Report 'MISS' "1Password-Eintrag '$KeyItem' hat kein verborgenes Feld (den Schlüssel als Eintrag vom Typ 'API-Zugangsdaten' speichern)" }
        else {
            # the reference (op://...) is written into the profile and never into a line: it holds the ids of her vault and item
            Add-Report 'OK' 'Plattform-Schlüssel in 1Password gefunden (Wert nicht angezeigt)' -Id 'plattform-schluessel'
            if ($p.PlatformKeyRef -eq $ref) { Add-Report 'OK' 'das Kundenprofil verweist schon darauf' -Id 'plattform-schluessel' }
            elseif ($PSCmdlet.ShouldProcess($p.ProfileFile, 'set PlatformKeyRef to the item found')) {
                $rf = Read-TextFile $p.ProfileFile   # keeps its encoding: the profile is UTF-8 with BOM for 5.1
                $txt = [regex]::Replace($rf.Text, "(?m)^(\s*PlatformKeyRef\s*=\s*)'[^']*'", { param($m) $m.Groups[1].Value + "'$ref'" })
                Write-TextFile $p.ProfileFile $txt $rf.Encoding
                $p.PlatformKeyRef = $ref
                Add-Report 'OK' "Kundenprofil aktualisiert: PlatformKeyRef (Schritt 70 baut den Launcher damit)" -Kind 'change' -Id 'plattform-schluessel'   # kept: -Uninstall leaves the profile's reference (contracts s1: no undo)
            } else { Add-Report 'PLAN' 'Kundenprofil: PlatformKeyRef auf diesen Eintrag setzen' -Id 'plattform-schluessel' }
            if ($TestKey -and -not [Environment]::GetEnvironmentVariable($p.PlatformKeyEnv) -and -not $WhatIfPreference) {
                $val = & $op.Source read $ref 2>$null
                if ($LASTEXITCODE -eq 0 -and $val) { Set-Item -Path "Env:$($p.PlatformKeyEnv)" -Value ("$val".Trim()) }
                Remove-Variable val -ErrorAction SilentlyContinue -WhatIf:$false
            }
        }
    }
}
if ($VaultParent) { $p.VaultParent = $VaultParent; $p.VaultPath = Join-Path $VaultParent $p.VaultName }
$vault = $p.VaultPath
$mcpFile = Join-Path $vault '.mcp.json'
$state = Get-SetupState
$name = 'JS-MCP'

function Get-JsMcpEntry {
    return [pscustomobject]@{
        type    = 'http'
        url     = $p.PlatformMcpUrl
        headers = [pscustomobject]@{ 'X-API-Key' = '${' + $p.PlatformKeyEnv + '}'; 'Accept' = 'application/json' }
    }
}

# Microsoft 365 through @softeria/ms-365-mcp-server, vetted at the exact version setup\mcp\ms365\package.json pins
# (Jules.Life Library/research/RESEARCH-ms-365-mcp-server-vetting-2026-11-28.md); its package-lock.json pins every
# dependency with its integrity hash, resolved with a 14-day cooldown. A new version is pinned only after a new
# vetting, lockfile and all. Installed with --ignore-scripts (no package runs code at install) and --omit=optional
# (no keytar, no Azure Key Vault client): the token cache key then sits in a file beside the encrypted cache, which
# MS365_MCP_USE_KEYTAR=false makes explicit. The tool filter is anchored and names each tool: without it, read-only
# mode still serves a tool that writes files to his disk. The filter and the IDs travel in env.
$m365Name    = 'ms365'
$m365Src     = Join-Path $script:SetupRoot 'mcp\ms365'
$m365Version = (Read-Utf8 (Join-Path $m365Src 'package.json') | ConvertFrom-Json).dependencies.'@softeria/ms-365-mcp-server'
$m365Package = "@softeria/ms-365-mcp-server@$m365Version"
if (-not $McpDir) { $McpDir = Join-Path $env:LOCALAPPDATA 'JulesSolutions\mcp' }
$m365Dir     = Join-Path $McpDir 'ms365'
$m365Main    = Join-Path $m365Dir 'node_modules\@softeria\ms-365-mcp-server\dist\index.js'
$m365Tools   = @('list-mail-messages', 'list-mail-folders', 'list-mail-child-folders', 'list-mail-folder-messages', 'get-mail-message',
                 'list-shared-mailbox-messages', 'list-shared-mailbox-folder-messages', 'get-shared-mailbox-message',
                 'list-shared-mailbox-folders', 'list-shared-mailbox-child-folders')
$m365Scopes  = 'Mail.Read Mail.Read.Shared'
$m365Id      = "$($p.M365ClientId)".Trim()
$m365Tenant  = "$($p.M365TenantId)".Trim()
$claudeSettings = Join-Path $vault '.claude\settings.json'

function Test-Guid([string]$Value) { return $Value -match '^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$' }

function Get-M365Entry {
    return [pscustomobject]@{
        type    = 'stdio'
        command = 'node'
        args    = @($m365Main, '--org-mode', '--read-only')
        env     = [pscustomobject]@{
            MS365_MCP_CLIENT_ID      = $m365Id
            MS365_MCP_TENANT_ID      = $m365Tenant
            READ_ONLY                = 'true'
            MS365_MCP_ORG_MODE       = 'true'
            ENABLED_TOOLS            = '^(' + ($m365Tools -join '|') + ')$'
            MS365_MCP_ALLOWED_SCOPES = $m365Scopes
            MS365_MCP_USE_KEYTAR     = 'false'
        }
    }
}

function Get-M365Installed {
    # The version installed in $m365Dir from the committed lockfile, or $null when absent or from another lockfile.
    $pj = Join-Path $m365Dir 'node_modules\@softeria\ms-365-mcp-server\package.json'
    if (-not (Test-Path $pj) -or -not (Test-Path $m365Main)) { return $null }
    if ((Get-FileSha (Join-Path $m365Dir 'package-lock.json')) -ne (Get-FileSha (Join-Path $m365Src 'package-lock.json'))) { return $null }
    return (Read-Utf8 $pj | ConvertFrom-Json).version
}

function Install-M365 {
    # npm ci from the committed lockfile into $m365Dir. Returns $true when installed (or planned under -WhatIf).
    [CmdletBinding(SupportsShouldProcess = $true)]
    param()
    if ((Get-M365Installed) -eq $m365Version) { Add-Report 'OK' "ms365-Server schon installiert ($m365Package, $m365Dir)" -Id 'ms365-server'; return $true }
    $npm = Get-Command npm.cmd -ErrorAction SilentlyContinue
    if (-not $npm) { Add-MissingToolReport 'node' "die Installation von $m365Package (npm ci aus der Lock-Datei)"; return [bool]$WhatIfPreference }   # -WhatIf: step 20 brings npm
    if (-not $PSCmdlet.ShouldProcess($m365Dir, "npm ci --ignore-scripts --omit=optional ($m365Package, locked)")) { Add-Report 'PLAN' "$m365Package nach $m365Dir installieren, aus der mitgelieferten Lock-Datei (npm ci, ohne Installationsskripte, ohne optionale Pakete)" -Id 'ms365-server'; return $true }
    New-Item -ItemType Directory -Force -Path $m365Dir | Out-Null
    Copy-Item (Join-Path $m365Src 'package.json'), (Join-Path $m365Src 'package-lock.json') $m365Dir -Force
    Set-StateValue $state 'm365InstallDir' $m365Dir; Save-SetupState $state   # recorded first, so -Uninstall finds a half install
    $r = Invoke-Native $npm.Source @('ci', '--ignore-scripts', '--omit=optional', '--no-audit', '--no-fund') 900 $m365Dir
    $got = Get-M365Installed
    if ($r.Code -ne 0 -or $got -ne $m365Version) {
        $tail = (($r.Out -split "`r?`n") | Where-Object { $_.Trim() } | Select-Object -Last 3) -join ' / '
        Add-Report 'MISS' "npm ci für ms365 fehlgeschlagen (Code $($r.Code), installiert '$got'): $tail"; return $false
    }
    Add-Report 'OK' "ms365-Server installiert: $m365Package aus der Lock-Datei, ohne Installationsskripte, ohne optionale Pakete ($m365Dir)" -Kind 'change' -Id 'ms365-server' -Undo '50-Set-McpConfig.ps1 -Uninstall'
    return $true
}

function Remove-M365Install {
    [CmdletBinding(SupportsShouldProcess = $true)]
    param()
    $dir = Get-StateValue $state 'm365InstallDir'
    if (-not $dir) { Add-Report 'OK' 'der ms365-Server wurde nicht von jules-setup installiert' -Id 'ms365-server'; return }
    if (-not (Test-Path $dir)) { Add-Report 'OK' "ms365-Server schon weg ($dir)" -Id 'ms365-server'; Set-StateValue $state 'm365InstallDir' $null; Save-SetupState $state; return }
    if ((Split-Path $dir -Leaf) -ne 'ms365' -or -not (Test-Path (Join-Path $dir 'package-lock.json'))) { Add-Report 'NOTE' "der Installationsordner von ms365 sieht anders aus als der, den dieser Schritt anlegt; bleibt: $dir"; return }
    if (-not $PSCmdlet.ShouldProcess($dir, 'remove the ms365 server this step installed')) { Add-Report 'PLAN' "den ms365-Server entfernen ($dir)" -Id 'ms365-server'; return }
    Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
    if (Test-Path $dir) { Add-Report 'NOTE' "Ordner des ms365-Servers nicht ganz entfernt: $dir" }
    else { Add-Report 'OK' "ms365-Server entfernt ($dir)" -Kind 'change' -Id 'ms365-server'; Set-StateValue $state 'm365InstallDir' $null; Save-SetupState $state }
}

function Set-WebFetchAsk {
    # Mail is readable once ms365 is on: WebFetch moves from allow to ask in his settings.json, so a mail's text
    # cannot make Claude fetch a URL unasked. The file before the change is kept beside it for an exact restore.
    [CmdletBinding(SupportsShouldProcess = $true)]
    param()
    if (-not (Test-Path $claudeSettings)) { Add-Report 'NOTE' ".claude\settings.json fehlt (Schritt 40); WebFetch nicht geändert"; return }
    try { $s = Read-Utf8 $claudeSettings | ConvertFrom-Json } catch { Add-Report 'NOTE' ".claude\settings.json ist nicht lesbar; WebFetch nicht geändert"; return }
    $allow = @(); $ask = @()
    if ($s.PSObject.Properties['permissions']) { $allow = @($s.permissions.allow | Where-Object { $_ }); $ask = @($s.permissions.ask | Where-Object { $_ }) }
    if ($allow -notcontains 'WebFetch') { Add-Report 'OK' "WebFetch steht nicht auf der Erlaubt-Liste ($(if ($ask -contains 'WebFetch') { 'es fragt zuerst' } else { 'nichts zu ändern' }))" -Id 'ms365-webfetch'; return }
    if (-not $PSCmdlet.ShouldProcess($claudeSettings, 'WebFetch from allow to ask')) { Add-Report 'PLAN' 'settings.json: WebFetch von erlaubt auf nachfragen (Mails sind lesbar)' -Id 'ms365-webfetch'; return }
    $bak = "$claudeSettings.bak-jules-setup-ms365"
    Copy-Item $claudeSettings $bak -Force
    $s.permissions.allow = @($allow | Where-Object { $_ -ne 'WebFetch' })
    if ($s.permissions.PSObject.Properties['ask']) { $s.permissions.ask = @($ask + 'WebFetch') }
    else { $s.permissions | Add-Member -NotePropertyName ask -NotePropertyValue @('WebFetch') }
    Write-TextFile $claudeSettings (($s | ConvertTo-Json -Depth 16) + "`n")
    Set-StateValue $state 'webFetchAsk' ([pscustomobject]@{ file = $claudeSettings; backup = $bak; after = (Get-FileSha $claudeSettings); at = [DateTime]::UtcNow.Ticks }); Save-SetupState $state
    Add-Report 'OK' "settings.json: WebFetch fragt jetzt zuerst, weil Mails lesbar sind (vorher: $bak)" -Kind 'change' -Id 'ms365-webfetch' -Undo '50-Set-McpConfig.ps1 -Uninstall'
}

function Undo-WebFetchAsk {
    [CmdletBinding(SupportsShouldProcess = $true)]
    param()
    $w = Get-StateValue $state 'webFetchAsk'
    if (-not $w) { Add-Report 'OK' 'WebFetch wurde nicht von jules-setup geändert' -Id 'ms365-webfetch'; return }
    if (-not (Test-Path $w.file)) { Add-Report 'OK' 'settings.json schon weg' -Id 'ms365-webfetch'; Set-StateValue $state 'webFetchAsk' $null; Save-SetupState $state; return }
    if (-not $PSCmdlet.ShouldProcess($w.file, 'WebFetch back to allow')) { Add-Report 'PLAN' 'settings.json: WebFetch wieder erlaubt' -Id 'ms365-webfetch'; return }
    if ((Get-FileSha $w.file) -eq $w.after -and (Test-Path $w.backup)) {
        Copy-Item $w.backup $w.file -Force; Remove-Item $w.backup -Force
        Add-Report 'OK' 'settings.json wieder wie vor ms365 (WebFetch wieder erlaubt)' -Kind 'change' -Id 'ms365-webfetch'
    }
    else {
        $s = Read-Utf8 $w.file | ConvertFrom-Json
        $s.permissions.ask = @(@($s.permissions.ask) | Where-Object { $_ -and $_ -ne 'WebFetch' })
        if (@($s.permissions.allow) -notcontains 'WebFetch') { $s.permissions.allow = @(@($s.permissions.allow) | Where-Object { $_ }) + 'WebFetch' }
        Write-TextFile $w.file (($s | ConvertTo-Json -Depth 16) + "`n")
        Add-Report 'NOTE' "settings.json wurde geändert, seit ms365 dazukam: WebFetch per Bearbeitung wieder erlaubt (frühere Datei bleibt: $($w.backup))" -Kind 'change' -Id 'ms365-webfetch'
    }
    Set-StateValue $state 'webFetchAsk' $null; Save-SetupState $state
}

function Get-M365Config {
    # 'off' (both empty), 'partial' (one empty), 'invalid' (not a GUID) or 'on'; Reason says why in one line.
    if (-not $m365Id -and -not $m365Tenant) { return @{ State = 'off'; Reason = 'M365ClientId und M365TenantId sind im Kundenprofil leer, bis die IT die App registriert' } }
    if (-not $m365Id -or -not $m365Tenant) { return @{ State = 'partial'; Reason = "$(if (-not $m365Id) { 'M365ClientId' } else { 'M365TenantId' }) ist im Kundenprofil leer; beide Werte sind nötig" } }
    if (-not (Test-Guid $m365Id) -or -not (Test-Guid $m365Tenant)) { return @{ State = 'invalid'; Reason = 'M365ClientId und M365TenantId müssen GUIDs sein (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx), wie die App-Registrierung sie zeigt' } }
    return @{ State = 'on'; Reason = '' }
}

if ($Uninstall) {
    Write-Step "MCP-Einstellungen: $m365Name, jules-local und JS-MCP entfernen"
    Remove-McpEntry $m365Name 'm365Added' $mcpFile $state
    Remove-McpEntry 'jules-local' 'julesLocalAdded' $mcpFile $state
    # the two settings.json changes are undone newest first, so each finds the file it left and restores its backup
    $wfRec = Get-StateValue $state 'webFetchAsk'; $jlsRec = Get-StateValue $state 'julesLocalSettings'
    $wfAt = 0L; if ($wfRec -and $wfRec.PSObject.Properties['at']) { $wfAt = [int64]$wfRec.at }
    if ($jlsRec -and $wfRec -and $wfAt -gt [int64]$jlsRec.at) { Undo-WebFetchAsk; Undo-JulesLocalSettings $state } else { Undo-JulesLocalSettings $state; Undo-WebFetchAsk }
    if (Get-StateValue $state 'm365LoginRun') { Add-Report 'NOTE' "Ihre Anmeldung bei Microsoft 365 bleibt in %APPDATA%\ms-365-mcp-server, bis die IT die App abschaltet oder Sie diesen Ordner löschen" }
    Remove-M365Install
    Remove-McpEntry $name 'mcpAdded' $mcpFile $state
    Write-Summary 'MCP-Einstellungen: Zusammenfassung' $start
    exit (Get-StepExitCode $start)
}

if (-not (Test-Path $vault) -and $WhatIfPreference) { Add-Report 'PLAN' "Arbeitsraum $vault gibt es noch nicht (Schritt 30 legt ihn an); die Vorschau geht von ihm aus" -Id 'vault' }
elseif (-not (Test-Path $vault)) { Add-Report 'MISS' "Arbeitsraum nicht gefunden: $vault (zuerst Schritt 30 ausführen)"; Write-Summary 'MCP-Einstellungen: Zusammenfassung' $start; exit 1 }

Write-Step 'MCP-Einstellungen (.mcp.json)'
$mcpExisted = Test-Path $mcpFile   # his own file before this run: back it up before our first edit
$entry = Get-JsMcpEntry
if (-not (Test-Path $mcpFile)) {
    $text = ([pscustomobject]@{ mcpServers = [pscustomobject]@{ 'JS-MCP' = $entry } } | ConvertTo-Json -Depth 16) + "`n"
    if ($PSCmdlet.ShouldProcess($mcpFile, 'create with JS-MCP')) { Write-TextFile $mcpFile $text; Set-StateValue $state 'mcpAdded' $true; Save-SetupState $state; Add-Report 'OK' ".mcp.json angelegt mit $name ($($p.PlatformMcpUrl))" -Kind 'change' -Id 'js-mcp' -Undo '50-Set-McpConfig.ps1 -Uninstall' }
    else { Add-Report 'PLAN' ".mcp.json mit $name -> $($p.PlatformMcpUrl), Header X-API-Key aus `${$($p.PlatformKeyEnv)}" -Id 'js-mcp' }
}
else {
    try { $cfg = Read-Utf8 $mcpFile | ConvertFrom-Json } catch { Add-Report 'MISS' ".mcp.json existiert und ist nicht lesbar; bleibt, wie sie ist: $($_.Exception.Message)"; $cfg = $null }
    if ($cfg) {
        if (-not $cfg.PSObject.Properties['mcpServers']) { $cfg | Add-Member -NotePropertyName mcpServers -NotePropertyValue ([pscustomobject]@{}) }
        $have = $cfg.mcpServers.PSObject.Properties[$name]
        if ($have) {
            $hv = $have.Value
            if ($hv.url -eq $entry.url) { Add-Report 'OK' "$name schon eingerichtet ($($hv.url))" -Id 'js-mcp' }
            else { Add-Report 'NOTE' "$name existiert mit einer anderen URL ($($hv.url)); bleibt, wie es ist" }
        }
        elseif ($PSCmdlet.ShouldProcess($mcpFile, "add $name (other servers kept)")) {
            $bak = Backup-Once $mcpFile "bak-jules-setup-$($script:Today)"
            $cfg.mcpServers | Add-Member -NotePropertyName $name -NotePropertyValue $entry
            Write-TextFile $mcpFile (($cfg | ConvertTo-Json -Depth 16) + "`n")
            Set-StateValue $state 'mcpAdded' $true; Save-SetupState $state
            Add-Report 'OK' "$name in die vorhandene .mcp.json eingetragen (Sicherungskopie $bak)" -Kind 'change' -Id 'js-mcp' -Undo '50-Set-McpConfig.ps1 -Uninstall'
        }
        else { Add-Report 'PLAN' "$name in die vorhandene .mcp.json eintragen" -Id 'js-mcp' }
    }
}

Write-Step 'jules-local (lokaler MCP-Server)'
$jlRec = Get-StateValue $state 'julesLocal'
$jl = if ($jlRec -and $jlRec.binDir) { Get-JulesLocalLayout $p $null $jlRec.binDir } else { Get-JulesLocalLayout $p }
$jlName = 'jules-local'
if (-not (Test-Path -LiteralPath $jl.McpExe) -and -not ($WhatIfPreference -and (Test-Path -LiteralPath $jl.Manifest))) {
    Add-Report 'SKIP' "jules-local ist nicht installiert (Schritt 45), kein Eintrag $jlName"
}
elseif (-not (Test-Path $mcpFile)) { Add-Report 'PLAN' "$jlName in .mcp.json eintragen ($($jl.McpExe), Rufname $((Get-JulesLocalMcpEntry $p $jl $vault).env.JULES_AGENT_NAME))" -Id 'jules-local'; Add-JulesLocalSettings $claudeSettings $state }   # only under -WhatIf
else {
    $cfgJ = $null
    try { $cfgJ = Read-Utf8 $mcpFile | ConvertFrom-Json } catch { Add-Report 'NOTE' ".mcp.json ist nicht lesbar; $jlName nicht eingetragen" }
    if ($cfgJ) {
        if (-not $cfgJ.mcpServers) { $cfgJ | Add-Member -NotePropertyName mcpServers -NotePropertyValue ([pscustomobject]@{}) -Force }
        $haveJ = $cfgJ.mcpServers.PSObject.Properties[$jlName]
        $entryJ = Get-JulesLocalMcpEntry $p $jl $vault
        if ($haveJ) {
            if ($haveJ.Value.command -eq $entryJ.command) { Add-Report 'OK' "$jlName schon eingerichtet ($($entryJ.command))" -Id 'jules-local'; Add-JulesLocalSettings $claudeSettings $state }
            else { Add-Report 'NOTE' "$jlName ist mit einem anderen Befehl eingetragen ($($haveJ.Value.command)); er bleibt, wie er ist" }
        }
        elseif ($PSCmdlet.ShouldProcess($mcpFile, "add $jlName (other servers kept)")) {
            $bakNote = ''
            if ($mcpExisted) { $bakNote = "; Sicherungskopie $(Backup-Once $mcpFile "bak-jules-setup-$($script:Today)")" }
            $cfgJ.mcpServers | Add-Member -NotePropertyName $jlName -NotePropertyValue $entryJ
            Write-TextFile $mcpFile (($cfgJ | ConvertTo-Json -Depth 16) + "`n")
            Set-StateValue $state 'julesLocalAdded' $true; Save-SetupState $state
            Add-Report 'OK' "$jlName in .mcp.json eingetragen ($($entryJ.command), Rufname $($entryJ.env.JULES_AGENT_NAME), Schlüssel aus `${$($p.PlatformKeyEnv)}$bakNote)" -Kind 'change' -Id 'jules-local' -Undo '50-Set-McpConfig.ps1 -Uninstall'
            Add-JulesLocalSettings $claudeSettings $state
        }
        else { Add-Report 'PLAN' "$jlName in .mcp.json eintragen ($($entryJ.command))" -Id 'jules-local'; Add-JulesLocalSettings $claudeSettings $state }
    }
}

Write-Step "Microsoft 365 ($m365Name, Mails nur lesen)"
$m365 = Get-M365Config
$m365Desc = "$m365Package, nur lesen, Organisationsmodus, $($m365Tools.Count) Werkzeuge zum Lesen von Mails"
if ($m365.State -in 'off', 'partial') { Add-Report 'SKIP' "Microsoft 365 nicht eingerichtet, nichts geschrieben: $($m365.Reason)" }
elseif ($m365.State -eq 'invalid') { Add-Report 'MISS' "Microsoft 365 nicht geschrieben: $($m365.Reason)" }
elseif (-not (Install-M365)) { Add-Report 'NOTE' "$m365Name nicht in .mcp.json eingetragen: der Server ist nicht installiert" }
elseif (-not (Test-Path $mcpFile)) { Add-Report 'PLAN' "$m365Name in .mcp.json eintragen ($m365Desc)" -Id 'ms365'; Set-WebFetchAsk }   # only under -WhatIf: the block above creates the file
else {
    $cfgM = $null
    try { $cfgM = Read-Utf8 $mcpFile | ConvertFrom-Json } catch { Add-Report 'NOTE' ".mcp.json ist nicht lesbar; $m365Name nicht eingetragen" }
    if ($cfgM) {
        if (-not $cfgM.PSObject.Properties['mcpServers']) { $cfgM | Add-Member -NotePropertyName mcpServers -NotePropertyValue ([pscustomobject]@{}) }
        $haveM = $cfgM.mcpServers.PSObject.Properties[$m365Name]
        if ($haveM) {
            if ($haveM.Value.command -eq 'node' -and @($haveM.Value.args) -contains $m365Main) { Add-Report 'OK' "$m365Name schon eingerichtet ($m365Package, $m365Dir)" -Id 'ms365' }
            else { Add-Report 'NOTE' "$m365Name existiert mit anderen Einstellungen; bleibt, wie es ist (dieses Paket startet $m365Package aus $m365Dir)" }
        }
        elseif ($PSCmdlet.ShouldProcess($mcpFile, "add $m365Name (other servers kept)")) {
            $bakNote = ''
            if ($mcpExisted) { $bakNote = "; Sicherungskopie $(Backup-Once $mcpFile "bak-jules-setup-$($script:Today)")" }
            $cfgM.mcpServers | Add-Member -NotePropertyName $m365Name -NotePropertyValue (Get-M365Entry)
            Write-TextFile $mcpFile (($cfgM | ConvertTo-Json -Depth 16) + "`n")
            Set-StateValue $state 'm365Added' $true; Save-SetupState $state
            Add-Report 'OK' "$m365Name in .mcp.json eingetragen ($m365Desc, Tenant $m365Tenant$bakNote)" -Kind 'change' -Id 'ms365' -Undo '50-Set-McpConfig.ps1 -Uninstall'
            if (-not $M365Login) { Add-Report 'NOTE' "Microsoft 365 braucht einmal Ihre Anmeldung: diesen Schritt mit -M365Login nochmals ausführen (Browser, Ihr Konto bei Microsoft 365)" }
        }
        else { Add-Report 'PLAN' "$m365Name in .mcp.json eintragen ($m365Desc)" -Id 'ms365' }
        Set-WebFetchAsk   # the entry is there (or planned): mail is readable
    }
}
if ($M365Login) {
    Write-Step 'Anmeldung bei Microsoft 365 (Browser, Ihr Konto bei Microsoft 365)'
    $node = Get-Command node.exe -ErrorAction SilentlyContinue
    # The sign-in is a change she keeps: its token cache stays in %APPDATA%\ms-365-mcp-server after -Uninstall (which
    # says so), so its change line carries no undo (contracts s1), and -WhatIf plans it on the same row.
    if ($m365.State -ne 'on') { Add-Report 'MISS' "-M365Login: Microsoft 365 ist nicht eingerichtet ($($m365.Reason))" -Id 'ms365-anmeldung' }
    elseif (-not $node) { Add-MissingToolReport 'node' '-M365Login: die Anmeldung bei Microsoft 365' -Id 'ms365-anmeldung' }
    elseif (-not $PSCmdlet.ShouldProcess('Microsoft 365', "sign in with $m365Package --login --auth-browser")) { Add-Report 'PLAN' "bei Microsoft 365 im Browser anmelden ($m365Package --login --auth-browser, mit den Einstellungen des Eintrags)" -Id 'ms365-anmeldung' }
    elseif ((Get-M365Installed) -ne $m365Version) { Add-Report 'MISS' "-M365Login: der ms365-Server ist nicht in $m365Dir installiert (dieser Schritt installiert ihn, wenn beide IDs gesetzt sind)" -Id 'ms365-anmeldung' }
    else {
        # The same program and settings the entry carries, so the sign-in asks for exactly the scopes the server uses.
        $envM = (Get-M365Entry).env
        $saved = @{}
        foreach ($pr in $envM.PSObject.Properties) { $saved[$pr.Name] = [Environment]::GetEnvironmentVariable($pr.Name); Set-Item -Path "Env:$($pr.Name)" -Value $pr.Value }
        $loginArgs = @($m365Main, '--login', '--auth-browser', '--org-mode', '--read-only')
        $lines = @(& $node.Source @loginArgs 2>&1 | ForEach-Object { $s = "$_"; Write-Host "      $s"; $s })
        $code = $LASTEXITCODE
        foreach ($k in $saved.Keys) { if ($null -eq $saved[$k]) { Remove-Item -Path "Env:$k" -ErrorAction SilentlyContinue -WhatIf:$false } else { Set-Item -Path "Env:$k" -Value $saved[$k] } }
        Set-StateValue $state 'm365LoginRun' $true; Save-SetupState $state
        if ($code -eq 0 -and (($lines -join "`n") -match '"success"\s*:\s*true')) { Add-Report 'OK' 'Anmeldung bei Microsoft 365 erledigt, Graph hat für Ihr Konto geantwortet' -Kind 'change' -Id 'ms365-anmeldung' }
        else { Add-Report 'MISS' "Anmeldung bei Microsoft 365 fehlgeschlagen (Code $code); die Zeilen oben sagen warum (AADSTS65001: die Zustimmung eines Administrators fehlt; AADSTS50011: die Weiterleitung http://localhost fehlt)" -Id 'ms365-anmeldung' }
    }
}

Write-Step 'Plattform erreichbar?'
try {
    $r = Invoke-WebRequest -Uri $p.PlatformHealthUrl -UseBasicParsing -TimeoutSec 10
    Add-Report 'OK' "Plattform-Zustand $($p.PlatformHealthUrl): HTTP $([int]$r.StatusCode)" -Id 'plattform' -TextKey 'engine.50.plattform_erreichbar' -Values @{ url = "$($p.PlatformHealthUrl)"; code = "$([int]$r.StatusCode)" }
} catch { Add-Report 'MISS' "Plattform-Zustand $($p.PlatformHealthUrl) nicht erreichbar: $($_.Exception.Message)" -Id 'plattform' -TextKey 'engine.50.plattform_nicht_erreichbar' -Values @{ url = "$($p.PlatformHealthUrl)" } }

$keyVar = $p.PlatformKeyEnv
$key = [Environment]::GetEnvironmentVariable($keyVar)
if ($TestKey) {
    if (-not $key) { Add-Report 'MISS' "-TestKey: $keyVar ist in dieser Shell nicht gesetzt (der Launcher setzt ihn: js claude)" }
    else {
        $body = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"jules-setup","version":"0.1"}}}'
        try {
            # lib\JulesLocal.ps1: the key goes to PlatformMcpUrl, over https only, and never follows a redirect
            $r = Invoke-KeyedWebRequest @{ Uri = $p.PlatformMcpUrl; Method = 'Post'; Body = $body; ContentType = 'application/json'; Headers = @{ 'X-API-Key' = $key; 'Accept' = 'application/json, text/event-stream' }; UseBasicParsing = $true; TimeoutSec = 20 }
            $server = ''; if ($r.Content -match '"serverInfo"\s*:\s*\{[^}]*"name"\s*:\s*"([^"]+)"') { $server = $Matches[1] }
            Add-Report 'OK' "MCP-Initialisierung mit dem Schlüssel: HTTP $([int]$r.StatusCode), Server '$server' (Schlüssel vorhanden, Wert nicht angezeigt)" -Id 'js-mcp' -TextKey 'engine.50.mcp_mit_schluessel' -Values @{ code = "$([int]$r.StatusCode)"; server = "$server" }
        } catch {
            $code = $null; if ($_.Exception.PSObject.Properties['Response'] -and $_.Exception.Response) { $code = [int]$_.Exception.Response.StatusCode }
            # an answer: its status; no answer (a refused redirect, no connection): the reason
            $why = if ($code) { "HTTP $code (401 = Schlüssel falsch oder für einen anderen Benutzer)" } else { "$($_.Exception.Message)" }
            Add-Report 'MISS' "MCP-Initialisierung mit dem Schlüssel fehlgeschlagen: $why" -Id 'js-mcp' -TextKey 'engine.50.mcp_schluessel_abgelehnt' -Values @{ code = "$code" }
        }
    }
}
elseif (-not "$($p.PlatformKeyRef)".Trim()) {
    # No key reference yet (a client without 1Password or a platform account yet): the launcher has nothing to
    # read, whatever this shell holds. The entries above stand and connect once it has a key; nothing here fails for it.
    Add-Report 'SKIP' "Plattform-Schlüssel: noch keiner im Kundenprofil (PlatformKeyRef leer). JS-MCP und jules-local stehen in .mcp.json und verbinden sich, sobald es einen gibt: dann diesen Schritt mit -KeyItem `"<Titel des 1Password-Eintrags>`" -TestKey, danach Schritt 70 nochmals"
}
else { Add-Report 'NOTE' "Schlüssel-Prüfung ausgelassen (-TestKey in einer Shell angeben, in der $keyVar gesetzt ist; js status prüft das auch)" }

$claude = Get-Command claude -ErrorAction SilentlyContinue
if ($claude -and (Test-Path $mcpFile) -and -not $WhatIfPreference) {
    $r = Invoke-Native $claude.Source @('mcp', 'get', $name) 60 $vault
    $first = ($r.Out -split "`r?`n" | Where-Object { $_.Trim() } | Select-Object -First 3) -join ' / '
    Add-Report 'OK' "claude mcp get ${name}: $first" -Id 'js-mcp-claude'
}
# The files this step writes into her vault are committed to its git: a change she keeps (-Uninstall takes the entries
# out again but leaves the commit in the history), so its change line carries no undo (contracts s1). -WhatIf plans it
# on the same row when this run plans to write them (rows js-mcp, jules-local, ms365) into a vault that is a git
# repository, or that step 30 has not cloned yet (its clone is one); and when one of them is changed and not committed
# already (an earlier commit that failed, an edit of hers), because the real run commits that too.
$vaultRows = @('js-mcp', 'jules-local', 'jules-local-einstellungen', 'ms365', 'ms365-webfetch')
$git = Get-Command git -ErrorAction SilentlyContinue
$vaultIsRepo = Test-Path (Join-Path $vault '.git')
$vaultFiles = @('.mcp.json'); if (Test-Path $claudeSettings) { $vaultFiles += '.claude/settings.json' }   # WebFetch moves with ms365; jules-local's entries
function Get-VaultOpenFiles {
    # git's status lines of these files: '' when each is committed as it is. A read: without its optional locks git does
    # not even refresh the index.
    if (-not ($git -and (Test-Path $mcpFile) -and $vaultIsRepo)) { return '' }
    return (Invoke-Native $git.Source (@('--no-optional-locks', '-C', $vault, 'status', '--porcelain', '--') + $vaultFiles)).Out
}
if ($WhatIfPreference) {
    $writes = @(Get-ReportRows $start | Where-Object { $_.Kind -eq 'plan' -and $vaultRows -contains $_.Id })
    if (($writes.Count -and ($vaultIsRepo -or -not (Test-Path $vault))) -or (Get-VaultOpenFiles)) { Add-Report 'PLAN' '.mcp.json und .claude\settings.json im Arbeitsraum sichern (Commit, kein Schlüssel darin)' -Id 'vault-git' }
}
else {
    $st = Get-VaultOpenFiles
    if ($st) {
        Invoke-Native $git.Source (@('-C', $vault, 'add', '--') + $vaultFiles) | Out-Null
        $c = Invoke-Native $git.Source (@('-C', $vault, 'commit', '-m', 'Plattform-Verbindung (MCP) eingerichtet (jules-setup)', '--') + $vaultFiles)
        $changed = @($vaultFiles | Where-Object { $st -match [regex]::Escape($_) })
        if ($c.Code -eq 0) { Add-Report 'OK' "$($changed -join ' und ') gesichert (Commit, kein Schlüssel darin)" -Kind 'change' -Id 'vault-git' }
        else { Add-Report 'NOTE' "$($changed -join ' und ') nicht gesichert: git commit meldet Code $($c.Code)" -Id 'vault-git' }
    }
}
Write-Summary 'MCP-Einstellungen: Zusammenfassung' $start
exit (Get-StepExitCode $start)
