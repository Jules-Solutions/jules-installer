# Test-Parse.ps1 - parses every .ps1 of the Windows engine (engine\windows) with the PowerShell parser of the edition
# it runs in and checks that the files Windows PowerShell 5.1 reads without a BOM are ASCII only. Run it in both
# editions (CI does, on windows-latest):
#   powershell -NoProfile -File engine\windows\tools\Test-Parse.ps1
#   pwsh       -NoProfile -File engine\windows\tools\Test-Parse.ps1
# Exit 0: every file parses and is ASCII (or carries a BOM). Exit 1: a file failed; the lines above name it.

$root = Split-Path $PSScriptRoot -Parent
$fail = 0
$files = Get-ChildItem -LiteralPath $root -Recurse -File | Where-Object { ($_.Name -like '*.ps1' -or $_.Name -like '*.ps1.tmpl') -and $_.FullName -notmatch '\\\.git\\' }
foreach ($f in $files) {
    $tokens = $null; $errors = $null
    if ($f.Name -like '*.tmpl') {
        # templates are rendered as UTF-8 with BOM (setup\steps\70); parse the text as that file would be read
        $text = [IO.File]::ReadAllText($f.FullName, [Text.Encoding]::UTF8)
        [void][System.Management.Automation.Language.Parser]::ParseInput($text, [ref]$tokens, [ref]$errors)
    }
    else { [void][System.Management.Automation.Language.Parser]::ParseFile($f.FullName, [ref]$tokens, [ref]$errors) }
    $rel = $f.FullName.Substring($root.Length + 1)
    $bytes = [IO.File]::ReadAllBytes($f.FullName)
    $bom = $bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF
    $nonAscii = @($bytes | Where-Object { $_ -gt 127 }).Count
    if ($errors.Count) {
        $fail++
        foreach ($e in $errors) { Write-Host ("FAIL  {0}:{1}  {2}" -f $rel, $e.Extent.StartLineNumber, $e.Message) -ForegroundColor Red }
    }
    elseif ($nonAscii -and -not $bom -and $f.Name -notlike '*.tmpl') { $fail++; Write-Host "FAIL  $rel  $nonAscii non-ASCII bytes and no BOM (5.1 would misread it)" -ForegroundColor Red }
    else { Write-Host "OK    $rel" }
}
# Data files 5.1 reads (client profiles): non-ASCII needs a BOM too. The engine in jules-installer carries no client
# profiles (they stay in jules-setup), so the check runs where a clients folder exists.
$clientsDir = Join-Path $root 'clients'
$profiles = @(); if (Test-Path -LiteralPath $clientsDir) { $profiles = @(Get-ChildItem -LiteralPath $clientsDir -Filter *.psd1 -File) }
foreach ($f in $profiles) {
    $bytes = [IO.File]::ReadAllBytes($f.FullName)
    $bom = $bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF
    if (@($bytes | Where-Object { $_ -gt 127 }).Count -and -not $bom) { $fail++; Write-Host "FAIL  clients\$($f.Name)  non-ASCII without BOM" -ForegroundColor Red }
    else { Write-Host "OK    clients\$($f.Name)" }
}
# No green on screen (Jules's standing rule): no script prints in the console colours Green or DarkGreen. Case-sensitive,
# so the lowercase agent colour 'green' in the launcher's frontmatter check (a Claude Code value) does not count.
$greenRx = '-(Fore|Back)groundColor\s+(Dark)?Green\b|[''"](Dark)?Green[''"]'
$gr = 'Gr' + 'een'   # split, so this file does not trip its own check
$selfTest = @{ hit = "Write-Host 'x' -ForegroundColor $gr"; hit2 = "@{ OK = 'Dark$gr' }"; miss = "'red', 'blue', 'green'" }
if (-not ($selfTest.hit -cmatch $greenRx -and $selfTest.hit2 -cmatch $greenRx -and $selfTest.miss -cnotmatch $greenRx)) { $fail++; Write-Host 'FAIL  the green check does not tell its samples apart' -ForegroundColor Red }
foreach ($f in $files) {
    $n = 0
    foreach ($line in [IO.File]::ReadAllLines($f.FullName)) { $n++; if ($line -cmatch $greenRx) { $fail++; Write-Host ("FAIL  {0}:{1}  prints in green: {2}" -f $f.FullName.Substring($root.Length + 1), $n, $Matches[0]) -ForegroundColor Red } }
}
Write-Host ("{0} files, {1} failed, PowerShell {2}" -f $files.Count, $fail, $PSVersionTable.PSVersion)
if ($fail) { exit 1 } else { exit 0 }
