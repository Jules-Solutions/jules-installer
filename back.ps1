# The public line as a person types it, and what the version before says. Nothing here stands in for anything.
$ErrorActionPreference = 'Stop'
$script:bad = 0
function Test-That([string]$What, [bool]$Ok) { Write-Host "$(if ($Ok) { 'ok  ' } else { 'FAIL' }) $What"; if (-not $Ok) { $script:bad++ } }
function Get-Screen([int]$Seconds, [string[]]$Command) { $s = python screen.py $Seconds @Command | Out-String; Write-Host $s; $s }
python -m pip install -q pywinpty
$env:PYTHONUTF8 = '1'
$env:USERPROFILE = (New-Item -ItemType Directory home -Force).FullName
$rel = 'https://github.com/Jules-Solutions/jules-installer/releases/download'
foreach ($v in '0.4.1', '0.4.2') { Invoke-WebRequest "$rel/v$v/jules-setup_${v}_windows_amd64.zip" -OutFile "$v.zip"; Expand-Archive "$v.zip" $v }
$sum = (Get-FileHash 0.4.2\jules-setup.exe).Hash
$env:PSModulePath = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')
$env:GH_TOKEN = $null
$env:Path = ($env:Path -split ';' | Where-Object { $_ -and -not (Test-Path (Join-Path $_ 'gh.exe')) }) -join ';'
Write-Host '--- the public line, Windows PowerShell'
$s = Get-Screen 45 'powershell.exe', '-NoProfile', '-ExecutionPolicy', 'Bypass', '-NoExit', '-Command', 'irm https://auth.jules.solutions/install | iex'
Test-That 'it names v0.4.2' ($s -match 'Version: v0\.4\.2')
Test-That 'the installer came up' ($s -match 'to begin|Full install')
$got = Join-Path $env:TEMP 'jules-setup\jules-setup.exe'
Test-That 'the file is the one of the release' ((Test-Path $got) -and (Get-FileHash $got).Hash -eq $sum)
Test-That 'it says 0.4.2' ("$(& $got --version)" -match '\b0\.4\.2\b')
Write-Host '--- the version before'
$s = Get-Screen 12 (Resolve-Path 0.4.1\jules-setup.exe).Path
Test-That 'it says that v0.4.2 is there' ($s -match 'Update available: v0\.4\.2 \(current: v?0\.4\.1\)')
Write-Host '--- this version'
$s = Get-Screen 12 (Resolve-Path 0.4.2\jules-setup.exe).Path
Test-That 'its screen came up and it says nothing of an update' ($s -match 'Jules' -and $s -notmatch 'Update available')
exit $script:bad
