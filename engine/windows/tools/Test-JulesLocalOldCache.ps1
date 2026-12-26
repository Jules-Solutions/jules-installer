# Test-JulesLocalOldCache.ps1 - step 45 in a vault that still holds the cache file of an earlier jules-local
# (.Life\cache\battlestation\jules-local.sqlite, with entries that wait to be sent and tables of other programs of hers):
# the file stays as it is, the new version gets a copy, and the check of the MCP server reaches nobody.
# jules-local is installed with the real uv: the stand-in beside this file (stand-in\jules_local), or with
# -JulesLocalVendor the real one, which this public repository cannot carry. The platform is a stub on 127.0.0.1 that
# writes down every request, and the key is made up.
#   1. -WhatIf, also of a download, plans the copy and makes none. Step 45: the old file is byte for byte where it was, the new place holds the same entries and tables, the platform got
#      no request, nothing is left in the temp folder. Again: nothing changes. -Uninstall: the untouched copy goes after
#      jules-local, and stays when that cannot go; the old file stays. No request either with a key in any place where one can lie: her configuration has it in the runs above;
#      then the environment under both names, the Windows Credential Manager, the credential cache of jules-local. In these
#      three runs the address that the check names is the stub's, so a request it made would be counted. The Credential
#      Manager is a stand-in inside the installed tool: a real entry there would be the one of whoever runs this.
#   2. The old file open in another program, with rows only its -wal holds: they come along, and the program goes on.
#   3. The first real start after it, as Claude Code makes it, with one entry released as the step says: that one goes out, no
#      other, and the old file stays. -Uninstall then leaves the new place alone.
#   4. An old file that cannot be read: FEHLT with the way out, the server is not started, nothing half done lies around;
#      once it can be read, the same command goes through. A damaged one, and one that is no database: a HINWEIS, the step
#      goes on, no copy, and the first real start leaves the file alone too.
#   5. The old file in the vault her configuration names, not the profile's, left by a program that was ended hard, its last
#      entry only in the -wal, and with a table of a module Python does not have. No old file at all: not a word, no new folder.
# It runs with a home of its own (USERPROFILE, LOCALAPPDATA, APPDATA, TEMP and the vault under -Root; JULES_* and DEVCLI_*
# taken out), so it reaches nobody's real vault or cache; uv's downloads and its Pythons are this PC's. It needs uv and a
# Python 3.12 (uv python install 3.12). CI runs it on windows-latest in both editions:
#   powershell -NoProfile -ExecutionPolicy Bypass -File engine\windows\tools\Test-JulesLocalOldCache.ps1
#   pwsh       -NoProfile -File engine\windows\tools\Test-JulesLocalOldCache.ps1
# Exit 0: every assertion held. Exit 1: FAIL lines. Exit 3: the setup could not run.

param(
    [string]$Root = (Join-Path ([IO.Path]::GetTempPath()) ('jl-old-cache-' + [Guid]::NewGuid().ToString('N').Substring(0, 8))),
    [string]$JulesLocalVendor
)
$ErrorActionPreference = 'Continue'
$t0 = Get-Date
$engine = Split-Path $PSScriptRoot -Parent
$exe = (Get-Process -Id $PID).Path   # the steps run in the edition this runs in
if (-not (Test-Path -LiteralPath $Root)) { New-Item -ItemType Directory -Force -Path $Root | Out-Null }
$Root = (Resolve-Path -LiteralPath $Root).Path
if (@(Get-ChildItem -LiteralPath $Root -Force).Count) { Write-Host "-Root must be an empty folder: $Root" -ForegroundColor Red; exit 3 }
$uv = (Get-Command uv -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1).Source
if (-not $uv) { Write-Host 'uv not found' -ForegroundColor Red; exit 3 }
$uvCache = "$(& $uv cache dir)".Trim(); $uvPython = "$(& $uv python dir)".Trim(); $py = "$(& $uv python find 3.12 | Select-Object -First 1)".Trim()
if (-not (Test-Path -LiteralPath $py)) { Write-Host 'no Python 3.12 (uv python find)' -ForegroundColor Red; exit 3 }
try { [Console]::InputEncoding = New-Object Text.UTF8Encoding($false) } catch { }   # the steps get a console that speaks UTF-8, the harder case
$script:passes = 0; $script:fails = 0
function Assert([bool]$Cond, [string]$What) { if ($Cond) { $script:passes++; Write-Host "PASS  $What" } else { $script:fails++; Write-Host "FAIL  $What" -ForegroundColor Red } }
function Get-Sha([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return 'gone' }
    $h = [Security.Cryptography.SHA256]::Create(); $f = [IO.File]::Open($Path, 'Open', 'Read', 'ReadWrite, Delete')
    try { return ([BitConverter]::ToString($h.ComputeHash($f))).Replace('-', '').Substring(0, 16) } finally { $f.Dispose(); $h.Dispose() }
}

# ---------------------------------------------------------------- a home of its own
$homeDir = Join-Path $Root 'home'; $local = Join-Path $homeDir 'AppData\Local'; $temp = Join-Path $Root 'temp'; $stand = Join-Path $Root 'stand-ins'; $tools = Join-Path $Root 'uv-tools'; $ours = Join-Path $local 'JulesSolutions\jules-local\bin'
New-Item -ItemType Directory -Force $local, (Join-Path $homeDir 'AppData\Roaming'), (Join-Path $homeDir '.config\devcli'), $temp, $stand, (Join-Path $homeDir 'Test.Life') | Out-Null
foreach ($n in @([Environment]::GetEnvironmentVariables().Keys | Where-Object { $_ -match '^(JULES|DEVCLI|OP|UV)_' -or $_ -in 'XDG_BIN_HOME', 'XDG_CACHE_HOME', 'CLAUDE_CODE_SESSION_ID', 'CLAUDE_CODE_TEAM_NAME' })) { Remove-Item "Env:$n" }
$env:USERPROFILE = $homeDir; $env:HOME = $homeDir; $env:LOCALAPPDATA = $local; $env:APPDATA = Join-Path $homeDir 'AppData\Roaming'; $env:TEMP = $temp; $env:TMP = $temp
$env:UV_CACHE_DIR = $uvCache; $env:UV_PYTHON_INSTALL_DIR = $uvPython; $env:UV_TOOL_DIR = $tools; $env:XDG_BIN_HOME = Join-Path $homeDir '.local\bin'
$env:JULES_SETUP_STATE = Join-Path $Root 'state.json'
[IO.File]::WriteAllText((Join-Path $stand 'glow.cmd'), "@echo glow version 2`r`n", (New-Object Text.ASCIIEncoding))   # or step 45 would install one
$env:Path = "$stand;" + (@("$env:Path" -split ';' | Where-Object { $_ -and -not (Test-Path -LiteralPath (Join-Path $_ 'jules.exe')) }) -join ';')   # this PC's own jules is not hers
if (-not (Get-Command uv -ErrorAction SilentlyContinue)) { $env:Path += ";$(Split-Path $uv)" }
$seen = @(& $py -I -c "import os, pathlib; print(pathlib.Path.home()); print(os.environ['LOCALAPPDATA'])" | ForEach-Object { "$_".Trim() })
if (@($seen | Where-Object { -not $_.StartsWith($Root, [StringComparison]::OrdinalIgnoreCase) }).Count -or $seen.Count -ne 2) { Write-Host "a program started here would still find this PC's own home ($($seen -join ', ')): nothing was run" -ForegroundColor Red; exit 3 }

# ---------------------------------------------------------------- the old file, the platform, a program that holds the file
$tool = Join-Path $Root 'tool.py'
[IO.File]::WriteAllText($tool, @'
import base64, hashlib, http.server, json, pathlib, shutil, socketserver, sqlite3, sys, tempfile, time, zipfile
what, a = sys.argv[1], sys.argv[2:]
WAIT = "INSERT INTO write_back_queue (idempotency_key, target_service, endpoint, method, body, queued_at) VALUES (?, 'jules-api', ?, 'POST', x'7B7D', '2026-12-01T00:00:00.000Z')"
if what == 'vendor':  # <package folder> <folder>: the wheel of the stand-in, its constraints and its manifest, as the download holds them
    src, out = map(pathlib.Path, a); sha = lambda b: hashlib.sha256(b).digest(); info = 'jules_local-9.9.9.dist-info/'
    files = {'jules_local/' + p.relative_to(src).as_posix(): p.read_bytes() for p in sorted(src.rglob('*')) if p.suffix in ('.py', '.sql')}
    files[info + 'METADATA'] = b'Metadata-Version: 2.1\nName: jules-local\nVersion: 9.9.9\nRequires-Python: >=3.12\n'
    files[info + 'WHEEL'] = b'Wheel-Version: 1.0\nGenerator: stand-in\nRoot-Is-Purelib: true\nTag: py3-none-any\n'
    files[info + 'entry_points.txt'] = b'[console_scripts]\njules = jules_local.programs:jules\njs = jules_local.programs:jules\njules-local-mcp = jules_local.programs:server\n'
    rec = ''.join(f"{n},sha256={base64.urlsafe_b64encode(sha(b)).rstrip(b'=').decode()},{len(b)}\n" for n, b in files.items())
    files[info + 'RECORD'] = f'{rec}{info}RECORD,,\n'.encode()
    out.mkdir(); w = out / 'jules_local-9.9.9-py3-none-any.whl'; c = out / 'constraints.txt'; c.write_bytes(b'# the stand-in needs no other package\n')
    with zipfile.ZipFile(w, 'w') as z:
        for n, b in files.items(): z.writestr(n, b)
    (out / 'manifest.json').write_text(json.dumps({'package': 'jules-local', 'version': '9.9.9', 'commit': 'b' * 40, 'wheel': w.name, 'wheelSha256': sha(w.read_bytes()).hex(),
        'constraints': c.name, 'constraintsSha256': sha(c.read_bytes()).hex(), 'python': '3.12'}), encoding='utf-8')
elif what == 'make':  # <file> <wheel>: jules-local's own tables with 53 waiting entries, and one of another program
    f = pathlib.Path(a[0]); f.parent.mkdir(parents=True, exist_ok=True); c = sqlite3.connect(f)
    c.executescript(zipfile.ZipFile(a[1]).read('jules_local/cache/schema.sql').decode('utf-8')); c.execute('PRAGMA journal_mode = WAL')
    c.executemany(WAIT, [(f'k{i}', f'/api/waiting/{i}') for i in range(53)])
    c.execute('CREATE TABLE bank_made_up (id INTEGER PRIMARY KEY, note TEXT)'); c.executemany('INSERT INTO bank_made_up (note) VALUES (?)', [(f'Zeile {i}',) for i in range(500)])
    c.commit(); c.close()
elif what == 'show':  # <file>: what it holds, read in a copy: a reader leaves a -wal and a -shm beside the file it opens
    if not pathlib.Path(a[0]).exists():
        print('none')
    else:
        with tempfile.TemporaryDirectory() as d:
            for e in ('', '-wal'):
                if pathlib.Path(a[0] + e).exists(): shutil.copyfile(a[0] + e, d + '/f' + e)
            c = sqlite3.connect(d + '/f'); n = lambda t: c.execute(f'SELECT count(*) FROM {t}').fetchone()[0]
            print(c.execute('PRAGMA integrity_check').fetchone()[0], n('write_back_queue'), n('bank_made_up')); c.close()
elif what == 'hold':  # <file> <ready> <stop>: open, one more entry that only the -wal holds
    c = sqlite3.connect(a[0]); c.execute('PRAGMA wal_autocheckpoint = 0'); c.execute(WAIT, (f'held-{time.time_ns()}', '/api/waiting/held')); c.commit(); pathlib.Path(a[1]).write_text('x')
    while not pathlib.Path(a[2]).exists():
        time.sleep(0.2)
    c.execute("INSERT INTO bank_made_up (note) VALUES ('danach')"); c.commit(); print('went on', c.execute('SELECT count(*) FROM bank_made_up').fetchone()[0]); c.close()
elif what == 'held':  # <file>: how many entries wait there, how many of them are held
    c = sqlite3.connect(a[0]); print(*c.execute("SELECT count(*), total(last_error IS '__dead__') FROM write_back_queue").fetchone()); c.close()
elif what == 'module':  # <file>: a table of a module Python does not have, as another program leaves it
    c = sqlite3.connect(a[0]); c.execute('PRAGMA writable_schema = 1')
    c.execute("INSERT INTO sqlite_master VALUES ('table', 'vec_made_up', 'vec_made_up', 0, 'CREATE VIRTUAL TABLE vec_made_up USING made_up_module(x)')"); c.commit(); c.close()
elif what == 'break':  # <file>: a page of the middle written over, as a disk fault leaves it
    n = pathlib.Path(a[0]).stat().st_size
    with open(a[0], 'r+b') as f: f.seek(n // 2 // 4096 * 4096); f.write(b'\xa5' * 4096)
elif what == 'stub':  # <folder>
    d = pathlib.Path(a[0])
    class H(http.server.BaseHTTPRequestHandler):
        def log_message(self, *x): pass
        def do(self):
            self.rfile.read(int(self.headers.get('Content-Length') or 0))
            with open(d / 'calls.txt', 'a', encoding='utf-8') as f: f.write(f"{self.command} {self.path.split('?')[0]}\n")
            self.send_response(200); self.send_header('Content-Type', 'application/json'); self.send_header('Content-Length', '2'); self.end_headers(); self.wfile.write(b'{}')
        do_GET = do_POST = do_PATCH = do_PUT = do_DELETE = do
    class S(http.server.ThreadingHTTPServer):
        def server_bind(self): socketserver.TCPServer.server_bind(self); self.server_name, self.server_port = self.server_address[:2]
    s = S(('127.0.0.1', 0), H); (d / 'port').write_text(str(s.server_port)); s.timeout = 0.5; end = time.time() + 3600
    while not (d / 'stop').exists() and time.time() < end: s.handle_request()
'@, (New-Object Text.UTF8Encoding($false)))
function Py { & $py -I $tool @args 2>&1 | ForEach-Object { "$_" } }
$which = 'the real jules-local'
if (-not $JulesLocalVendor) { $which = 'the stand-in'; $JulesLocalVendor = Join-Path $Root 'vendor'; Py vendor (Join-Path $PSScriptRoot 'stand-in\jules_local') $JulesLocalVendor }
if (-not (Test-Path -LiteralPath (Join-Path $JulesLocalVendor 'manifest.json'))) { Write-Host "no manifest.json in $JulesLocalVendor" -ForegroundColor Red; exit 3 }
$JulesLocalVendor = (Resolve-Path -LiteralPath $JulesLocalVendor).Path
$client = Join-Path $Root 'test.psd1'
[IO.File]::WriteAllText($client, @"
@{
    ClientId = 'test'; PersonName = 'Test Person'; FirstName = 'Test'; VaultName = 'Test.Life'; VaultParent = '$homeDir'; LauncherName = 'js'
    PlatformMcpUrl = 'https://mcp.jules.solutions/mcp/'; PlatformHealthUrl = 'https://mcp.jules.solutions/health'; PlatformApiUrl = 'https://mcp.jules.solutions'
    PlatformKeyEnv = 'JULES_API_KEY'; PlatformKeyRef = ''; JulesLocalBinDir = '$ours'; JulesLocalAgentName = 'test'; M365ClientId = ''; M365TenantId = ''
    SupportKeyFile = 'keys\jules-support.pub'; SupportKeyLabel = 'jules-solutions-support'; ExtraPackages = @()
}
"@, (New-Object Text.UTF8Encoding($true)))
$stubDir = Join-Path $Root 'stub'; New-Item -ItemType Directory $stubDir | Out-Null
$stub = Start-Process -FilePath $py -ArgumentList '-I', "`"$tool`"", 'stub', "`"$stubDir`"" -WindowStyle Hidden -PassThru
$port = ''; for ($i = 0; $i -lt 80 -and -not $port; $i++) { Start-Sleep -Milliseconds 250; if (Test-Path (Join-Path $stubDir 'port')) { $port = "$(Get-Content (Join-Path $stubDir 'port') -Raw)".Trim() } }
if (-not $port) { Write-Host 'the stub platform did not start' -ForegroundColor Red; exit 3 }
function Get-Calls { $f = Join-Path $stubDir 'calls.txt'; if (Test-Path -LiteralPath $f) { return @(Get-Content -LiteralPath $f) }; return @() }
$vault = Join-Path $homeDir 'Test.Life'; $old = Join-Path $vault '.Life\cache\battlestation\jules-local.sqlite'; $new = Join-Path $local 'jules\cache\jules-local.sqlite'
$m = [IO.File]::ReadAllText((Join-Path $JulesLocalVendor 'manifest.json')) | ConvertFrom-Json; $wheel = Join-Path $JulesLocalVendor $m.wheel
$cfg = Join-Path $homeDir '.config\devcli\config.toml'   # with a key in it
function Set-Config([string]$V, [string]$KeyLine = "api_key = `"made-up-key-of-a-test`"`n") { [IO.File]::WriteAllText($cfg, "[auth]`n$($KeyLine)api_url = `"http://127.0.0.1:$port`"`n[local]`nvault_path = `"$($V.Replace('\', '/'))`"`n", (New-Object Text.UTF8Encoding($false))) }
$env:JULES_API_URL = "http://127.0.0.1:$port"   # whatever a start of this test finds: it never reaches the real platform
function Get-Beside([string]$File) { if (-not (Test-Path -LiteralPath (Split-Path $File))) { return 'no folder' }; return (@(Get-ChildItem -LiteralPath (Split-Path $File) -Force | ForEach-Object { $_.Name }) | Sort-Object) -join ' ' }
function Clear-New { Remove-Item -LiteralPath (Join-Path $local 'jules') -Recurse -Force -ErrorAction SilentlyContinue }
# the engine once more, with the stub in the place of the address where nothing listens
$heard = Join-Path $Root 'engine'; New-Item -ItemType Directory $heard | Out-Null
foreach ($d in 'lib', 'steps') { Copy-Item -LiteralPath (Join-Path $engine $d) -Destination $heard -Recurse }
$libFile = Join-Path $heard 'lib\JulesLocal.ps1'; $libText = [IO.File]::ReadAllText($libFile, [Text.Encoding]::UTF8); $nowhere = "'http://127.0.0.1:9'"
$swapped = @([regex]::Matches($libText, [regex]::Escape($nowhere))).Count -eq 1
[IO.File]::WriteAllText($libFile, $libText.Replace($nowhere, "'http://127.0.0.1:$port'"), (New-Object Text.UTF8Encoding($true)))
function Invoke-Step45([string[]]$More = @(), [string]$From = $engine) {
    $o = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $From 'steps\45-Install-JulesLocal.ps1') -Client $client -VendorDir $JulesLocalVendor -BinDir $ours -VaultParent $homeDir @More 2>&1 | Out-String
    $r = [pscustomobject]@{ Code = $LASTEXITCODE; Out = $o }
    Write-Host "`n>>>>>> step 45 $($More -join ' ')`n$o<<<<<< exit $($r.Code)"
    return $r
}
try {
# ---------------------------------------------------------------- 1. step 45, again, and taken back
Set-Config $vault; Py make $old $wheel; $sha = Get-Sha $old
Assert ((Py show $old) -eq 'ok 53 500' -and (Get-Beside $old) -eq 'jules-local.sqlite' -and -not (Test-Path -LiteralPath $new)) "control: the old file has 53 waiting entries and 500 rows of another program, the new place is empty ($(Py show $old))"
$plans = @(@('-WhatIf'), @('-WhatIf', '-Channel', 'https://127.0.0.1/none') | ForEach-Object { , $_ } | ForEach-Object { Invoke-Step45 $_ })
Assert ($plans.Count -eq 2 -and -not @($plans | Where-Object { $_.Code -ne 0 -or $_.Out -notmatch 'PLAN\s+alten Speicher von jules-local kopieren' }).Count -and (Get-Sha $old) -eq $sha -and -not (Test-Path -LiteralPath $new)) "1. -WhatIf, also of a download: the copy is planned, and none is made (exit $(($plans | ForEach-Object { $_.Code }) -join ', '))"
$r = Invoke-Step45; $new1 = Get-Sha $new
Assert ($r.Code -eq 0 -and $r.Out -match 'OK\s+MCP-Server antwortet' -and (Get-Sha $old) -eq $sha -and (Get-Beside $old) -eq 'jules-local.sqlite') "1. step 45: the server answers, and the old file is byte for byte where it was, nothing beside it (exit $($r.Code), $(Get-Beside $old))"
Assert ((Py show $new) -eq 'ok 53 500' -and (Get-Beside $new) -eq 'jules-local.sqlite' -and $r.Out -match 'OK\s+alter Speicher von jules-local kopiert: ') "1. the new place holds the same: $(Py show $new) ($(Get-Beside $new))"
Assert ((Py held $new) -eq '53 53.0' -and $r.Out -match 'HINWEIS\s+noch nicht gesendet, aus der Zeit vor der Kopie: 53\. .*revive') "1. what waits is held in the copy, and the step says how many and how to release one ($(Py held $new))"
$hint = [regex]::Match($r.Out, '& "([^"]+)" cache queue revive <Nummer>').Groups[1].Value
Assert ($hint -and (Test-Path -LiteralPath $hint)) "1. the program it names is there, by its whole path: $hint"
if (-not $hint) { $hint = Join-Path $ours 'jules.exe' }   # red above; what follows runs on
Assert (-not @(Get-Calls).Count) "1. the platform got no call, although her configuration has a key ($(@(Get-Calls).Count): $((@(Get-Calls) | Select-Object -First 4) -join ', '))"
Assert (-not @(Get-ChildItem -LiteralPath $temp -Force -Filter 'jules-setup*').Count) "1. nothing of the check is left in the temp folder ($(@(Get-ChildItem -LiteralPath $temp -Force -Filter 'jules-setup*' | ForEach-Object { $_.Name }) -join ', '))"
$r = Invoke-Step45
Assert ($r.Code -eq 0 -and $r.Out -match 'schon aus diesem Commit installiert' -and $r.Out -notmatch 'alter Speicher' -and (Get-Sha $old) -eq $sha -and (Get-Sha $new) -eq $new1) "1. again: both files as they were (exit $($r.Code))"
Set-Config $vault ''
$toolPy = Join-Path $tools 'jules-local\Scripts\python.exe'; $site = Join-Path $tools 'jules-local\Lib\site-packages'; $credentials = Join-Path $homeDir '.config\jules\credential-cache.json'
foreach ($place in 'the environment, under both names', 'the Credential Manager', 'the credential cache') {
    $was = @(Get-Calls).Count; $there = ''
    try {
        if ($place -like 'the env*') { $env:JULES_API_KEY = 'made-up-key-of-a-test'; $env:DEVCLI_API_KEY = 'made-up-key-of-a-test'; $env:DEVCLI_API_URL = $env:JULES_API_URL }
        elseif ($place -like '*Manager') {
            [IO.File]::WriteAllText((Join-Path $site 'zz_store.py'), "import jules_local.key_store as k`nk.platform_key_lookup = lambda *a, **b: ('made-up-key-of-a-test', 'os-store')`n")
            [IO.File]::WriteAllText((Join-Path $site 'zz_store.pth'), "import zz_store`n")
        }
        else { & $toolPy -c "from jules_local.secrets_cache import store; store('JULES_API_KEY', 'made-up-key-of-a-test')" }
        $there = "$(& $toolPy -c $(if ($place -like '*cache') { "from jules_local.secrets_cache import load; print(load('JULES_API_KEY'))" } else { "from jules_local.config import load_config; print(load_config().api_key)" }) 2>$null)".Trim()
        $r = Invoke-Step45 @() $heard
    }
    finally {
        Remove-Item Env:JULES_API_KEY, Env:DEVCLI_API_KEY, Env:DEVCLI_API_URL -ErrorAction SilentlyContinue
        Remove-Item -LiteralPath (Join-Path $site 'zz_store.py'), (Join-Path $site 'zz_store.pth'), $credentials -Force -ErrorAction SilentlyContinue
    }
    $calls = @(Get-Calls | Select-Object -Skip $was)
    Assert ($swapped -and $there -eq 'made-up-key-of-a-test' -and $r.Code -eq 0 -and $r.Out -match 'OK\s+MCP-Server antwortet' -and -not $calls.Count) "1. a key in $($place): jules-local can read it there, and the platform got no call ($($calls.Count): $(($calls | Select-Object -First 2) -join ', '))"
}
Set-Config $vault
$r = Invoke-Step45 @('-Uninstall', '-WhatIf')
Assert ($r.Code -eq 0 -and $r.Out -match 'PLAN\s+die Kopie des alten Speichers entfernen' -and (Get-Sha $new) -eq $new1) "1. -Uninstall -WhatIf: the copy is planned to go, and is there (exit $($r.Code))"
[IO.File]::WriteAllText((Join-Path $stand 'uv.cmd'), "@if `"%1 %2`"==`"tool uninstall`" (echo error: the folder is in use& exit /b 2)`r`n@`"$uv`" %*`r`n", (New-Object Text.ASCIIEncoding))
$r = Invoke-Step45 @('-Uninstall'); Remove-Item -LiteralPath (Join-Path $stand 'uv.cmd')
Assert ($r.Code -eq 1 -and $r.Out -match 'FEHLT\s+uv tool uninstall' -and (Test-Path -LiteralPath $hint) -and (Get-Sha $new) -eq $new1 -and $r.Out -match 'HINWEIS\s+die Kopie des alten Speichers bleibt') "1. -Uninstall while Windows still holds jules-local: that stays, and its copy with it (exit $($r.Code))"
$r = Invoke-Step45 @('-Uninstall')
Assert ($r.Code -eq 0 -and (Get-Sha $old) -eq $sha -and -not (Test-Path -LiteralPath $hint) -and -not (Test-Path -LiteralPath $new) -and $r.Out -match 'die Kopie des alten Speichers entfernt') "1. -Uninstall: the untouched copy is gone, the old file is there (exit $($r.Code))"

# ---------------------------------------------------------------- 2. somebody has the old file open
$ready = Join-Path $Root 'ready'; $stop = Join-Path $Root 'stop'; $holdOut = Join-Path $Root 'hold.txt'
function Start-Holder([string]$File) {
    Remove-Item -LiteralPath $ready, $stop -ErrorAction SilentlyContinue
    $h = Start-Process -FilePath $py -ArgumentList '-I', "`"$tool`"", 'hold', "`"$File`"", "`"$ready`"", "`"$stop`"" -WindowStyle Hidden -PassThru -RedirectStandardOutput $holdOut
    for ($i = 0; $i -lt 40 -and -not (Test-Path -LiteralPath $ready); $i++) { Start-Sleep -Milliseconds 250 }
    return $h
}
$hold = Start-Holder $old
$wal = (Get-Item -LiteralPath "$old-wal" -ErrorAction SilentlyContinue).Length; $walSha = Get-Sha "$old-wal"
$r = Invoke-Step45
Assert ($wal -gt 0 -and $r.Code -eq 0 -and (Py show $new) -eq 'ok 54 500' -and (Get-Sha $old) -eq $sha -and (Get-Sha "$old-wal") -eq $walSha) "2. the old file open in another program: the entry that only its -wal holds comes along, neither file changes (exit $($r.Code), $(Py show $new))"
[IO.File]::WriteAllText($stop, 'x'); [void]$hold.WaitForExit(20000)
Assert ("$(Get-Content -LiteralPath $holdOut -Raw)" -match 'went on 501' -and (Py show $old) -eq 'ok 54 501') "2. that program goes on writing into the old file ($(Py show $old))"
$sha = Get-Sha $old

# ---------------------------------------------------------------- 3. the first real start, as Claude Code makes it
function Start-Real([string]$Until) {
    # as the entry of step 50 starts it; it ends some seconds after the stub got a call like -Until
    $psi = New-Object Diagnostics.ProcessStartInfo (Join-Path $ours 'jules-local-mcp.exe'); $psi.UseShellExecute = $false; $psi.CreateNoWindow = $true
    $psi.RedirectStandardInput = $true; $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true
    foreach ($kv in @('JULES_API_KEY', 'made-up-key-of-a-test'), @('JULES_API_URL', "http://127.0.0.1:$port"), @('JULES_VAULT_ROOT', $vault), @('JULES_AGENT_NAME', 'test')) { $psi.EnvironmentVariables[$kv[0]] = $kv[1] }
    $was = @(Get-Calls).Count
    $srv = [Diagnostics.Process]::Start($psi); $null = $srv.StandardOutput.ReadToEndAsync(); $null = $srv.StandardError.ReadToEndAsync()
    $srv.StandardInput.WriteLine('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}'); $srv.StandardInput.Flush()
    for ($i = 0; $i -lt 60 -and -not @(Get-Calls | Select-Object -Skip $was | Where-Object { $_ -like $Until }).Count; $i++) { Start-Sleep -Milliseconds 500 }
    Start-Sleep -Seconds 4
    $srv.StandardInput.Close(); if (-not $srv.WaitForExit(20000)) { $srv.Kill(); $srv.WaitForExit() }
    return @(Get-Calls | Select-Object -Skip $was)
}
$free = & $hint cache queue revive 1 2>&1 | Out-String
$got = @(Start-Real '*/api/waiting/*'); $sent = @($got | Where-Object { $_ -like '*/api/waiting/*' })
Assert (($sent -join ' ') -eq 'POST /api/waiting/0') "3. the first real start sends the one entry released with jules cache queue revive 1, and no other ($($sent -join ', '); $("$free".Trim()))"
Assert ($got.Count -gt 1 -and (Get-Sha $old) -eq $sha -and (Get-Beside $old) -eq 'jules-local.sqlite') "3. it leaves the old file where it is (control: $($got.Count) calls with her key)"
$r = Invoke-Step45 @('-Uninstall')
Assert ($r.Code -eq 0 -and (Get-Sha $old) -eq $sha -and (Test-Path -LiteralPath $new) -and $r.Out -match 'bleibt: ') "3. -Uninstall after that: the old file is there, and what jules-local has used since stays too (exit $($r.Code))"

# ---------------------------------------------------------------- 4. an old file that cannot be read
Clear-New; $lock = [IO.File]::Open($old, 'Open', 'ReadWrite', 'None'); $before = @(Get-Calls).Count
try { $r = Invoke-Step45 } finally { $lock.Dispose() }
Assert ($r.Code -eq 1 -and $r.Out -match 'FEHLT\s+der alte Speicher von jules-local liess sich nicht kopieren, er ist unver' -and $r.Out -match 'Claude Code bis dahin geschlossen lassen' -and $r.Out -notmatch 'MCP-Server (antwortet|pr.fen)' -and @(Get-Calls).Count -eq $before) "4. an old file nobody may read: FEHLT with the reason, and the new version is not started (exit $($r.Code))"
Assert ((Get-Sha $old) -eq $sha -and (Get-Beside $new) -in 'no folder', '') "4. the old file is as it was, and nothing half done lies at the new place ($(Get-Beside $new))"
$r = Invoke-Step45
Assert ($r.Code -eq 0 -and (Py show $new) -eq 'ok 54 501' -and (Get-Sha $old) -eq $sha -and $r.Out -match 'OK\s+MCP-Server antwortet') "4. once it can be read, the same command goes through (exit $($r.Code), $(Py show $new))"
Clear-New; $good = [IO.File]::ReadAllBytes($old)
foreach ($how in 'a page in the middle destroyed', 'no database at all') {
    if ($how -like 'a page*') { Py break $old } else { [IO.File]::WriteAllText($old, 'kein Speicher') }
    $bad = Get-Sha $old
    $r = Invoke-Step45
    Assert ($bad -ne $sha -and $r.Code -eq 0 -and $r.Out -match 'HINWEIS\s+der alte Speicher von jules-local ist besch' -and $r.Out -match 'OK\s+MCP-Server antwortet' -and (Get-Beside $new) -in 'no folder', '' -and (Get-Sha $old) -eq $bad -and (Get-Beside $old) -eq 'jules-local.sqlite') "4. a damaged old file, $($how): a HINWEIS, the step goes on, no copy, the file stays (exit $($r.Code), $(Get-Beside $old))"
    $got = @(Start-Real '*heartbeat*')
    Assert ($got.Count -and -not @($got | Where-Object { $_ -like '*/api/waiting/*' }).Count -and (Get-Sha $old) -eq $bad -and (Get-Beside $new) -match 'jules-local\.sqlite') "4. the first real start after it begins empty and leaves the damaged file alone ($($got.Count) calls)"
    Clear-New; [IO.File]::WriteAllBytes($old, $good)
}

# ---------------------------------------------------------------- 5. where her configuration says, and no old file
Clear-New; $other = Join-Path $homeDir 'Dokumente\Vault'; $old2 = Join-Path $other '.Life\cache\battlestation\jules-local.sqlite'; New-Item -ItemType Directory -Force (Split-Path $old2) | Out-Null
Move-Item -LiteralPath $old $old2; Set-Config $other; Py module $old2; $sha = Get-Sha $old2
$hold = Start-Holder $old2; Stop-Process -Id $hold.Id -Force; $hold.WaitForExit(); $wal = (Get-Item -LiteralPath "$old2-wal" -ErrorAction SilentlyContinue).Length; $walSha = Get-Sha "$old2-wal"
$r = Invoke-Step45
Assert ($wal -gt 0 -and $r.Code -eq 0 -and (Py show $new) -eq 'ok 55 501' -and (Get-Sha $old2) -eq $sha -and (Get-Sha "$old2-wal") -eq $walSha) "5. the old file in the vault her configuration names, its last entry still in the -wal of a program that was ended hard, one table of a module Python does not have: copied with it, and both stay as they are (exit $($r.Code), $(Py show $new))"
Clear-New; Remove-Item -Path "$old2*"; $before = @(Get-Calls).Count
$r = Invoke-Step45
Assert ($r.Code -eq 0 -and $r.Out -notmatch 'Speicher von jules-local' -and -not (Test-Path -LiteralPath (Join-Path $local 'jules')) -and @(Get-Calls).Count -eq $before -and $r.Out -match 'OK\s+MCP-Server antwortet') "5. no old file: not a word about it, no new folder, no call, and the server answers (exit $($r.Code))"
}
finally {
    [IO.File]::WriteAllText((Join-Path $stubDir 'stop'), 'x'); [IO.File]::WriteAllText((Join-Path $Root 'stop'), 'x')
    if (-not $stub.WaitForExit(5000)) { Stop-Process -Id $stub.Id -Force -ErrorAction SilentlyContinue }
}
Write-Host ''
$want = 29   # with a new check this number changes: a check that broke off does not count as held
$ran = $script:passes + $script:fails
if ($ran -ne $want) { $script:fails++; Write-Host "FAIL  this file has $want checks, and $ran of them ran" -ForegroundColor Red }
Write-Host ("{0} passed, {1} failed; {2}, PowerShell {3}, {4} s" -f $script:passes, $script:fails, $which, $PSVersionTable.PSVersion, [math]::Round(((Get-Date) - $t0).TotalSeconds, 1))
if ($script:fails) { exit 1 } else { exit 0 }
