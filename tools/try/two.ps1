param([Parameter(Mandatory)][string]$First, [Parameter(Mandatory)][string]$Second, [Parameter(Mandatory)][string]$Vendor, [string]$Root = (Join-Path $env:USERPROFILE "jl\two-$($PSVersionTable.PSVersion.Major)"), [switch]$Numbers)
$ErrorActionPreference = 'Continue'
function Stop-Here([string]$Why) { Write-Host "NOT RUN  $Why" -ForegroundColor Red; exit 3 }
$exe = (Get-Process -Id $PID).Path; $key = 'made-up-key-of-a-test'
if (@('JULES_API_KEY', 'DEVCLI_API_KEY', 'OP_SERVICE_ACCOUNT_TOKEN' | Where-Object { [Environment]::GetEnvironmentVariable($_) }).Count) { Stop-Here 'a key lies in the environment: this is not a throwaway Windows' }
$uv = (Get-Command uv -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1).Source; if (-not $uv) { Stop-Here 'uv not found' }
$py = "$(& $uv python find 3.12 | Select-Object -First 1)".Trim(); if (-not $py -or -not (Test-Path -LiteralPath $py)) { Stop-Here 'no Python 3.12 (uv python install 3.12)' }
$uvCache = "$(& $uv cache dir)".Trim(); $uvPython = "$(& $uv python dir)".Trim()
foreach ($e in $First, $Second) { if (-not (Test-Path -LiteralPath (Join-Path $e 'steps\45-Install-JulesLocal.ps1'))) { Stop-Here "no step 45 in $e" } }
if (-not (Test-Path -LiteralPath (Join-Path $Vendor 'manifest.json'))) { Stop-Here "no manifest.json in $Vendor" }
$Vendor = (Resolve-Path -LiteralPath $Vendor).Path; $m = [IO.File]::ReadAllText((Join-Path $Vendor 'manifest.json')) | ConvertFrom-Json; $wheel = Join-Path $Vendor $m.wheel
New-Item -ItemType Directory -Force $Root | Out-Null; $Root = (Resolve-Path -LiteralPath $Root).Path
if (@(Get-ChildItem -LiteralPath $Root -Force).Count) { Stop-Here "-Root is not empty: $Root" }
$utf8 = New-Object Text.UTF8Encoding($false); $tool = Join-Path $Root 'tool.py'
[IO.File]::WriteAllText($tool, @'
import ctypes, http.server, pathlib, shutil, socketserver, sqlite3, sys, tempfile, time, zipfile
from ctypes import wintypes as w
what, a = sys.argv[1], sys.argv[2:]; KEY = 'made-up-key-of-a-test'; TARGET = 'jules-local/platform-api-key'
class CRED(ctypes.Structure):
    _fields_ = [('Flags', w.DWORD), ('Type', w.DWORD), ('TargetName', w.LPWSTR), ('Comment', w.LPWSTR), ('LastWritten', w.FILETIME), ('Size', w.DWORD), ('Blob', ctypes.POINTER(ctypes.c_ubyte)),
                ('Persist', w.DWORD), ('AttributeCount', w.DWORD), ('Attributes', ctypes.c_void_p), ('TargetAlias', w.LPWSTR), ('UserName', w.LPWSTR)]
def there():  # 'none', 'ours', 'another' or the error; never the value
    dll = ctypes.WinDLL('advapi32', use_last_error=True); p = ctypes.POINTER(CRED)()
    if not dll.CredReadW(TARGET, 1, 0, ctypes.byref(p)):
        e = ctypes.get_last_error(); return 'none' if e == 1168 else f'error {e}'
    v = ctypes.string_at(p.contents.Blob, p.contents.Size); dll.CredFree(p); return 'ours' if v == KEY.encode() else 'another'
if what == 'cred':
    if a[0] == 'write' and there() == 'none':
        b = KEY.encode(); c = CRED(); c.Type = 1; c.TargetName = TARGET; c.Comment = 'a test, may go'; c.Size = len(b); c.Blob = (ctypes.c_ubyte * len(b)).from_buffer_copy(b); c.Persist = 2; c.UserName = 'JULES_API_KEY'
        ctypes.WinDLL('advapi32').CredWriteW(ctypes.byref(c), 0)
    if a[0] == 'delete' and there() == 'ours': ctypes.WinDLL('advapi32').CredDeleteW(TARGET, 1, 0)
    print(there())
elif what == 'make':  # <file> <wheel>: jules-local's own tables with 53 waiting entries, and 500 rows of another program
    f = pathlib.Path(a[0]); f.parent.mkdir(parents=True); c = sqlite3.connect(f); c.executescript(zipfile.ZipFile(a[1]).read('jules_local/cache/schema.sql').decode('utf-8')); c.execute('PRAGMA journal_mode = WAL')
    c.executemany("INSERT INTO write_back_queue (idempotency_key, target_service, endpoint, method, body, queued_at) VALUES (?, 'jules-api', ?, 'POST', x'7B7D', '2026-12-01T00:00:00.000Z')", [(f'k{i}', f'/api/waiting/{i}') for i in range(53)])
    c.execute('CREATE TABLE another (id INTEGER PRIMARY KEY, note TEXT)'); c.executemany('INSERT INTO another (note) VALUES (?)', [(f'row {i}',) for i in range(500)]); c.commit(); c.close()
elif what == 'show':  # <file>: read in a copy
    if not pathlib.Path(a[0]).exists(): print('no file')
    else:
        with tempfile.TemporaryDirectory() as d:
            for e in ('', '-wal'):
                if pathlib.Path(a[0] + e).exists(): shutil.copyfile(a[0] + e, d + '/f' + e)
            c = sqlite3.connect(d + '/f'); print(*[c.execute(f'SELECT count(*) FROM {t}').fetchone()[0] for t in ('write_back_queue', 'another')]); c.close()
elif what == 'stub':  # <folder>
    d = pathlib.Path(a[0])
    class H(http.server.BaseHTTPRequestHandler):
        def log_message(self, *x): pass
        def do(self):
            self.rfile.read(int(self.headers.get('Content-Length') or 0)); k = 'key' if any(KEY in v for v in self.headers.values()) else 'no-key'
            with open(d / 'calls.txt', 'a', encoding='utf-8') as f: f.write(f"{k} {self.command} {self.path.split('?')[0]}\n")
            self.send_response(200); self.send_header('Content-Type', 'application/json'); self.send_header('Content-Length', '2'); self.end_headers(); self.wfile.write(b'{}')
        do_GET = do_POST = do_PATCH = do_PUT = do_DELETE = do
    class S(http.server.ThreadingHTTPServer):
        def server_bind(self): socketserver.TCPServer.server_bind(self); self.server_name, self.server_port = self.server_address[:2]
    s = S(('127.0.0.1', 0), H); (d / 'port').write_text(str(s.server_port)); s.timeout = 0.5; end = time.time() + 3600
    while not (d / 'stop').exists() and time.time() < end: s.handle_request()
'@, $utf8)
function Py { & $py -I $tool @args 2>&1 | ForEach-Object { "$_" } }
$was = "$(Py cred look)"; if ($was -ne 'none') { Stop-Here "this Windows has a key of jules-local in its Credential Manager ($was)" }
foreach ($n in @([Environment]::GetEnvironmentVariables().Keys | Where-Object { $_ -match '^(JULES|DEVCLI|OP|UV)_' -or $_ -in 'XDG_BIN_HOME', 'XDG_CACHE_HOME' })) { Remove-Item "Env:$n" }
$stubDir = Join-Path $Root 's'; New-Item -ItemType Directory $stubDir | Out-Null; $callsFile = Join-Path $stubDir 'calls.txt'
$stub = Start-Process -FilePath $py -ArgumentList '-I', "`"$tool`"", 'stub', "`"$stubDir`"" -WindowStyle Hidden -PassThru
$port = ''; for ($i = 0; $i -lt 80 -and -not $port; $i++) { Start-Sleep -Milliseconds 250; if (Test-Path (Join-Path $stubDir 'port')) { $port = "$(Get-Content (Join-Path $stubDir 'port') -Raw)".Trim() } }
if (-not $port) { Stop-Here 'the listener did not start' }
function Get-Calls { if (Test-Path -LiteralPath $callsFile) { return @(Get-Content -LiteralPath $callsFile) }; return @() }
function Get-Sha([string]$Path) { if (Test-Path -LiteralPath $Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash } else { 'gone' } }
function Invoke-One([string]$Name, [string]$Engine) {
    $r = Join-Path $Root $Name; $homeDir = Join-Path $r 'h'; $local = Join-Path $homeDir 'AppData\Local'; $temp = Join-Path $r 'tmp'; $stand = Join-Path $r 'x'; $tools = Join-Path $r 't'; $bin = Join-Path $local 'JulesSolutions\jules-local\bin'; $copy = Join-Path $r 'e'
    New-Item -ItemType Directory -Force $local, (Join-Path $homeDir 'AppData\Roaming'), (Join-Path $homeDir '.config\devcli'), $temp, $stand, $copy, (Join-Path $homeDir 'Test.Life') | Out-Null
    foreach ($d in 'lib', 'steps') { Copy-Item -LiteralPath (Join-Path $Engine $d) -Destination $copy -Recurse }
    # where an engine names an address at which nothing listens, the listener stands in its place, so a request would be counted
    $f = Join-Path $copy 'lib\JulesLocal.ps1'; $t = [IO.File]::ReadAllText($f, [Text.Encoding]::UTF8); $named = $t.Contains("'http://127.0.0.1:9'")
    [IO.File]::WriteAllText($f, $t.Replace("'http://127.0.0.1:9'", "'http://127.0.0.1:$port'"), (New-Object Text.UTF8Encoding($true)))
    $env:USERPROFILE = $homeDir; $env:HOME = $homeDir; $env:LOCALAPPDATA = $local; $env:APPDATA = Join-Path $homeDir 'AppData\Roaming'; $env:TEMP = $temp; $env:TMP = $temp
    $env:UV_CACHE_DIR = $uvCache; $env:UV_PYTHON_INSTALL_DIR = $uvPython; $env:UV_TOOL_DIR = $tools; $env:XDG_BIN_HOME = Join-Path $homeDir '.local\bin'; $env:JULES_SETUP_STATE = Join-Path $r 'state.json'; $env:JULES_API_URL = "http://127.0.0.1:$port"
    [IO.File]::WriteAllText((Join-Path $stand 'glow.cmd'), "@echo glow version 2`r`n", $utf8); $env:Path = "$stand;$(Split-Path $uv);$script:path"
    $client = Join-Path $r 'test.psd1'; $vault = Join-Path $homeDir 'Test.Life'; $old = Join-Path $vault '.Life\cache\battlestation\jules-local.sqlite'
    [IO.File]::WriteAllText($client, "@{ ClientId = 'test'; PersonName = 'Test Person'; FirstName = 'Test'; VaultName = 'Test.Life'; VaultParent = '$homeDir'; LauncherName = 'js'; PlatformMcpUrl = 'http://127.0.0.1:$port/mcp/'; PlatformHealthUrl = 'http://127.0.0.1:$port/health'; PlatformApiUrl = 'http://127.0.0.1:$port'; PlatformKeyEnv = 'JULES_API_KEY'; PlatformKeyRef = ''; JulesLocalBinDir = '$bin'; JulesLocalAgentName = 'test'; M365ClientId = ''; M365TenantId = ''; SupportKeyFile = 'keys\jules-support.pub'; SupportKeyLabel = 'x'; ExtraPackages = @() }", (New-Object Text.UTF8Encoding($true)))
    [IO.File]::WriteAllText((Join-Path $homeDir '.config\devcli\config.toml'), "[auth]`napi_url = `"http://127.0.0.1:$port`"`n[local]`nvault_path = `"$($vault.Replace('\', '/'))`"`n", $utf8)
    Py make $old $wheel; $sha = Get-Sha $old; $before = "$(Py show $old)"; $n = @(Get-Calls).Count
    $o = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $copy 'steps\45-Install-JulesLocal.ps1') -Client $client -VendorDir $Vendor -BinDir $bin -VaultParent $homeDir 2>&1 | Out-String; $code = $LASTEXITCODE
    [IO.File]::WriteAllText((Join-Path $Root "$Name.txt"), $o, $utf8); Start-Sleep -Seconds 2; $calls = @(Get-Calls | Select-Object -Skip $n)
    $found = "$(& (Join-Path $tools 'jules-local\Scripts\python.exe') -c "from jules_local.config import load_config; print(load_config().api_key == '$key')" 2>$null)".Trim()
    return [pscustomobject]@{ Named = $named; Code = $code; Answers = ($o -match 'OK\s+MCP-Server antwortet'); Before = $before; After = "$(Py show $old)"; Same = ((Get-Sha $old) -eq $sha); New = "$(Py show (Join-Path $local 'jules\cache\jules-local.sqlite'))"; Calls = $calls.Count; WithKey = @($calls | Where-Object { $_ -like 'key *' }).Count; Head = (@($calls | Select-Object -First 3) -join ', '); Found = $found }
}
$script:path = $env:Path; $code = 1
try {
    $w = "$(Py cred write)"; if ($w -ne 'ours') { Write-Host "NOT RUN  the made-up key did not get into the Credential Manager ($w)" -ForegroundColor Red; $code = 3 }
    else {
        $a = Invoke-One '1' $First; $b = Invoke-One '2' $Second
        foreach ($x in @{ N = 'first '; R = $a }, @{ N = 'second'; R = $b }) {
            $r = $x.R
            if ($Numbers) { Write-Host "$($x.N) $($r.Code) $([int]$r.Named) $([int]$r.Answers) $([int]$r.Same) $([int]($r.New -eq '53 500')) $($r.Calls) $($r.WithKey) $($r.Found)" }
            else { Write-Host "$($x.N)  exit $($r.Code), server answers: $($r.Answers)`n        the file in the vault: before $($r.Before), after $($r.After), byte for byte the same: $($r.Same); the new place: $($r.New)`n        requests at the listener: $($r.Calls), with the made-up key: $($r.WithKey)  $($r.Head)`n        control, jules-local finds the key in the Credential Manager: $($r.Found)" }
        }
        $red = -not $a.Same -and $a.WithKey -gt 0 -and $a.Found -eq 'True' -and $a.Before -eq '53 500'
        $green = $b.Same -and -not $b.Calls -and $b.Found -eq 'True' -and $b.Before -eq '53 500' -and $b.New -eq '53 500' -and $b.Code -eq 0 -and $b.Answers -and $b.Named
        Write-Host "$(if ($red) { 'ok' } else { 'NOT AS EXPECTED' }): 1"; Write-Host "$(if ($green) { 'ok' } else { 'NOT AS EXPECTED' }): 2"
        if ($red -and $green) { $code = 0 }
    }
}
finally {
    $env:Path = $script:path; $left = "$(Py cred delete)"; Write-Host "the made-up key in the Credential Manager afterwards: $left"; if ($left -ne 'none') { $code = 1 }
    [IO.File]::WriteAllText((Join-Path $stubDir 'stop'), 'x'); if (-not $stub.WaitForExit(5000)) { Stop-Process -Id $stub.Id -Force -ErrorAction SilentlyContinue }
}
Write-Host "PowerShell $($PSVersionTable.PSVersion), exit $code"; exit $code
