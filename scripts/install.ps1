# Jules.Solutions Installer: the download script for Windows.
# Usage: irm auth.jules.solutions/install | iex
#
# It takes the installer of the latest release for this PC, checks it against the release's checksums.txt, and starts it.
# When the check fails, nothing is started. The download is removed at the end.
# auth.jules.solutions serves this file from the main branch: a change is live within minutes of its merge.
#
# Everything runs in a scope of its own: with iex, its variables would stay in the user's window. It never calls exit,
# which would close that window before he can read why. ASCII only: Windows PowerShell 5.1 reads it without a BOM.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'   # the progress bar makes a download in 5.1 many times slower
    $base = 'https://github.com/Jules-Solutions/jules-installer/releases/latest/download'
    $dir = Join-Path ([IO.Path]::GetTempPath()) ('jules-setup-' + [Guid]::NewGuid().ToString('N'))

    Write-Host 'Jules.Solutions Installer' -ForegroundColor Cyan
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        New-Item -ItemType Directory -Path $dir | Out-Null   # a new folder: nothing an earlier run or somebody else left is in it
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
        $path = Join-Path $dir $file
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$file" -OutFile $path
        $got = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($got -cne $want) { throw 'The download does not match its checksum.' }

        Write-Host ''
        if ($file -like '*.exe') {
            $p = Start-Process -FilePath $path -PassThru   # a program with a window of its own: wait for it here
            $p.WaitForExit()
            $global:LASTEXITCODE = $p.ExitCode
        } else {
            $out = Join-Path $dir 'files'
            Expand-Archive -LiteralPath $path -DestinationPath $out
            $exe = Join-Path $out 'jules-setup.exe'   # at the top of the zip, nowhere else
            if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { throw "$file holds no jules-setup.exe." }
            & $exe
        }
    }
    catch {
        $global:LASTEXITCODE = 1
        Write-Host "Error: $($_.Exception.Message)" -ForegroundColor Red
        Write-Host 'The installer was not started, or it ended early. Please try again in a few minutes.' -ForegroundColor Yellow
    }
    finally {
        Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
