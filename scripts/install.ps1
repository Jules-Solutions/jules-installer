# Jules.Solutions Installer — Windows Download Script
# Usage: irm https://raw.githubusercontent.com/Jules-Solutions/jules-installer/main/scripts/install.ps1 | iex
#
# Downloads the latest jules-setup.exe and runs it.

$ErrorActionPreference = "Stop"

$repo = "Jules-Solutions/jules-installer"
$tempDir = Join-Path $env:TEMP "jules-setup"
$exePath = Join-Path $tempDir "jules-setup.exe"

Write-Host "Jules.Solutions Installer" -ForegroundColor Cyan
Write-Host "Downloading latest release..." -ForegroundColor DarkGray

# Create temp directory.
New-Item -ItemType Directory -Force -Path $tempDir | Out-Null

try {
    # Get latest release info from GitHub API.
    $headers = @{ "Accept" = "application/vnd.github+json" }

    # If gh CLI is available, use its auth token for private repos.
    $token = $null
    if (Get-Command gh -ErrorAction SilentlyContinue) {
        $token = (gh auth token 2>$null)
        if ($token) {
            $headers["Authorization"] = "Bearer $token"
        }
    }

    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -Headers $headers

    # Detect architecture (default amd64; arm64 if running natively on ARM64).
    # GoReleaser ships per-arch assets named jules-setup_{version}_windows_{arch}.zip.
    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
    $assetPattern = "jules-setup_*_windows_${arch}.zip"

    $asset = $release.assets | Where-Object { $_.name -like $assetPattern } | Select-Object -First 1

    if (-not $asset) {
        throw "No binary found for windows/$arch in the latest release (expected $assetPattern)."
    }

    Write-Host "Version: $($release.tag_name)" -ForegroundColor DarkGray
    Write-Host "Platform: windows/$arch" -ForegroundColor DarkGray

    # Download the binary archive.
    $zipPath = Join-Path $tempDir "jules-setup.zip"
    $downloadHeaders = @{}
    if ($token) {
        $downloadHeaders["Authorization"] = "Bearer $token"
        $downloadHeaders["Accept"] = "application/octet-stream"
        $downloadUrl = "https://api.github.com/repos/$repo/releases/assets/$($asset.id)"
    } else {
        $downloadUrl = $asset.browser_download_url
    }

    Invoke-WebRequest -Uri $downloadUrl -OutFile $zipPath -Headers $downloadHeaders

    # Extract the archive (GoReleaser ships windows builds as zip-wrapped exe).
    Expand-Archive -Path $zipPath -DestinationPath $tempDir -Force
    Remove-Item $zipPath -Force

    # Locate the extracted exe.
    $exe = Get-ChildItem -Path $tempDir -Filter "jules-setup.exe" -Recurse | Select-Object -First 1
    if (-not $exe) {
        throw "jules-setup.exe not found in the archive after extraction."
    }

    Write-Host "Downloaded to: $($exe.FullName)" -ForegroundColor DarkGray
}
catch {
    Write-Host "Error: $_" -ForegroundColor Red
    Write-Host ""
    Write-Host "If the repo is private, make sure you're logged in with: gh auth login" -ForegroundColor Yellow
    # `irm ... | iex` runs these lines in the user's own PowerShell. `exit` there closes the window, and the error with
    # it; `throw` leaves it open, and `powershell -Command "irm ... | iex"` still ends with 1.
    if ($PSCommandPath) { exit 1 }
    throw "jules-setup was not started."
}

# Run the installer and wait for it alone, then check its exit code.
# Start-Process -Wait would also wait for anything it leaves running (a
# server it starts); `&` does not wait for a GUI-subsystem program.
# Reading Handle first keeps ExitCode in Windows PowerShell 5.1.
# (scripts/install_test.go runs the lines between the run markers.)
# >>> run
Write-Host ""
$proc = Start-Process -FilePath $exe.FullName -NoNewWindow -PassThru
$null = $proc.Handle
$proc.WaitForExit()
$code = $proc.ExitCode
if ($code -ne 0) {
    Write-Host ""
    Write-Host "jules-setup ended with exit code $code." -ForegroundColor Red
    if ($PSCommandPath) { exit $code } # exit and throw: as above
    throw "The installation did not finish."
}
# <<< run
