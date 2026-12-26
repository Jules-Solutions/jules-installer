# The Windows programs of the release under their names, in Downloads: -version, then a start as a double-click makes it,
# until its window with a real WebView2 stands. Exit 1 when one of them does not.
$bad = 0; $arm = $env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64'
$dir = Join-Path $env:USERPROFILE 'Downloads'; New-Item -ItemType Directory -Force $dir | Out-Null
$env:CGO_ENABLED = '0'
foreach ($p in @(@('amd64', 'Jules-Solutions-Installer.exe'), @('arm64', 'Jules-Solutions-Installer-arm64.exe'))) {
    if ($p[0] -eq 'arm64' -and -not $arm) { continue }
    $exe = Join-Path $dir $p[1]; $env:GOARCH = $p[0]
    & go build -mod=readonly -tags 'desktop,production,wv2runtime.error' -ldflags '-s -w' -o $exe ./cmd/jules-setup; if ($LASTEXITCODE) { exit 3 }
    $v = & $exe -version 2>&1 | Out-String; $c = $LASTEXITCODE
    $w = Start-Process -FilePath $exe -PassThru; $web = 0; $title = ''
    for ($i = 0; $i -lt 120 -and -not ($web -and $title); $i++) {
        Start-Sleep -Milliseconds 500; $w.Refresh(); if ($w.HasExited) { break }
        $title = $w.MainWindowTitle
        $web = @(Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'" | Where-Object { $_.ParentProcessId -eq $w.Id }).Count
    }
    $ok = $c -eq 0 -and $web -gt 0 -and $title -and -not $w.HasExited; if (-not $ok) { $bad++ }
    "$(if ($ok) { 'PASS' } else { 'FAIL' })  $($p[1]) on $env:RUNNER_ARCH ($([Runtime.InteropServices.RuntimeInformation]::OSArchitecture)): -version exit $c '$($v.Trim())', window '$title', WebView2 processes $web, ended $($w.HasExited)"
    if (-not $w.HasExited) { Stop-Process -Id $w.Id -Force; [void]$w.WaitForExit(10000) }
}
exit [int]($bad -gt 0)
