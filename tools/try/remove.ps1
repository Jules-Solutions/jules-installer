# What the real uv does with a tool that runs when it is removed, and what step 45 -Uninstall makes of what is left.
# Twice: with the tool running, and with one start file that nobody runs and nobody can delete, as a virus scanner has it for
# a moment. -Left: how many start files are expected to stay after the step in the second case; none in the first. Exit 0: as
# expected.
param([int]$Left)
$ErrorActionPreference = 'Continue'; $root = Join-Path $env:RUNNER_TEMP "J$([char]0xFC)rg M$([char]0xFC)ller"   # as a person's folder is called; $bin = "$root\bin"; $tools = "$root\tools"; $src = "$root\src"
New-Item -ItemType Directory -Force "$src\jules_local", $bin, "$root\home\Test.Life" | Out-Null
$u8 = New-Object Text.UTF8Encoding($false)
[IO.File]::WriteAllText("$src\pyproject.toml", "[project]`nname = `"jules-local`"`nversion = `"9.9.9`"`nrequires-python = `">=3.12`"`n[project.scripts]`njules = `"jules_local:main`"`njules-local-mcp = `"jules_local:main`"`n[build-system]`nrequires = [`"hatchling`"]`nbuild-backend = `"hatchling.build`"`n", $u8)
[IO.File]::WriteAllText("$src\jules_local\__init__.py", "import time`ndef main():`n    print('up', flush=True); time.sleep(600)`n", $u8)
$env:UV_TOOL_DIR = $tools; $env:UV_TOOL_BIN_DIR = $bin
function Show([string]$What, [scriptblock]$Do) {
    $o = @(& $Do 2>&1 | ForEach-Object { "$_" }); "== ${What}: exit $LASTEXITCODE"; $o | ForEach-Object { "   $_" }
    "   start files: $(@(Get-ChildItem $bin -Filter *.exe -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join ', ')"
    $e = @(Get-ChildItem "$tools\jules-local" -Recurse -Force -File -ErrorAction SilentlyContinue); "   environment: there $(Test-Path "$tools\jules-local"), $($e.Count) files, receipt $(Test-Path "$tools\jules-local\uv-receipt.toml"): $(@($e | Select-Object -First 6 | ForEach-Object { $_.FullName.Substring("$tools\jules-local\".Length) }) -join ', ')"
}
"$(uv --version), $([Environment]::OSVersion.VersionString), PowerShell $($PSVersionTable.PSVersion)"
Show 'install' { uv tool install --python 3.12 $src }
$p = Start-Process "$bin\jules-local-mcp.exe" -PassThru -WindowStyle Hidden; Start-Sleep 5
"running: $(@(Get-Process | Where-Object { $_.Path -like "$root*" } | ForEach-Object { $_.Path.Substring($root.Length) }) -join ', ')"
Show 'uv tool uninstall while it runs' { uv tool uninstall jules-local }
Show 'the installed program afterwards' { cmd /c "`"$bin\jules.exe`" 2>&1 < nul" | Select-Object -First 3 }
Get-Process | Where-Object { $_.Path -like "$root*" } | Stop-Process -Force; Start-Sleep 2
$client = "$root\test.psd1"
[IO.File]::WriteAllText($client, "@{`n ClientId = 'test'; PersonName = 'Test Person'; FirstName = 'Test'; VaultName = 'Test.Life'; VaultParent = '$root\home'; LauncherName = 'js'`n PlatformMcpUrl = 'https://mcp.jules.solutions/mcp/'; PlatformHealthUrl = 'https://mcp.jules.solutions/health'; PlatformApiUrl = 'https://mcp.jules.solutions'`n PlatformKeyEnv = 'JULES_API_KEY'; PlatformKeyRef = ''; JulesLocalBinDir = '$bin'; JulesLocalAgentName = 'test'; M365ClientId = ''; M365TenantId = ''`n SupportKeyFile = 'keys\jules-support.pub'; SupportKeyLabel = 'jules-solutions-support'; ExtraPackages = @()`n}`n", (New-Object Text.UTF8Encoding($true)))
$env:JULES_SETUP_STATE = "$root\state.json"
[IO.File]::WriteAllText($env:JULES_SETUP_STATE, (@{ version = 1; julesLocal = @{ version = '9.9.9'; commit = ('a' * 40); binDir = $bin; toolDir = $tools; installed = '2026-12-01' } } | ConvertTo-Json -Depth 5), $u8)
$exe = (Get-Process -Id $PID).Path
Show 'step 45 -Uninstall once it ended' { & $exe -NoProfile -ExecutionPolicy Bypass -File engine\windows\steps\45-Install-JulesLocal.ps1 -Client $client -Uninstall -VendorDir "$root\none" -BinDir $bin -ToolDir $tools -ConfigPath "$root\config.toml" -VaultParent "$root\home" }
function Get-Left { @(Get-ChildItem $bin -Filter *.exe -ErrorAction SilentlyContinue).Count }
$n1 = Get-Left; Show 'uv tool uninstall once more' { uv tool uninstall jules-local }
"FIRST CASE: start files left after the step: $n1 (expected 0), environment there: $(Test-Path "$tools\jules-local")"

[IO.File]::WriteAllText($env:JULES_SETUP_STATE, (@{ version = 1; julesLocal = @{ version = '9.9.9'; commit = ('a' * 40); binDir = $bin; toolDir = $tools; installed = '2026-12-01' } } | ConvertTo-Json -Depth 5), $u8)
Show 'install again' { uv tool install --python 3.12 $src }
# beside ours: a start file uv made for a jules-local in another place, which works and stays
$env:UV_TOOL_DIR = "$root\else"; $env:UV_TOOL_BIN_DIR = "$root\elsebin"; uv tool install --python 3.12 $src 2>&1 | Out-Null; $env:UV_TOOL_DIR = $tools; $env:UV_TOOL_BIN_DIR = $bin
Copy-Item -LiteralPath "$root\elsebin\jules.exe" -Destination "$bin\elsewhere.exe"
$h = [IO.File]::Open("$bin\jules-local-mcp.exe", 'Open', 'Read', 'ReadWrite')
Show 'uv tool uninstall while one start file cannot be deleted' { uv tool uninstall jules-local }
$h.Close()
Show 'step 45 -Uninstall once it can' { & $exe -NoProfile -ExecutionPolicy Bypass -File engine\windows\steps\45-Install-JulesLocal.ps1 -Client $client -Uninstall -VendorDir "$root\none" -BinDir $bin -ToolDir $tools -ConfigPath "$root\config.toml" -VaultParent "$root\home" }
$other = Test-Path -LiteralPath "$bin\elsewhere.exe"; $n2 = (Get-Left) - [int]$other; $rec = [bool]([IO.File]::ReadAllText($env:JULES_SETUP_STATE) | ConvertFrom-Json).julesLocal
"SECOND CASE: start files left after the step: $n2 (expected $Left), the one that works in another place is there: $other, record kept: $rec, environment there: $(Test-Path "$tools\jules-local")"
exit [int]($n1 -ne 0 -or $n2 -ne $Left -or -not $other -or $rec -or (Test-Path "$tools\jules-local"))
