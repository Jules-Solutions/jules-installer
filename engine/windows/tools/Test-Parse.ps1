# Test-Parse.ps1 - parses every .ps1 of the Windows engine (engine\windows) with the PowerShell parser of the edition
# it runs in and checks that the files Windows PowerShell 5.1 reads without a BOM are ASCII only. Run it in both
# editions (CI does, on windows-latest):
#   powershell -NoProfile -File engine\windows\tools\Test-Parse.ps1
#   pwsh       -NoProfile -File engine\windows\tools\Test-Parse.ps1
# It also checks that no script prints in green, and that her platform key never follows a redirect (the web calls of
# the steps and the library, read from the parser's tree).
# Exit 0: every file parses and is ASCII (or carries a BOM), and both checks hold. Exit 1: a check failed; the lines
# above name it.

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
# Her platform key never follows a redirect (the #12 review's finding 3; the #10 r1 review's finding 9a): in the steps
# and the library a web cmdlet is called inside Invoke-KeyedWebRequest (lib\JulesLocal.ps1) only with
# -MaximumRedirection 0, and anywhere else only without what could carry a key (a header, a body, a session, a
# credential, a splat). No .NET web client and no BITS transfer, which would pass by this check.
$webCmds = @('Invoke-WebRequest', 'Invoke-RestMethod', 'iwr', 'irm', 'curl', 'wget')
$carryParams = @('Headers', 'Body', 'InFile', 'Form', 'WebSession', 'Credential', 'Authentication', 'Token')
$netTypeRx = '(?i)(^|\.)(WebClient|HttpClient|HttpWebRequest|WebRequest)$'
function Get-KeyedCallProblems($Ast, [string]$Where) {
    $out = @()
    foreach ($c in $Ast.FindAll({ param($n) $n -is [System.Management.Automation.Language.CommandAst] }, $true)) {
        $name = $c.GetCommandName(); $line = $c.Extent.StartLineNumber
        $els = @($c.CommandElements)
        if ($name -eq 'Start-BitsTransfer') { $out += "${Where}:$line  Start-BitsTransfer"; continue }
        if ($name -eq 'New-Object' -and @($els | Where-Object { $_ -is [System.Management.Automation.Language.StringConstantExpressionAst] -and "$($_.Value)" -match $netTypeRx }).Count) { $out += "${Where}:$line  New-Object of a .NET web client"; continue }
        if (-not $name -or $webCmds -notcontains $name) { continue }
        $fn = $c.Parent
        while ($fn -and $fn -isnot [System.Management.Automation.Language.FunctionDefinitionAst]) { $fn = $fn.Parent }
        if ($fn -and $fn.Name -eq 'Invoke-KeyedWebRequest') {
            $zero = $false
            for ($i = 0; $i -lt $els.Count; $i++) {
                $e = $els[$i]
                if ($e -isnot [System.Management.Automation.Language.CommandParameterAst] -or $e.ParameterName.Length -lt 4 -or -not 'MaximumRedirection'.StartsWith($e.ParameterName, [StringComparison]::OrdinalIgnoreCase)) { continue }
                $v = $null; if ($e.Argument) { $v = $e.Argument } elseif ($i + 1 -lt $els.Count) { $v = $els[$i + 1] }
                if ($v -is [System.Management.Automation.Language.ConstantExpressionAst] -and "$($v.Value)" -eq '0') { $zero = $true }
            }
            if (-not $zero) { $out += "${Where}:$line  $name in Invoke-KeyedWebRequest without -MaximumRedirection 0" }
            continue
        }
        $hits = @()
        foreach ($e in $els) {
            if ($e -is [System.Management.Automation.Language.VariableExpressionAst] -and $e.Splatted) { $hits += '@' + $e.VariablePath.UserPath }
            if ($e -is [System.Management.Automation.Language.CommandParameterAst]) {
                $pn = $e.ParameterName
                if (@($carryParams | Where-Object { $_.StartsWith($pn, [StringComparison]::OrdinalIgnoreCase) }).Count) { $hits += '-' + $pn }
            }
        }
        if ($hits.Count) { $out += "${Where}:$line  $name with $($hits -join ', ') outside Invoke-KeyedWebRequest: a key there would follow a redirect" }
    }
    foreach ($t in $Ast.FindAll({ param($n) $n -is [System.Management.Automation.Language.TypeExpressionAst] -or $n -is [System.Management.Automation.Language.TypeConstraintAst] }, $true)) {
        if ($t.TypeName.FullName -match $netTypeRx) { $out += "${Where}:$($t.Extent.StartLineNumber)  the .NET web client [$($t.TypeName.FullName)]" }
    }
    return $out
}
$keyedSamples = [ordered]@{
    'permit: the helper as written'             = @(0, 'function Invoke-KeyedWebRequest { param($Request) Invoke-WebRequest @Request -MaximumRedirection 0 -ErrorAction Stop }')
    'permit: a HEAD with no header'             = @(0, 'Invoke-WebRequest -Uri $u -Method Head -UseBasicParsing -TimeoutSec 10 -MaximumRedirection 5')
    'deny: a header outside the helper'         = @(1, 'Invoke-WebRequest -Uri $u -Headers @{ k = $key } -UseBasicParsing')
    'deny: a body, abbreviated, by alias'       = @(1, 'irm $u -Method Post -Bod $b')
    'deny: a splat outside the helper'          = @(1, 'Invoke-WebRequest @req')
    'deny: the helper following redirects'      = @(1, 'function Invoke-KeyedWebRequest { param($Request) Invoke-WebRequest @Request -ErrorAction Stop }')
    'deny: the helper allowing one redirect'    = @(1, 'function Invoke-KeyedWebRequest { param($Request) Invoke-WebRequest @Request -MaximumRedirection:1 }')
    'deny: a .NET web client by New-Object'     = @(1, '(New-Object Net.WebClient).DownloadFile($u, $f)')
    'deny: a .NET web client by type'           = @(1, '$c = [System.Net.Http.HttpClient]::new()')
}
foreach ($k in $keyedSamples.Keys) {
    $tk = $null; $er = $null
    $sAst = [System.Management.Automation.Language.Parser]::ParseInput($keyedSamples[$k][1], [ref]$tk, [ref]$er)
    $n = @(Get-KeyedCallProblems $sAst 'sample').Count
    if ($er.Count -or $n -ne $keyedSamples[$k][0]) { $fail++; Write-Host "FAIL  the key-redirect check does not tell its samples apart: $k ($n problems, $($er.Count) parse errors)" -ForegroundColor Red }
}
$keyedFiles = @($files | Where-Object { $_.Name -like '*.ps1' -and $_.FullName.Substring($root.Length + 1) -match '^(steps|lib)\\' })
$helpers = 0; $callers = @()
foreach ($f in $keyedFiles) {
    $tk = $null; $er = $null
    $fAst = [System.Management.Automation.Language.Parser]::ParseFile($f.FullName, [ref]$tk, [ref]$er)
    $rel = $f.FullName.Substring($root.Length + 1)
    foreach ($p in @(Get-KeyedCallProblems $fAst $rel)) { $fail++; Write-Host "FAIL  $p" -ForegroundColor Red }
    $helpers += @($fAst.FindAll({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Invoke-KeyedWebRequest' }, $true)).Count
    if (@($fAst.FindAll({ param($n) $n -is [System.Management.Automation.Language.CommandAst] -and $n.GetCommandName() -eq 'Invoke-KeyedWebRequest' }, $true)).Count) { $callers += $rel }
}
# control: the check read the files it guards (the helper once, and both steps' keyed requests go through it)
$wantCallers = @('lib\JulesLocal.ps1', 'steps\50-Set-McpConfig.ps1')
if ($helpers -ne 1 -or @($wantCallers | Where-Object { $callers -notcontains $_ }).Count) { $fail++; Write-Host "FAIL  key-redirect control: $helpers Invoke-KeyedWebRequest definitions (want 1), called from $($callers -join ', ') (want $($wantCallers -join ', '))" -ForegroundColor Red }
else { Write-Host "OK    her key never follows a redirect: $($keyedFiles.Count) files, Invoke-KeyedWebRequest called from $($callers -join ', ')" }
Write-Host ("{0} files, {1} failed, PowerShell {2}" -f $files.Count, $fail, $PSVersionTable.PSVersion)
if ($fail) { exit 1 } else { exit 0 }
