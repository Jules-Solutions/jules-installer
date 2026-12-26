# Jules.Solutions Installer: the download script for Windows.
# Usage: irm https://auth.jules.solutions/install | iex
#
# It takes the installer of the latest release for this PC, checks it against the release's checksums.txt, and starts it.
# When the check fails, nothing is started. The download is removed at the end.
# auth.jules.solutions serves this file from the main branch: a change is live within minutes of its merge.
#
# Everything runs in a scope of its own: with iex, its variables would stay in the user's window. ASCII only: Windows
# PowerShell 5.1 reads it without a BOM.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'   # the progress bar makes a download in 5.1 many times slower
    $base = 'https://github.com/Jules-Solutions/jules-installer/releases/latest/download'
    $dir = Join-Path ([IO.Path]::GetTempPath()) ('jules-setup-' + [Guid]::NewGuid().ToString('N'))   # new and empty in every run
    $code = 1
    $failed = 'jules-setup was not started.'

    Write-Host 'Jules.Solutions Installer' -ForegroundColor Cyan
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        New-Item -ItemType Directory -Path $dir | Out-Null
        $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { 'arm64' } else { 'amd64' }

        # Its lines are "<sha256>  <file>". A release has the zip, or the program itself, one for every PC: Windows on ARM
        # runs it too.
        $list = Join-Path $dir 'checksums.txt'
        Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $list
        $file = $null
        foreach ($name in "jules-setup_[0-9A-Za-z.-]+_windows_$arch\.zip", 'Jules-Solutions-Installer\.exe') {
            foreach ($line in [IO.File]::ReadAllLines($list)) {
                if (-not $file -and $line -cmatch "^([0-9a-f]{64})  ($name)$") { $want = $Matches[1]; $file = $Matches[2] }
            }
        }
        if (-not $file) { throw "There is no installer for windows/$arch in the latest release." }

        Write-Host "Downloading $file ..." -ForegroundColor DarkGray
        $exe = Join-Path $dir $file
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$file" -OutFile $exe
        $got = (Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($got -cne $want) { throw 'The download does not match its checksum.' }
        if ($file -like '*.zip') {
            $out = Join-Path $dir 'files'
            Expand-Archive -LiteralPath $exe -DestinationPath $out
            $exe = Join-Path $out 'jules-setup.exe'   # at the top of the zip, nowhere else
            if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { throw "$file holds no jules-setup.exe." }
        }

        # This line is for the installer in the terminal; the download page is for the window. A release that has the window
        # opens it unless --headless is there, and one without it stops at a word it does not know. So its help is asked.
        $help = Join-Path $dir 'help.txt'
        $start = @{ FilePath = $exe; NoNewWindow = $true; PassThru = $true }
        $p = Start-Process @start -ArgumentList '--help' -RedirectStandardError $help -RedirectStandardOutput "$help.out"
        $p.WaitForExit()
        if ([IO.File]::ReadAllText($help) -match '(?m)^\s+-headless\b') { $start.ArgumentList = '--headless' }

        # Wait for the installer alone. Start-Process -Wait would also wait for anything it leaves running (a server it
        # starts); & does not wait for a program without a console. Reading Handle first keeps ExitCode in Windows
        # PowerShell 5.1.
        Write-Host ''
        $p = Start-Process @start
        $null = $p.Handle
        $p.WaitForExit()
        $code = $p.ExitCode
        $failed = if ($code -ne 0) { 'The installation did not finish.' }
        if ($failed) { Write-Host "`njules-setup ended with exit code $code." -ForegroundColor Red }
    }
    catch {
        Write-Host "Error: $($_.Exception.Message)" -ForegroundColor Red
        Write-Host 'Please try again in a few minutes.' -ForegroundColor Yellow
    }
    finally {
        Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
    }
    if ($failed) {
        # "irm ... | iex" runs these lines in the user's own PowerShell. exit there closes the window, and the error with
        # it; throw leaves it open, and powershell -Command "irm ... | iex" still ends with 1.
        if ($PSCommandPath) { exit $code }
        throw $failed
    }
}
