# JulesLocal.ps1 - what steps 45 and 50 share about jules-local, the Jules Solutions local runtime: where the bundle
# carries it, where it is installed, its version, and a check of its MCP server; and the one way both send her
# platform key over HTTP (Invoke-KeyedWebRequest). Dot-sourced after Common.ps1.
#
# The bundle carries jules-local as vendor\jules-local\ (tools\New-JulesLocalVendor.ps1 builds it from one jules-local
# commit): the wheel, constraints.txt (every dependency pinned as that commit's uv.lock has it) and manifest.json
# (version, commit, both files' sha256). The bundle travels to the client privately; nothing of it is published.
# Installed with `uv tool install` as the current user: the tool's environment where uv keeps tools
# (%APPDATA%\uv\tools\jules-local), its programs in the profile's JulesLocalBinDir. That folder stays off the PATH on
# purpose: the package also installs a program called `js`, which would shadow his launcher `js` (step 70). Everything
# that calls jules-local (the MCP entry of step 50, `js status`) uses the full path.

function Get-JulesLocalLayout {
    # The paths of one install. $VendorDir and $BinDir override the bundle folder and the profile's bin folder (tests).
    param($ClientProfile, [string]$VendorDir, [string]$BinDir, [string]$ToolDir)
    if (-not $VendorDir) { $VendorDir = Join-Path $script:BundleRoot 'vendor\jules-local' }
    if (-not $BinDir) {
        $BinDir = "$($ClientProfile.JulesLocalBinDir)"
        if (-not $BinDir) { $BinDir = '%LOCALAPPDATA%\JulesSolutions\jules-local\bin' }
        $BinDir = [Environment]::ExpandEnvironmentVariables($BinDir)
    }
    return [pscustomobject]@{
        VendorDir = $VendorDir
        Manifest  = Join-Path $VendorDir 'manifest.json'
        BinDir    = $BinDir
        ToolDir   = $ToolDir
        Jules     = Join-Path $BinDir 'jules.exe'
        McpExe    = Join-Path $BinDir 'jules-local-mcp.exe'
        Build     = Join-Path $BinDir 'jules-local.build.json'   # the installed build's manifest; js status reads it
    }
}

function Invoke-KeyedWebRequest {
    # Every HTTP request of the engine that carries her platform key (step 45's download, step 50's key check) is sent
    # here and nowhere else (tools\Test-Parse.ps1 checks it): it never follows a redirect, so the key reaches only the
    # URL the step named. Invoke-WebRequest follows up to 5 redirects by default, in both editions, and sends the custom
    # header X-API-Key (on 307 and 308 also the body) along to any host and any scheme. The platform's routes never
    # redirect. With -MaximumRedirection 0 nothing follows, and a redirect comes back in one of three ways: 7 throws it
    # with its status; 5.1 throws MaximumRedirectExceeded without a status (301, 302), or hands the 3xx back as the
    # answer with no error at all (303, 307, 308; an -OutFile then holds the redirect's body, which the caller removes).
    # Each of them ends here as one refusal, "Weiterleitung abgelehnt", that names the status. Any other answer is
    # returned, any other failure thrown as Invoke-WebRequest threw it (the caller reads the HTTP status from it).
    # A URL that is not https is refused before anything is sent (Test-KeyedUrl).
    param([Parameter(Mandatory)][hashtable]$Request)
    if (-not (Test-KeyedUrl "$($Request.Uri)")) { throw "Adresse nicht zulässig (nur https), der Plattform-Schlüssel wurde nicht gesendet: $($Request.Uri)" }
    $refusal = { param($code) "Weiterleitung abgelehnt (HTTP $code): der Plattform-Schlüssel folgt keiner Weiterleitung, nichts wurde dorthin gesendet ($($Request.Uri))" }
    try { $r = Invoke-WebRequest @Request -MaximumRedirection 0 -ErrorAction Stop }
    catch {
        $code = $null; if ($_.Exception.PSObject.Properties['Response'] -and $_.Exception.Response) { $code = [int]$_.Exception.Response.StatusCode }
        if ($code -ge 300 -and $code -lt 400) { throw (& $refusal $code) }
        if ("$($_.FullyQualifiedErrorId)" -like 'MaximumRedirectExceeded*') { throw (& $refusal '3xx') }
        throw
    }
    $code = [int]$r.StatusCode
    if ($code -ge 300 -and $code -lt 400) { throw (& $refusal $code) }
    return $r
}

function Test-KeyedUrl([string]$Url) {
    # The URLs her platform key may go to: https only. Plain http reaches only a stand-in on 127.0.0.1, and only where a
    # test says so with JULES_SETUP_TEST_HTTP=1: any program on her PC can listen on 127.0.0.1.
    if ("$Url" -match '\Ahttps://[^/\s]+/') { return $true }
    return [bool]($env:JULES_SETUP_TEST_HTTP -eq '1' -and "$Url" -match '\Ahttp://127\.0\.0\.1(:\d{1,5})?/')
}

function Get-JulesLocalDownloads($Rec) {
    # Every folder step 45 -Channel has unpacked a download into, the newest first, from its record in the state: path is
    # the newest, earlier the ones before it (each version has its own folder). A record without earlier names one folder.
    if (-not $Rec) { return @() }
    $all = @("$($Rec.path)")
    if ($Rec.PSObject.Properties['earlier']) { $all += @($Rec.earlier | ForEach-Object { "$_" }) }
    return @($all | Where-Object { $_ } | Select-Object -Unique)
}

function Save-JulesLocalFromChannel {
    # The logged-in download (guided-installer contracts.md section 3, his d3 answer): one zip holding the wheel,
    # constraints.txt and manifest.json, its sha256 in the response header X-Sha256. Fetched with her platform key
    # from the environment variable $KeyEnv (never an argument, never a file), saved under $Dest, its sha256 checked
    # against the header, then unpacked into $Dest\jules-local-<first 12 hex of the sha256>; that folder is returned,
    # step 45's VendorDir, whose files step 45 checks against manifest.json as before. Any failure throws with the
    # reason (German, for the step's MISS line) and leaves no zip behind.
    param([string]$Url, [string]$KeyEnv, [string]$Dest)
    if (-not (Test-KeyedUrl $Url)) { throw "Download-Adresse nicht zulässig (nur https): $Url" }
    $key = [Environment]::GetEnvironmentVariable("$KeyEnv")
    if (-not $key) { throw "kein Plattform-Schlüssel für den Download: die Umgebungsvariable $KeyEnv ist leer" }
    New-Item -ItemType Directory -Force -Path $Dest | Out-Null
    $zip = Join-Path $Dest ('download-{0}.zip' -f [guid]::NewGuid().ToString('N'))
    try {
        try { $r = Invoke-KeyedWebRequest @{ Uri = $Url; Headers = @{ 'X-API-Key' = $key; 'Accept' = 'application/zip' }; UseBasicParsing = $true; OutFile = $zip; PassThru = $true; TimeoutSec = 600 } }
        catch {
            $code = $null; if ($_.Exception.Response) { $code = [int]$_.Exception.Response.StatusCode }
            throw "Download von jules-local fehlgeschlagen$(if ($code) { " (HTTP $code)" }): $($_.Exception.Message)"
        }
        $want = (@($r.Headers['X-Sha256']) -join '').Trim().ToLowerInvariant()
        if ($want -notmatch '^[0-9a-f]{64}$') { throw "die Antwort trägt keine sha256 (Kopfzeile X-Sha256 fehlt oder ist ungültig: '$want'); nichts entpackt" }
        $have = Get-FileSha $zip
        if ($have -ne $want) { throw "sha256 des Downloads weicht ab ($have, angekündigt $want); nichts entpackt" }
        $out = Join-Path $Dest ('jules-local-' + $have.Substring(0, 12))
        New-Item -ItemType Directory -Force -Path $out | Out-Null
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $za = [IO.Compression.ZipFile]::OpenRead($zip)
        try {
            foreach ($e in $za.Entries) {
                if (-not $e.Name) { continue }   # a folder entry
                if ($e.FullName -ne $e.Name -or $e.Name -match '[\\/:]|^\.\.?$') { throw "Eintrag im Download ausserhalb seines Ordners: $($e.FullName); nichts entpackt" }
            }
            foreach ($e in $za.Entries) {
                if (-not $e.Name) { continue }
                [IO.Compression.ZipFileExtensions]::ExtractToFile($e, (Join-Path $out $e.Name), $true)
            }
        } finally { $za.Dispose() }
        if (-not (Test-Path -LiteralPath (Join-Path $out 'manifest.json'))) { throw "der Download enthält kein manifest.json: $Url" }
        return $out
    }
    finally { if (Test-Path -LiteralPath $zip) { Remove-Item -LiteralPath $zip -Force -ErrorAction SilentlyContinue } }
}

function Read-JulesLocalManifest([string]$Path) {
    # The bundle's manifest, or $null when the bundle carries no jules-local. Throws when it does not parse.
    if (-not (Test-Path -LiteralPath $Path)) { return $null }
    $m = Read-Utf8 $Path | ConvertFrom-Json
    foreach ($k in 'package', 'version', 'commit', 'wheel', 'wheelSha256', 'constraints', 'constraintsSha256', 'python') {
        if (-not $m.PSObject.Properties[$k] -or -not "$($m.$k)") { throw "jules-local-Manifest ohne '$k': $Path" }
    }
    return $m
}

function Get-JulesLocalVersion([string]$JulesExe) {
    # "0.1.0" from `jules --version` ("jules-local 0.1.0"), or $null when not installed or not answering.
    if (-not (Test-Path -LiteralPath $JulesExe)) { return $null }
    $r = Invoke-Native $JulesExe @('--version') 60
    if ($r.Code -ne 0) { return $null }
    if ($r.Out -match 'jules-local\s+(\S+)') { return $Matches[1] }
    return $null
}

function Invoke-WithUvToolEnv {
    # Runs $Body with UV_TOOL_BIN_DIR (and UV_TOOL_DIR when the layout names one) set for uv, then restores both.
    param($Layout, [scriptblock]$Body)
    $saved = @{ UV_TOOL_BIN_DIR = $env:UV_TOOL_BIN_DIR; UV_TOOL_DIR = $env:UV_TOOL_DIR }
    try {
        $env:UV_TOOL_BIN_DIR = $Layout.BinDir
        if ($Layout.ToolDir) { $env:UV_TOOL_DIR = $Layout.ToolDir }
        return (& $Body)
    }
    finally {
        foreach ($k in $saved.Keys) { if ($null -eq $saved[$k]) { Remove-Item -Path "Env:$k" -ErrorAction SilentlyContinue -WhatIf:$false } else { Set-Item -Path "Env:$k" -Value $saved[$k] -WhatIf:$false } }
    }
}

function Test-RunningImage([string]$Path) {
    # True when Windows runs this .exe now: a running program's file cannot be opened for writing (sharing violation, 32),
    # whatever path it was started by. The open shares everything, so a file that is only read does not count. A virus
    # scanner holds a file for a moment: three tries.
    for ($i = 1; ; $i++) {
        try { ([IO.File]::Open($Path, 'Open', 'ReadWrite', 'ReadWrite, Delete')).Close(); return $false }
        catch [IO.IOException] { if (($_.Exception.GetBaseException().HResult -band 0xFFFF) -ne 32) { return $false } }
        catch { return $false }   # read-only or no right to write: that says nothing about running
        if ($i -ge 3) { return $true }
        Start-Sleep -Milliseconds 300
    }
}

function Get-JulesLocalHolders {
    # The programs of the installed jules-local that run now, as "name (PID n)". Every open Claude Code session runs
    # jules-local-mcp.exe, and with it the python.exe of the tool's own environment. uv replaces that environment by
    # deleting it first: with a holder it stops half way ("failed to remove directory ...\Scripts: Access is denied") and
    # the installed jules-local is broken until an install without a holder (measured 2026-12-22 with uv 0.11.24, jules-local
    # 0.2.0 and 0.3.0). Moving the launchers aside does not help: the python.exe is what uv cannot delete.
    param($Layout, [string]$UvExe)
    $r = Invoke-WithUvToolEnv $Layout { Invoke-Native $UvExe @('tool', 'dir') 60 }
    $tools = "$(@("$($r.Out)" -split "`r?`n" | Where-Object { $_.Trim() }) | Select-Object -First 1)".Trim()
    if ($r.Code -ne 0 -or -not $tools) { $tools = if ($Layout.ToolDir) { $Layout.ToolDir } else { Join-Path $env:APPDATA 'uv\tools' } }
    $files = @()
    foreach ($d in $Layout.BinDir, (Join-Path $tools 'jules-local\Scripts')) {
        if (Test-Path -LiteralPath $d) { $files += @(Get-ChildItem -LiteralPath $d -Filter '*.exe' -File | Where-Object { Test-RunningImage $_.FullName }) }
    }
    if (-not $files.Count) { return }
    $procs = @(Get-Process | Where-Object { $_.Path })
    foreach ($f in $files) {
        $ids = @($procs | Where-Object { $_.Path -eq $f.FullName } | ForEach-Object { $_.Id })
        if ($ids.Count) { "$($f.Name) (PID $($ids -join ', '))" } else { $f.Name }
    }
}

function Test-JulesLocalMcp {
    # Starts the installed MCP server over stdio, as Claude Code does, and asks initialize and tools/list. No platform
    # key, no platform URL and no vault go to it: the check reaches nothing outside this machine and writes into no
    # vault. Returns @{ Ok; Server; Version; Tools; Error }.
    param([string]$McpExe, [int]$TimeoutSec = 60)
    $res = @{ Ok = $false; Server = ''; Version = ''; Tools = @(); Error = '' }
    if (-not (Test-Path -LiteralPath $McpExe)) { $res.Error = "nicht gefunden: $McpExe"; return $res }
    $psi = New-Object Diagnostics.ProcessStartInfo
    $psi.FileName = $McpExe
    $psi.UseShellExecute = $false
    $psi.RedirectStandardInput = $true; $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = New-Object Text.UTF8Encoding($false)
    $psi.StandardErrorEncoding = New-Object Text.UTF8Encoding($false)
    $psi.CreateNoWindow = $true
    foreach ($k in 'DEVCLI_API_KEY', 'DEVCLI_API_URL', 'JULES_VAULT_ROOT', 'DEVCLI_VAULT_PATH', 'JULES_SESSION_ID') {
        if ($psi.EnvironmentVariables.ContainsKey($k)) { $psi.EnvironmentVariables.Remove($k) }
    }
    $psi.EnvironmentVariables['JULES_AGENT_NAME'] = 'jules-setup-check'
    # its own throwaway cache, so the check never opens the user's jules-local cache
    $cache = Join-Path ([IO.Path]::GetTempPath()) ('jules-setup-mcp-check-' + [Guid]::NewGuid().ToString('N').Substring(0, 8) + '.sqlite')
    $psi.EnvironmentVariables['JULES_LOCAL_CACHE_PATH'] = $cache
    $psi.EnvironmentVariables['PYTHONIOENCODING'] = 'utf-8'
    $proc = $null
    try {
        $proc = [Diagnostics.Process]::Start($psi)
        $null = $proc.StandardError.ReadToEndAsync()   # drained, never shown: the server logs there
        $deadline = (Get-Date).AddSeconds($TimeoutSec)
        $send = { param($obj) $proc.StandardInput.WriteLine(($obj | ConvertTo-Json -Depth 8 -Compress)); $proc.StandardInput.Flush() }
        $read = {
            param([int]$Id)
            while ((Get-Date) -lt $deadline) {
                $t = $proc.StandardOutput.ReadLineAsync()
                $left = [int][Math]::Max(100, ($deadline - (Get-Date)).TotalMilliseconds)
                if (-not $t.Wait($left)) { return $null }
                if ($null -eq $t.Result) { return $null }
                try { $msg = $t.Result | ConvertFrom-Json } catch { continue }
                if ($msg.PSObject.Properties['id'] -and $msg.id -eq $Id) { return $msg }
            }
            return $null
        }
        & $send @{ jsonrpc = '2.0'; id = 1; method = 'initialize'; params = @{ protocolVersion = '2025-06-18'; capabilities = @{}; clientInfo = @{ name = 'jules-setup'; version = '1' } } }
        $init = & $read 1
        if (-not $init -or -not $init.PSObject.Properties['result']) { $res.Error = 'keine Antwort auf initialize'; return $res }
        $res.Server = "$($init.result.serverInfo.name)"; $res.Version = "$($init.result.serverInfo.version)"
        & $send @{ jsonrpc = '2.0'; method = 'notifications/initialized' }
        & $send @{ jsonrpc = '2.0'; id = 2; method = 'tools/list'; params = @{} }
        $list = & $read 2
        if (-not $list -or -not $list.PSObject.Properties['result']) { $res.Error = 'keine Antwort auf tools/list'; return $res }
        $res.Tools = @($list.result.tools | ForEach-Object { "$($_.name)" })
        $res.Ok = ($res.Server -eq 'jules-local') -and ($res.Tools.Count -gt 0)
        if (-not $res.Ok) { $res.Error = "unerwartete Antwort: Server '$($res.Server)', $($res.Tools.Count) Werkzeuge" }
        return $res
    }
    catch { $res.Error = $_.Exception.Message; return $res }
    finally {
        if ($proc) {
            try { $proc.StandardInput.Close() } catch { }
            if (-not $proc.WaitForExit(15000)) { try { $proc.Kill() } catch { } }
        }
        foreach ($f in @($cache, "$cache-wal", "$cache-shm")) { Remove-Item -LiteralPath $f -Force -ErrorAction SilentlyContinue }
    }
}

function Get-JulesLocalConfigPath {
    # jules-local's own configuration file: ~/.config/devcli/config.toml (Python's Path.home(), USERPROFILE here).
    return Join-Path $env:USERPROFILE '.config\devcli\config.toml'
}

function Get-JulesLocalConfigText([string]$Vault) {
    # The configuration step 45 writes on a machine that has none: his vault as [local] vault_path, so the `jules`
    # commands find it (without it they fall back to a vault name of ours). A TOML basic string: backslashes and quotes
    # escaped.
    $v = $Vault.Replace('\', '\\').Replace('"', '\"')
    return "# jules-local's configuration, written by jules-setup (step 45). jules-local reads [local] vault_path`n" +
        "# to find his vault; the MCP server also gets it as JULES_VAULT_ROOT (.mcp.json).`n" +
        "[local]`nvault_path = `"$v`"`n"
}

function Get-JulesLocalMcpEntry {
    # The .mcp.json entry for jules-local's MCP server (step 50). The platform key comes from the variable the launcher
    # fills (never a value in the file); JULES_AGENT_NAME is the callsign his sessions answer to on the platform
    # (the launcher may set JULES_AGENT_NAME to another one); the vault is his.
    param($ClientProfile, $Layout, [string]$Vault)
    $agent = "$($ClientProfile.JulesLocalAgentName)"
    if (-not $agent) { $agent = "$($ClientProfile.FirstName)".ToLowerInvariant() }
    return [pscustomobject]@{
        type    = 'stdio'
        command = $Layout.McpExe
        args    = @()
        env     = [pscustomobject]@{
            DEVCLI_API_KEY     = '${' + $ClientProfile.PlatformKeyEnv + '}'
            DEVCLI_API_URL     = "$($ClientProfile.PlatformApiUrl)"
            JULES_AGENT_NAME   = '${JULES_AGENT_NAME:-' + $agent + '}'
            JULES_VAULT_ROOT   = $Vault
            JULES_MACHINE_NAME = '${COMPUTERNAME:-' + $agent + '}'
        }
    }
}

# jules-local in his .claude\settings.json: the server approved (enabledMcpjsonServers), its two presence tools
# allowed, the two tools that only work on our machines denied. Step 40 writes them for a new vault; on a vault set up
# from an older bundle, step 50 merges what is missing into the file and records exactly what it added, so the
# uninstall of step 45 or 50 takes only that out. The file before the merge is kept beside it: unchanged since, it
# comes back byte for byte.
$script:JulesLocalSettings = @{
    enabled = @('jules-local')
    allow   = @('mcp__jules-local__list_peers', 'mcp__jules-local__set_summary')
    deny    = @('mcp__jules-local__admin_manage', 'mcp__jules-local__agent_launch')
}
function Add-JulesLocalSettings {
    [CmdletBinding(SupportsShouldProcess = $true)]
    param([string]$SettingsFile, $State)
    $claudeSettings = $SettingsFile; $state = $State; $jlSettings = $script:JulesLocalSettings
    if (-not (Test-Path $claudeSettings)) { Add-Report 'NOTE' ".claude\settings.json fehlt (Schritt 40); jules-local dort nicht eingetragen"; return }
    try { $s = Read-Utf8 $claudeSettings | ConvertFrom-Json } catch { Add-Report 'NOTE' ".claude\settings.json ist nicht lesbar; jules-local dort nicht eingetragen"; return }
    $have = @{ enabled = @($s.enabledMcpjsonServers | Where-Object { $_ }); allow = @(); deny = @() }
    if ($s.PSObject.Properties['permissions']) { $have.allow = @($s.permissions.allow | Where-Object { $_ }); $have.deny = @($s.permissions.deny | Where-Object { $_ }) }
    $add = @{}
    foreach ($k in 'enabled', 'allow', 'deny') { $add[$k] = @($jlSettings[$k] | Where-Object { $have[$k] -notcontains $_ }) }
    $all = @($add.enabled + $add.allow + $add.deny)
    if (-not $all.Count) { Add-Report 'OK' 'settings.json: jules-local schon eingetragen (Server freigegeben, Erlaubt- und Verboten-Liste)' -Id 'jules-local-einstellungen'; return }
    if (-not $PSCmdlet.ShouldProcess($claudeSettings, "add the jules-local entries ($($all -join ', '))")) { Add-Report 'PLAN' "settings.json: jules-local eintragen ($($all -join ', '))" -Id 'jules-local-einstellungen'; return }
    $bak = "$claudeSettings.bak-jules-setup-jules-local"
    Copy-Item $claudeSettings $bak -Force
    $created = @()
    if ($add.enabled.Count) {
        if ($s.PSObject.Properties['enabledMcpjsonServers']) { $s.enabledMcpjsonServers = @($have.enabled + $add.enabled) }
        else { $s | Add-Member -NotePropertyName enabledMcpjsonServers -NotePropertyValue @($add.enabled); $created += 'enabledMcpjsonServers' }
    }
    if ($add.allow.Count -or $add.deny.Count) {
        if (-not $s.PSObject.Properties['permissions']) { $s | Add-Member -NotePropertyName permissions -NotePropertyValue ([pscustomobject]@{}); $created += 'permissions' }
        foreach ($k in 'allow', 'deny') {
            if (-not $add[$k].Count) { continue }
            if ($s.permissions.PSObject.Properties[$k]) { $s.permissions.$k = @($have[$k] + $add[$k]) }
            else { $s.permissions | Add-Member -NotePropertyName $k -NotePropertyValue @($add[$k]); $created += "permissions.$k" }
        }
    }
    Write-TextFile $claudeSettings (($s | ConvertTo-Json -Depth 16) + "`n")
    Set-StateValue $state 'julesLocalSettings' ([pscustomobject]@{ file = $claudeSettings; backup = $bak; after = (Get-FileSha $claudeSettings); at = [DateTime]::UtcNow.Ticks; enabled = $add.enabled; allow = $add.allow; deny = $add.deny; created = $created }); Save-SetupState $state
    Add-Report 'OK' "settings.json: jules-local eingetragen ($($all -join ', '); vorher: $bak)" -Kind 'change' -Id 'jules-local-einstellungen' -Undo '50-Set-McpConfig.ps1 -Uninstall'
}

function Undo-JulesLocalSettings {
    [CmdletBinding(SupportsShouldProcess = $true)]
    param($State)
    $state = $State
    $j = Get-StateValue $state 'julesLocalSettings'
    if (-not $j) { Add-Report 'OK' 'settings.json: Schritt 50 hat dort nichts für jules-local nachgetragen, nichts zurückzunehmen' -Id 'jules-local-einstellungen'; return }
    if (-not (Test-Path $j.file)) { Add-Report 'OK' 'settings.json schon weg' -Id 'jules-local-einstellungen'; Set-StateValue $state 'julesLocalSettings' $null; Save-SetupState $state; return }
    if (-not $PSCmdlet.ShouldProcess($j.file, 'remove the jules-local entries')) { Add-Report 'PLAN' 'settings.json: die jules-local-Einträge entfernen' -Id 'jules-local-einstellungen'; return }
    if ((Get-FileSha $j.file) -eq $j.after -and (Test-Path $j.backup)) {
        Copy-Item $j.backup $j.file -Force; Remove-Item $j.backup -Force
        Add-Report 'OK' 'settings.json wieder wie vor jules-local (die Datei von vorher)' -Kind 'change' -Id 'jules-local-einstellungen'
    }
    else {
        $s = Read-Utf8 $j.file | ConvertFrom-Json
        if (@($j.enabled).Count -and $s.PSObject.Properties['enabledMcpjsonServers']) { $s.enabledMcpjsonServers = @(@($s.enabledMcpjsonServers) | Where-Object { $_ -and @($j.enabled) -notcontains $_ }) }
        foreach ($k in 'allow', 'deny') {
            if (@($j.$k).Count -and $s.PSObject.Properties['permissions'] -and $s.permissions.PSObject.Properties[$k]) { $s.permissions.$k = @(@($s.permissions.$k) | Where-Object { $_ -and @($j.$k) -notcontains $_ }) }
        }
        foreach ($c in @($j.created)) {   # a key this step created goes when it is empty again
            if ($c -eq 'enabledMcpjsonServers' -and -not @($s.enabledMcpjsonServers | Where-Object { $_ }).Count) { $s.PSObject.Properties.Remove('enabledMcpjsonServers') }
            if ($c -like 'permissions.*' -and $s.PSObject.Properties['permissions']) { $k = $c.Substring(12); if (-not @($s.permissions.$k | Where-Object { $_ }).Count) { $s.permissions.PSObject.Properties.Remove($k) } }
            if ($c -eq 'permissions' -and $s.PSObject.Properties['permissions'] -and -not @($s.permissions.PSObject.Properties).Count) { $s.PSObject.Properties.Remove('permissions') }
        }
        Write-TextFile $j.file (($s | ConvertTo-Json -Depth 16) + "`n")
        Add-Report 'NOTE' "settings.json wurde geändert, seit jules-local dazukam: nur die jules-local-Einträge entfernt (frühere Datei bleibt: $($j.backup))" -Kind 'change' -Id 'jules-local-einstellungen'
    }
    Set-StateValue $state 'julesLocalSettings' $null; Save-SetupState $state
}
