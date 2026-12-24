# On a throwaway Windows: the public install line fetches the built 0.4.2 and starts it, and the released v0.4.1 says by
# itself that 0.4.2 is there. GitHub is played by standin.py for this machine alone.
$ErrorActionPreference = 'Stop'
$script:bad = 0
function Test-That([string]$What, [bool]$Ok) {
    Write-Host "$(if ($Ok) { 'ok  ' } else { 'FAIL' }) $What"
    if (-not $Ok) { $script:bad++ }
}
function Get-Screen([string]$Program) {
    $s = python tools/try/screen.py 9 $Program | Out-String
    Write-Host $s
    $s
}
python -m pip install -q pywinpty
$env:PYTHONUTF8 = '1'
Expand-Archive (Get-Item out\*_windows_amd64.zip) new
Expand-Archive (Get-Item out\old\*_windows_amd64.zip) old
$new = (Resolve-Path new\jules-setup.exe).Path
$old = (Resolve-Path old\jules-setup.exe).Path
$sha = (Get-FileHash $new).Hash
$v = "$(& $new --version)"
Write-Host "old: $(& $old --version)"
Write-Host "new: $v"
Test-That 'the built file says 0.4.2' ($v -match '\b0\.4\.2\b')
$env:USERPROFILE = (New-Item -ItemType Directory home -Force).FullName

Write-Host '--- control: v0.4.1 with the real GitHub'
$s = Get-Screen $old
Test-That 'its screen came up and it ended' ($s -match 'ended: True' -and $s -match 'Jules')
Test-That 'no notice while 0.4.1 is the newest' ($s -notmatch 'Update available')

# The advertised address serves main's script to PowerShell. Read before GitHub is played here.
$served = (powershell.exe -NoProfile -Command '(irm https://auth.jules.solutions/install) -replace "`r", ""' | Out-String).Trim() -replace "`r", ''
$main = (Invoke-RestMethod 'https://raw.githubusercontent.com/Jules-Solutions/jules-installer/main/scripts/install.ps1').Trim() -replace "`r", ''
Test-That "the advertised address serves main's install.ps1 ($($served.Length) characters)" ($served -ceq $main)

# From here on this machine takes the stand-in for GitHub.
$openssl = 'C:\Program Files\Git\usr\bin\openssl.exe'
& $openssl req -x509 -newkey rsa:2048 -nodes -keyout key.pem -out cert.pem -days 2 -subj '/CN=stand-in' -addext 'subjectAltName=DNS:api.github.com,DNS:github.com' 2>$null
Import-Certificate cert.pem -CertStoreLocation Cert:\LocalMachine\Root | Out-Null
$srv = Start-Process python -ArgumentList 'tools/try/standin.py', 'out', 'cert.pem', 'key.pem', 'out/release.json', 'requests.txt' -PassThru -NoNewWindow
Add-Content "$env:SystemRoot\System32\drivers\etc\hosts" "`r`n127.0.0.1 api.github.com`r`n127.0.0.1 github.com"
Clear-DnsClientCache
Start-Sleep 3

# The public line as a person types it, in Windows PowerShell 5.1.
function Test-Line([string]$What) {
    Write-Host "--- the public install line, $What"
    $folder = Join-Path $env:TEMP 'jules-setup'
    if (Test-Path $folder) { Remove-Item (Join-Path $folder '*') -Force }
    $line = '-NoProfile -ExecutionPolicy Bypass -Command "irm https://auth.jules.solutions/install | iex"'
    $p = Start-Process powershell.exe -ArgumentList $line -PassThru -RedirectStandardOutput line.txt -RedirectStandardError line.err -WindowStyle Hidden
    $at = $null
    for ($i = 0; $i -lt 240 -and -not $at; $i++) {
        Start-Sleep -Milliseconds 250
        $at = Get-Process jules-setup -ErrorAction Ignore | Select-Object -First 1 -ExpandProperty Path
        if ($p.HasExited) { break }
    }
    Get-Process jules-setup -ErrorAction Ignore | Stop-Process -Force
    if (-not $p.WaitForExit(20000)) { $p.Kill() }
    Write-Host (Get-Content line.txt, line.err | Out-String)
    $got = Get-ChildItem $folder -Filter jules-setup.exe -Recurse -ErrorAction Ignore | Select-Object -First 1
    $gotSha = if ($got) { (Get-FileHash $got.FullName).Hash } else { 'nothing' }
    Test-That "it fetched the built file: $gotSha = $sha" ($gotSha -eq $sha)
    Test-That "it started it: $at" ([bool]$at -or (Get-Content line.txt -Raw) -match 'Press Enter|Jules.Solutions Setup')
}
# Windows' own module path, as in a window she opens; this script's own is PowerShell 7's.
$env:PSModulePath = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')
$env:GH_TOKEN = 'not-a-token'
Test-Line 'on a PC with the GitHub CLI signed in'
$env:GH_TOKEN = $null
$env:Path = ($env:Path -split ';' | Where-Object { $_ -and -not (Test-Path (Join-Path $_ 'gh.exe')) }) -join ';'
Test-That 'the GitHub CLI is out of the way' (-not (Get-Command gh -ErrorAction Ignore))
Test-Line 'on a PC without the GitHub CLI, as most are'

Write-Host '--- the released v0.4.1, once 0.4.2 is out'
$s = Get-Screen $old
Test-That 'it says that 0.4.2 is there' ($s -match 'Update available: v0\.4\.2 \(current: v?0\.4\.1\)')
Test-That 'with the address of the release' ($s -match 'https://github\.com/Jules-Solutions/jules-installer/releases/tag/v0\.4\.2')

Write-Host '--- control: 0.4.2 itself'
$s = Get-Screen $new
Test-That 'its screen came up and it ended' ($s -match 'ended: True' -and $s -match 'Jules')
Test-That 'it says nothing of an update' ($s -notmatch 'Update available')

Write-Host '--- what the stand-in was asked'
Get-Content requests.txt
Stop-Process -Id $srv.Id -Force
exit $script:bad
