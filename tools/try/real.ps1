# The scripts with the real releases and with a release of this commit, which has the window, in a real terminal.
$ErrorActionPreference = 'Stop'
$script:bad = 0
function Test-That([string]$What, [bool]$Ok) {
    Write-Host "$(if ($Ok) { 'ok  ' } else { 'FAIL' }) $What"
    if (-not $Ok) { $script:bad++ }
}
python -m pip install -q pywinpty
$env:PYTHONUTF8 = '1'
$env:USERPROFILE = (New-Item -ItemType Directory home -Force).FullName
$env:GH_TOKEN = $null
go build -tags 'desktop,production,wv2runtime.error' -ldflags '-s -w -X github.com/Jules-Solutions/jules-installer/pkg/version.Version=9.9.9' -o jules-setup.exe ./cmd/jules-setup
if ($LASTEXITCODE) { exit 3 }
foreach ($d in 'zip', 'bare') { New-Item -ItemType Directory "srv\$d" -Force | Out-Null }
Compress-Archive jules-setup.exe 'srv\zip\jules-setup_9.9.9_windows_amd64.zip'
Copy-Item jules-setup.exe 'srv\bare\Jules-Solutions-Installer.exe'
foreach ($d in 'zip', 'bare') {
    $f = Get-ChildItem "srv\$d" | Select-Object -First 1
    [IO.File]::WriteAllText("$pwd\srv\$d\checksums.txt", "$((Get-FileHash $f.FullName).Hash.ToLower())  $($f.Name)`n")
}
$srv = Start-Process python -ArgumentList '-m', 'http.server', '8123', '--bind', '127.0.0.1', '-d', 'srv' -PassThru -RedirectStandardError srv.log -RedirectStandardOutput srv.out -WindowStyle Hidden
Start-Sleep 3
$script = [IO.File]::ReadAllText("$pwd\scripts\install.ps1")
$base = 'https://github.com/Jules-Solutions/jules-installer/releases/latest/download'
if (-not $script.Contains($base)) { exit 4 }
$modules = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')
function Get-Screen([string]$Shell, [string]$Text) {
    [IO.File]::WriteAllText("$pwd\typed.txt", $Text)
    $keep = $env:PSModulePath
    if ($Shell -like 'powershell*') { $env:PSModulePath = $modules }
    $s = python tools/try/screen.py 40 $Shell -NoProfile -ExecutionPolicy Bypass -NoExit -Command "[IO.File]::ReadAllText('$pwd\typed.txt') | iex; 'BACK AT THE PROMPT'" | Out-String
    $env:PSModulePath = $keep
    $running = @(Get-Process jules-setup, Jules-Solutions-Installer -ErrorAction Ignore)
    $running | Stop-Process -Force
    Write-Host $s
    $s
}
$left = { @(Get-ChildItem $env:TEMP -Directory -Filter 'jules-setup-*').Count }
foreach ($shell in 'powershell.exe', 'pwsh.exe') {
    foreach ($from in 'GitHub', 'zip', 'bare') {
        $text = if ($from -eq 'GitHub') { $script } else { $script.Replace($base, "http://127.0.0.1:8123/$from") }
        Write-Host "--- $shell, the release from $from"
        $s = Get-Screen $shell $text
        Test-That 'the terminal installer came up' ($s -match 'Full install' -or $s -match 'to begin')
        Test-That 'and the prompt came back' ($s -match 'BACK AT THE PROMPT')
        Test-That 'nothing is left' ((& $left) -eq 0)
    }
}
Write-Host '--- control: the release of this commit without the word --headless'
$cut = "{ `$start.ArgumentList = '--headless' }"
if (-not $script.Contains($cut)) { exit 5 }
$s = Get-Screen 'powershell.exe' ($script.Replace($base, 'http://127.0.0.1:8123/zip').Replace($cut, '{ }'))
Test-That 'no terminal installer' ($s -notmatch 'Full install' -and $s -notmatch 'to begin')
Write-Host "--- control: today's script on main, the GitHub CLI not signed in"
$s = Get-Screen 'powershell.exe' (Invoke-RestMethod 'https://raw.githubusercontent.com/Jules-Solutions/jules-installer/main/scripts/install.ps1')
Test-That 'it stops' ($s -match 'no oauth token' -and $s -notmatch 'Full install' -and $s -notmatch 'to begin')
Stop-Process -Id $srv.Id -Force
exit $script:bad
