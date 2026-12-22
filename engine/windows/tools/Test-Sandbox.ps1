# Test-Sandbox.ps1 - runs the Windows engine's steps (00, 10, 20, 45, 50, and 80's functions) on THIS machine without
# touching it, on the engine protocol (guided-installer contracts.md section 1): every step under -WhatIf -Report json
# in user scope and machine scope, one valid ASCII ##JS line per report line, the scope guards; the library's units
# (Smart App Control readings, the logged-in download of jules-local against a stand-in on 127.0.0.1, -EngineLib for
# jules-setup's profile steps, the toolchain table, proxy, Features on Demand, Entra, Invoke-Native, step 80's SSH
# shell and admin group, step 20's winget arguments through a stand-in winget); and a before/after snapshot of the real
# machine that must be identical. The steps 30 to 70, the launcher and the Cockpit are jules-setup's (the client
# profile, ruling 5HKVET) and are tested there. A real install runs on the test VM (guided-installer section 5).
# The platform health and the network checks of step 00 reach the internet (HEAD requests only).
#
# Every name a run creates outside its folder carries the run's own hex (a hash of the sandbox path); its state file
# is in the sandbox (JULES_SETUP_STATE).
#
#   pwsh -NoProfile -File engine\windows\tools\Test-Sandbox.ps1 -Root <empty folder> [-Edition 5|7]
# Exit 0: every assertion held. Exit 1: the ASSERT lines say which failed. Exit 3: refused to start (another harness
# run in this console, tools\TestRuns.ps1).

param(
    [Parameter(Mandatory)][string]$Root,
    [ValidateSet('5', '7')][string]$Edition = '7'
)
$ErrorActionPreference = 'Continue'
$repo = Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'TestRuns.ps1')   # the test names every harness leaves out, one run per console
. (Join-Path $PSScriptRoot 'ProtocolRules.ps1')   # $keptIds: the changes a step keeps on -Uninstall
Assert-OneRunPerConsole 'Test-Sandbox'
$exe = if ($Edition -eq '5') { Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe' } else { (Get-Command pwsh).Source }
$sb = Join-Path $Root "sandbox-ps$Edition"
if (Test-Path $sb) { throw "sandbox exists, use an empty -Root: $sb" }
New-Item -ItemType Directory -Force $sb | Out-Null
$sb = (Resolve-Path -LiteralPath $sb).Path
$env:JULES_SETUP_STATE = Join-Path $sb 'setup-state.json'
# Per run: the test vault carries a hash of this sandbox's path, and with it the two task names and the notice sender
# key, so two runs on one machine never share a name; the launcher's state and log go into the sandbox (-StateDir).
$sha = [Security.Cryptography.SHA256]::Create()
$runId = (([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($sb.ToLower())))) -replace '-', '').Substring(0, 8).ToLower()
$sha.Dispose()
$testVault = "Test-$runId.Life"
$script:fails = 0
function Assert([bool]$Cond, [string]$Text) { if ($Cond) { Write-Host "ASSERT OK    $Text" -ForegroundColor White } else { $script:fails++; Write-Host "ASSERT FAIL  $Text" -ForegroundColor Red } }
function Step([string]$Name, [string[]]$StepArgs) {
    Write-Host "`n>>>>>> $Name $($StepArgs -join ' ')" -ForegroundColor Cyan
    & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $repo $Name) @StepArgs | Out-Host   # shown, not returned
    $code = $LASTEXITCODE
    Write-Host "<<<<<< exit $code" -ForegroundColor Cyan
    return $code
}
function Get-Sha([string]$Path) { if (Test-Path -LiteralPath $Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash } else { 'absent' } }
function Get-Snapshot {
    # What the engine's steps could change for this user, read before and after: nothing may differ.
    $docs = [Environment]::GetFolderPath('MyDocuments')
    [ordered]@{
        userPath      = [Environment]::GetEnvironmentVariable('Path', 'User')
        profile51     = Get-Sha (Join-Path $docs 'WindowsPowerShell\Microsoft.PowerShell_profile.ps1')
        profile7      = Get-Sha (Join-Path $docs 'PowerShell\Microsoft.PowerShell_profile.ps1')
        claudeUser    = Get-Sha (Join-Path $env:USERPROFILE '.claude\settings.json')
        gitGlobal     = Get-Sha (Join-Path $env:USERPROFILE '.gitconfig')
        stateFile     = Get-Sha (Join-Path $env:LOCALAPPDATA 'JulesSolutions\setup-state.json')
        machineState  = Get-Sha (Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'Jules Solutions\engine\setup-state-machine.json')
        preflights    = (@(Get-ChildItem (Join-Path $env:LOCALAPPDATA 'JulesSolutions') -Filter 'preflight-*.json' -ErrorAction SilentlyContinue).Count)
        downloads     = (Test-Path (Join-Path $env:LOCALAPPDATA 'JulesSolutions\installer\download'))
        jlConfig      = Get-Sha (Join-Path $env:APPDATA 'jules\config.toml')
        execPolicyCU  = "$(Get-ExecutionPolicy -Scope CurrentUser)"
        longPaths     = "$((Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' -Name LongPathsEnabled -ErrorAction SilentlyContinue).LongPathsEnabled)"
    }
}

Write-Host "Sandbox $sb, edition $Edition ($exe)" -ForegroundColor DarkYellow
$before = Get-Snapshot

# ---------------------------------------------------------------- 0b. one harness run per console (tools\TestRuns.ps1)
$cr = Get-ConsoleRuns
Assert ($cr.Attached -contains [uint32]$PID -and @($cr.Others).Count -eq 0) "permit: this run is the only harness run in its console ($(@($cr.Attached).Count) processes attached, this one among them)"
$crChild = & $exe -NoProfile -ExecutionPolicy Bypass -Command { param($p) . $p; $c = Get-ConsoleRuns; "$(@($c.Attached).Count) $(@($c.Others).Count)" } -args (Join-Path $PSScriptRoot 'TestRuns.ps1')
Assert ("$crChild" -match '^(\d+) 0$' -and [int]$Matches[1] -gt 1) "permit: a child of this run does not count its parent harness, an ancestor (attached, others: '$crChild')"
# deny: a stand-in harness beside this run (a sleeping shell whose command line names Test-Sandbox.ps1), in the same
# console; a Test-Sandbox and a Test-Signing started then refuse at once (exit 3) and create nothing
$standIn = Start-Process -FilePath $exe -ArgumentList '-NoProfile', '-Command', 'Start-Sleep 120 # stand-in for tools\Test-Sandbox.ps1' -NoNewWindow -PassThru
Start-Sleep -Milliseconds 800
Assert (@((Get-ConsoleRuns).Others | Where-Object { $_.ProcessId -eq $standIn.Id }).Count -eq 1) "the guard sees the stand-in harness in this console (pid $($standIn.Id))"
$denyRoot = Join-Path $sb 'guard-deny'
foreach ($h in @('Test-Sandbox.ps1')) {
    $o = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot $h) -Root $denyRoot -Edition $Edition 2>&1 | Out-String; $c = $LASTEXITCODE
    Write-Host $o
    Assert ($c -eq 3 -and $o -match 'one harness run per console' -and $o -match "pid $($standIn.Id) " -and -not (Test-Path $denyRoot)) "deny: $h beside another harness run in this console refuses to start (exit $c) and creates nothing"
}
Stop-Process -Id $standIn.Id -Force -ErrorAction SilentlyContinue

# ---------------------------------------------------------------- 0c. his report lines are German (task 01A2211157D3D025035436B55AED8B9F)
# Every literal text the setup prints is read from the scripts' syntax trees: the arguments of Add-Report,
# Add-MissingToolReport, Write-SigningReport, Write-Step, Write-Summary and Write-Host, the parts the steps build into a
# report line ($what, $hint, $m365Desc, $v, the Reason values, Test-SshdKeysFile's and Get-ModuleLineText's returns).
# A text fails on an English word, on du/dein (he is addressed as Sie), on the sharp s (Swiss spelling) and on a dash.
# Names, paths, commands, parameters, variables and codes are taken out first. This file stays ASCII: umlauts as [char].
$printCmds = 'Add-Report', 'Add-MissingToolReport', 'Write-SigningReport', 'Write-Step', 'Write-Summary', 'Write-Host'
$printVars = 'what', 'hint', 'm365Desc', 'v'
$printFns = 'Test-SshdKeysFile', 'Get-ModuleLineText'
function Get-StringText([Management.Automation.Language.Ast]$Node) {
    # The literal text of every string inside $Node; an expandable string loses its $(...) parts (their own strings
    # are found on their own), a bare word (a command or parameter name) and a status code are left out.
    $out = New-Object System.Collections.Generic.List[string]
    foreach ($s in $Node.FindAll({ param($a) $a -is [Management.Automation.Language.StringConstantExpressionAst] -or $a -is [Management.Automation.Language.ExpandableStringExpressionAst] }, $true)) {
        if ($s -is [Management.Automation.Language.StringConstantExpressionAst]) {
            if ($s.StringConstantType -eq 'BareWord') { continue }
            $t = $s.Value
        } else {
            $t = $s.Extent.Text
            foreach ($n in @($s.NestedExpressions | Sort-Object { $_.Extent.StartOffset } -Descending)) {
                $at = $n.Extent.StartOffset - $s.Extent.StartOffset
                $t = $t.Substring(0, $at) + ' ' + $t.Substring($at + $n.Extent.Text.Length)
            }
            $t = $t.Substring(1, $t.Length - 2)
        }
        if ($t -cnotmatch '^(OK|NOTE|MISS|PLAN|SKIP)$') { $out.Add($t) }
    }
    return $out
}
function Get-PrintedText([Management.Automation.Language.Ast]$Ast) {
    $out = New-Object System.Collections.Generic.List[string]
    foreach ($c in $Ast.FindAll({ param($a) $a -is [Management.Automation.Language.CommandAst] -and $a.GetCommandName() -in $printCmds }, $true)) {
        $first = 1; if ($c.GetCommandName() -in 'Add-Report', 'Write-SigningReport') { $first = 2 }   # their first argument is the status code
        for ($i = $first; $i -lt $c.CommandElements.Count; $i++) {
            $e = $c.CommandElements[$i]
            if ($e -is [Management.Automation.Language.CommandParameterAst]) { $i++; continue }   # -ForegroundColor Red
            foreach ($t in (Get-StringText $e)) { $out.Add($t) }
        }
    }
    foreach ($a in $Ast.FindAll({ param($a) $a -is [Management.Automation.Language.AssignmentStatementAst] -and $a.Left -is [Management.Automation.Language.VariableExpressionAst] -and $a.Left.VariablePath.UserPath -in $printVars }, $true)) { foreach ($t in (Get-StringText $a.Right)) { $out.Add($t) } }
    foreach ($h in $Ast.FindAll({ param($a) $a -is [Management.Automation.Language.HashtableAst] }, $true)) {
        foreach ($kv in $h.KeyValuePairs) { if ("$($kv.Item1.Extent.Text)" -eq 'Reason') { foreach ($t in (Get-StringText $kv.Item2)) { $out.Add($t) } } }
    }
    foreach ($f in $Ast.FindAll({ param($a) $a -is [Management.Automation.Language.FunctionDefinitionAst] -and $a.Name -in $printFns }, $true)) {
        foreach ($r in $f.FindAll({ param($a) $a -is [Management.Automation.Language.ReturnStatementAst] -and $a.Pipeline }, $true)) { foreach ($t in (Get-StringText $r.Pipeline)) { $out.Add($t) } }
    }
    return $out
}
# English words that are no German word; the short ones count in lower case only ("die IT des Unternehmens" is German)
$englishWords = 'the|and|not|are|with|from|for|into|already|installed|install|uninstall|missing|found|created|create|removed|remove|skipped|skip|step|steps|his|him|she|they|their|you|your|please|every|new|daily|weekly|monday|tuesday|wednesday|thursday|friday|saturday|sunday|failed|exists|kept|enabled|disabled|reachable|summary|restore|restored|needs|need|because|only|when|after|before|which|cannot|does|did|has|have|should|would|could|then|this|that|there|here|unknown|none|yet|again|rerun|run|close|open|opens|shows|running|stopped|signed|done|nothing|changed|written|added|ask|key|keys|shortcut|task|scheduled|vault|user|account|settings|source|profile|default|policy|rule|check|help|error|warning|exit|present|reads|revoke'
$englishShort = 'is|be|of|to|at|by|as|if|it|its|or|he|on'
function Find-ReportLanguageIssue([string]$Text) {
    $issues = New-Object System.Collections.Generic.List[string]
    if ($Text -match "[$([char]0xDF)$([char]0x2013)$([char]0x2014)]") { $issues.Add("sharp s or dash: '$($Matches[0])'") }
    $t = $Text -replace '`[a-z`]', ' '
    $t = $t -replace '\$\{[^}]*\}', ' ' -replace '\$[\w:]+(\.\w+)*', ' '                 # variables
    $t = $t -replace '\w+://\S+', ' ' -replace '\S*[\\/]\S*', ' ' -replace '\S*\w\.\w\S*', ' '   # URLs, paths, file and host names
    $t = $t -replace '(?<![\w-])--?\w[\w-]*', ' ' -replace '[\w.]+(-[\w.]+)+', ' '      # parameters, hyphenated names
    $t = $t -replace '\b\w*[_\d]\w*\b', ' '                                              # ids, codes, versions
    $t = $t -replace '\b(gh repo create|gh auth login|git init|npm ci|tailscale up|uv tool install|uv tool uninstall)\b', ' '          # commands he types
    foreach ($m in [regex]::Matches($t, "(?i)\b($englishWords)\b")) { $issues.Add("English: '$($m.Value)'") }
    foreach ($m in [regex]::Matches($t, "\b($englishShort)\b")) { $issues.Add("English: '$($m.Value)'") }
    foreach ($m in [regex]::Matches($t, '(?i)\b(du|dich|dein|deine|deinem|deinen|deiner|deines)\b|\bdir\b')) { $issues.Add("du-Form: '$($m.Value)'") }
    return $issues
}
$deTexts = New-Object System.Collections.Generic.List[object]
foreach ($f in @(Get-ChildItem (Join-Path $repo 'steps'), (Join-Path $repo 'lib') -Filter '*.ps1')) {
    $fAst = [Management.Automation.Language.Parser]::ParseFile($f.FullName, [ref]$null, [ref]$null)
    foreach ($t in (Get-PrintedText $fAst)) { $deTexts.Add([pscustomobject]@{ File = $f.Name; Text = $t }) }
}
$deIssues = @($deTexts | ForEach-Object { $x = $_; foreach ($i in (Find-ReportLanguageIssue $x.Text)) { "$($x.File): $i in '$($x.Text)'" } })
$deIssues | Select-Object -First 40 | ForEach-Object { Write-Host "    $_" -ForegroundColor Yellow }
$schonDa = @($deTexts | Where-Object { $_.File -eq 'Common.ps1' -and $_.Text -match '^schon da: ' })
Assert ($deTexts.Count -gt 200 -and $schonDa.Count -ge 1) "control: the scan reads $($deTexts.Count) printed texts from the engine's steps and library, Common's 'schon da' among them"
Assert ($deIssues.Count -eq 0) "every printed text of the engine is German in the Sie form, without sharp s or dash ($($deIssues.Count) findings)"
# the guard's own pair: stand-in lines in the old English, in the du form and with a sharp s are found; German passes
$denySrc = @'
Add-Report 'OK' "already in place: $Label"
Write-Host "`nIn a NEW terminal: '$($p.LauncherName)' opens the menu" -ForegroundColor DarkYellow
Add-Report 'NOTE' 'Melde dich mit deinem Konto an'
Write-Step 'GroSHARPSe'
$hint = '; ask IT'
function Test-SshdKeysFile { return @('MISS', "sshd reads keys from $x") }
'@
$denyTexts = @(Get-PrintedText ([Management.Automation.Language.Parser]::ParseInput($denySrc.Replace('SHARPS', [string][char]0xDF), [ref]$null, [ref]$null)))
$denyFound = @($denyTexts | ForEach-Object { Find-ReportLanguageIssue $_ })
Assert ($denyTexts.Count -eq 6 -and @($denyFound | Where-Object { $_ -like 'English*' }).Count -eq 8 -and @($denyFound | Where-Object { $_ -like 'du-Form*' }).Count -eq 2 -and @($denyFound | Where-Object { $_ -like 'sharp s*' }).Count -eq 1) "deny: the guard finds the English, du-form and sharp-s stand-ins ($($denyTexts.Count) texts, $($denyFound.Count) findings: $($denyFound -join '; '))"
$permitSrc = @'
Add-Report 'OK' "schon da: $Label"
Write-Host "`nIn einem NEUEN Terminal: '$($p.LauncherName)' zeigt den Arbeitsraum" -ForegroundColor DarkYellow
Add-Report 'NOTE' 'Melden Sie sich mit Ihrem Konto bei Tailscale an (gh auth login, -Consent, C:\ProgramData\ssh, settings.json, die IT des Unternehmens, Microsoft.OpenSSH.Preview)'
'@
$permitTexts = @(Get-PrintedText ([Management.Automation.Language.Parser]::ParseInput($permitSrc, [ref]$null, [ref]$null)))
$permitFound = @($permitTexts | ForEach-Object { Find-ReportLanguageIssue $_ })
Assert ($permitTexts.Count -eq 3 -and $permitFound.Count -eq 0) "permit: German lines with names, paths and parameters pass ($($permitTexts.Count) texts; $($permitFound -join '; '))"
$swRun = & $exe -NoProfile -Command { param($r) . (Join-Path $r 'lib\Common.ps1'); "$(Get-StatusWord 'Running')|$(Get-StatusWord 'Automatic')|$(Get-StatusWord '')|$(Get-StatusWord 'Weird')" } -args $repo
Assert ("$swRun" -eq "l$([char]0xE4)uft|startet automatisch|keine Antwort|Weird") "Get-StatusWord in this edition: '$swRun'"
# The labels he reads: FEHLT counts for the exit code, the codes themselves are never printed
$lbl = & $exe -NoProfile -Command { param($r) . (Join-Path $r 'lib\Common.ps1'); function Write-Host { }; $s = $global:JulesSetupReport.Count; Add-Report 'OK' 'a'; Add-Report 'NOTE' 'b'; Add-Report 'PLAN' 'c'; Add-Report 'SKIP' 'd'; $e0 = Get-StepExitCode $s; Add-Report 'MISS' 'e'; $e1 = Get-StepExitCode $s; (@($global:JulesSetupReport)[$s..($s + 4)] -join '|') + "|$e0|$e1" } -args $repo
Assert ("$lbl" -ceq 'OK      a|HINWEIS b|PLAN    c|INFO    d|FEHLT   e|0|1') "labels OK, HINWEIS, PLAN, INFO, FEHLT; exit code 0 before the FEHLT line and 1 after it: '$lbl'"

# ---------------------------------------------------------------- 0d. Install-NewBinaryFile -OwnSha: ours unchanged is updated, his stays
# A file still at the hash recorded at install is ours and takes the bundle's newer copy; one he changed, or one
# without a record, stays; under -WhatIf nothing moves. In a child of this edition, in a folder of this sandbox.
$ownDir = Join-Path $sb 'ownsha'; New-Item -ItemType Directory -Force -Path $ownDir | Out-Null
$ownRes = & $exe -NoProfile -Command {
    param($r, $d)
    . (Join-Path $r 'lib\Common.ps1'); function Write-Host { }
    $src = Join-Path $d 'bundle.bin'; [IO.File]::WriteAllBytes($src, [byte[]](1, 2, 3))
    $out = @()
    foreach ($case in 'ours', 'his', 'norecord', 'whatif') {
        $p = Join-Path $d "$case.bin"; [IO.File]::WriteAllBytes($p, [byte[]](9, 9, 9)); $recorded = Get-FileSha $p
        if ($case -eq 'his') { [IO.File]::WriteAllBytes($p, [byte[]](7, 7, 7)) }   # changed after the record
        if ($case -eq 'norecord') { $recorded = '' }
        $WhatIfPreference = ($case -eq 'whatif')
        $res = Install-NewBinaryFile -Source $src -Path $p -Label $case -OwnSha $recorded
        $WhatIfPreference = $false
        $out += "$case=$res/$((Get-FileSha $p) -eq (Get-FileSha $src))"
    }
    $out -join ' '
} -args $repo, $ownDir
Assert ("$(@($ownRes)[-1])" -eq 'ours=updated/True his=kept/False norecord=kept/False whatif=planned/False') "permit and deny: Install-NewBinaryFile -OwnSha updates only an unchanged file of ours, and nothing under -WhatIf ('$(@($ownRes)[-1])')"

# ---------------------------------------------------------------- the test client and the test inputs
# The engine carries no client profiles (they are jules-setup's): the test client is written here, with the fields the
# engine's steps read (ClientId, the vault, the platform URLs and key variable, jules-local's folder, Microsoft 365
# off, the launcher name step 80 prints, its support key file).
$vaultParent = Join-Path $sb 'home'
$vault = Join-Path $vaultParent $testVault
$jlBin = Join-Path $sb 'jl-bin'
$client = Join-Path $sb 'test.psd1'
$clientText = @"
@{
    ClientId          = 'test'
    PersonName        = 'Test Person'
    FirstName         = 'Test'
    VaultName         = '$testVault'
    VaultParent       = '$vaultParent'
    LauncherName      = 'js'
    PlatformMcpUrl    = 'https://mcp.jules.solutions/mcp/'
    PlatformHealthUrl = 'https://mcp.jules.solutions/health'
    PlatformApiUrl    = 'https://mcp.jules.solutions'
    PlatformKeyEnv    = 'JULES_API_KEY'
    PlatformKeyRef    = ''
    JulesLocalBinDir  = '$jlBin'
    JulesLocalAgentName = 'test'
    M365ClientId      = ''
    M365TenantId      = ''
    SupportKeyFile    = 'keys\jules-support.pub'
    SupportKeyLabel   = 'jules-solutions-support'
    ExtraPackages     = @()
}
"@
[IO.File]::WriteAllText($client, $clientText, (New-Object Text.UTF8Encoding($true)))
$prof = Import-PowerShellDataFile $client
Assert ($prof.VaultName -eq $testVault -and $prof.ClientId -eq 'test') "this run's own test client: vault $testVault"
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$protoKinds = @('change', 'check', 'plan', 'note', 'miss')
function Invoke-EngineStep([string]$Name, [string[]]$StepArgs) {
    # One step as the program runs it, its output kept: exit code, the labelled lines, the ##JS lines parsed.
    $o = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $repo "steps\$Name") @StepArgs 2>&1 | Out-String
    $code = $LASTEXITCODE
    $raw = @($o -split "`r?`n" | Where-Object { $_ -like '##JS *' })
    $parsed = @(); $bad = @()
    foreach ($l in $raw) { try { $parsed += ($l.Substring(5) | ConvertFrom-Json) } catch { $bad += $l } }
    $nonAscii = @($raw | Where-Object { $_.ToCharArray() | Where-Object { [int]$_ -gt 126 } })
    $res = [pscustomobject]@{ Name = "$Name $($StepArgs -join ' ')"; Code = $code; Out = $o; Raw = $raw; Lines = $parsed; Bad = $bad; NonAscii = $nonAscii }
    $allRuns.Add($res)
    return $res
}
$allRuns = New-Object System.Collections.Generic.List[object]   # every step run of this harness: section 5 checks their rows
function Test-ProtocolLines($R, [string]$Step) {
    # Every machine line: JSON, ASCII, v 1, this step, a known kind; a PLAN label is a plan; a change, check and plan
    # line names its row (id); a change carries its undo, a command line, unless its row is one of the step's kept
    # changes, or the run is -Uninstall: those carry none (contracts.md section 1). One for one: the labelled lines before Write-Summary's repeat ("==== ...
    # Zusammenfassung ====") match the machine lines in number, and each machine line's label and text is one of them.
    $kept = @($keptIds[$Step])
    $un = "$($R.Name) " -match ' -Uninstall '
    $wrong = @($R.Lines | Where-Object { $_.v -ne 1 -or $_.step -ne $Step -or $protoKinds -notcontains $_.kind -or ($_.label -eq 'PLAN' -and $_.kind -ne 'plan') -or
        ($_.kind -in 'change', 'check', 'plan' -and -not "$($_.id)") -or
        ($_.kind -eq 'change' -and ($un -or $kept -contains $_.id) -and $_.undo) -or
        ($_.kind -eq 'change' -and -not $un -and $kept -notcontains $_.id -and "$($_.undo)" -notmatch '^\S+\s+\S') })
    $body = ($R.Out -split '(?m)^==== [^\r\n]*Zusammenfassung ====', 2)[0]
    $labelledLines = @([regex]::Matches($body, '(?m)^  (OK|HINWEIS|FEHLT|PLAN|INFO) +(\S[^\r\n]*)') | ForEach-Object { "$($_.Groups[1].Value)|$($_.Groups[2].Value.TrimEnd())" })
    $labelled = $labelledLines.Count
    $unmatched = @($R.Lines | Where-Object { $labelledLines -notcontains "$($_.label)|$("$($_.text)".TrimEnd())" })
    $wrong += $unmatched
    $first = @($wrong | Select-Object -First 3 | ForEach-Object { "$($_.kind) '$($_.id)' undo '$($_.undo)': $("$($_.text)".Substring(0, [Math]::Min(50, "$($_.text)".Length)))" }) -join ' | '
    return [pscustomobject]@{ Ok = ($R.Raw.Count -gt 0 -and $R.Bad.Count -eq 0 -and $R.NonAscii.Count -eq 0 -and $wrong.Count -eq 0 -and $R.Raw.Count -eq $labelled); Detail = "$($R.Raw.Count) lines for $labelled labelled, $($R.Bad.Count) unparsable, $($R.NonAscii.Count) not ASCII, $($wrong.Count) malformed$(if ($first) { ": $first" })" }
}

# ---------------------------------------------------------------- 1. every engine step under -WhatIf, on the protocol
# The program runs each step with -Report json (guided-installer contracts.md section 1). User scope as her, the default;
# machine scope only in the elevated phase, with her SID and profile folder. Every report line also comes as a ##JS
# line, one for one, valid JSON, ASCII only; -WhatIf changes nothing.
$userRuns = [ordered]@{}
foreach ($s in @(@('00-Preflight.ps1', '00'), @('10-Prepare-Windows.ps1', '10'), @('20-Install-Toolchain.ps1', '20'), @('45-Install-JulesLocal.ps1', '45'), @('50-Set-McpConfig.ps1', '50'))) {
    $a = @('-Client', $client, '-Report', 'json', '-WhatIf')
    if ($s[1] -in '45', '50') { $a += @('-VaultParent', $vaultParent) }
    if ($s[1] -eq '45') { $a += @('-BinDir', $jlBin) }
    $r = Invoke-EngineStep $s[0] $a
    $userRuns[$s[1]] = $r
    $t = Test-ProtocolLines $r $s[1]
    Write-Host ($r.Raw | Select-Object -First 3 | Out-String)
    Assert ($r.Code -eq 0 -and $t.Ok) "step $($s[1]) -WhatIf -Report json, user scope: exit $($r.Code), $($t.Detail)"
}
$out00 = $userRuns['00'].Out
Assert (-not (Test-Path $vault)) 'the -WhatIf runs created no vault'
$sacLine = @($userRuns['00'].Lines | Where-Object { $_.id -eq 'sac' })
Assert ($sacLine.Count -eq 1 -and $sacLine[0].text_key -like 'engine.00.sac_*' -and $sacLine[0].args.state) "step 00 names Smart App Control in one line: $($sacLine[0].text_key) ($($sacLine[0].args.state), from $($sacLine[0].args.source))"
$remote = @($userRuns['00'].Lines | Where-Object { "$($_.id)" -like 'fernzugriff*' })
Assert ($remote.Count -ge 1) "step 00 reports the remote access already on: $(@($remote | ForEach-Object { $_.text_key }) -join ', ')"
# Page 3's rows (gi-ui's catalog): the script policy and the disk in one keyed line each; programs under step 20's ids
$row00 = { param($id) @($userRuns['00'].Lines | Where-Object { $_.id -eq $id }) }
$sk = & $row00 'skripte'; $sp00 = & $row00 'speicher'
Assert ($sk.Count -eq 1 -and $sk[0].text_key -in 'engine.00.skripte_erlaubt', 'engine.00.skripte_wird_erlaubt') "step 00 names the script policy in one keyed line: $($sk[0].text_key)"
Assert ($sp00.Count -eq 1 -and $sp00[0].text_key -like 'engine.00.speicher_*' -and $sp00[0].args.frei) "step 00 names the free disk space in one keyed line: $($sp00[0].text_key) ($($sp00[0].args.frei) GB)"
$progIds = @($userRuns['00'].Lines | Where-Object { "$($_.text_key)" -like 'engine.00.programm_*' } | ForEach-Object { $_.id })
Assert ($progIds -contains 'git' -and $progIds -notcontains 'wt' -and $progIds -contains 'terminal') "step 00's program rows carry step 20's ids (git, terminal for wt): $($progIds -join ', ')"
$netIds = @($userRuns['00'].Lines | Where-Object { "$($_.text_key)" -like 'engine.00.netz_*' } | ForEach-Object { $_.id })
Assert ($netIds.Count -ge 5 -and -not @($netIds | Where-Object { $_ -notmatch '^netz-[a-z0-9-]+$' }).Count) "step 00's network rows carry ids of the form netz-<name> ($($netIds.Count): $($netIds[0]), ...)"
# Every key a step sends is a literal in the engine's source (gi-ui's catalog test reads the literals); a line
# without a key carries its own text in args.text (contracts.md r4.2)
$srcText = (Get-ChildItem (Join-Path $repo 'steps'), (Join-Path $repo 'lib') -Filter '*.ps1' | ForEach-Object { [IO.File]::ReadAllText($_.FullName) }) -join "`n"
$allLines = @($userRuns.Values | ForEach-Object { $_.Lines })
$keysSent = @($allLines | Where-Object { $_.text_key } | ForEach-Object { $_.text_key } | Sort-Object -Unique)
$notLiteral = @($keysSent | Where-Object { $srcText -notmatch ("-TextKey '" + [regex]::Escape($_) + "'") })
Assert ($keysSent.Count -ge 10 -and $notLiteral.Count -eq 0) "every text_key sent ($($keysSent.Count)) is a -TextKey literal in the source$(if ($notLiteral.Count) { ': not: ' + ($notLiteral -join ', ') })"
$noKey = @($allLines | Where-Object { -not $_.text_key })
Assert ($noKey.Count -ge 1 -and -not @($noKey | Where-Object { "$($_.args.text)" -ne "$($_.text)" }).Count) "a line without a key carries its text in args.text ($($noKey.Count) lines)"
Assert (-not @($allLines | Where-Object { $_.text_key -and $_.args.text }).Count) 'a keyed line carries no args.text'
# The engine says it emits the lines itself, so the profile's interim shim stays silent (contracts.md r4.2)
$emits = & $exe -NoProfile -ExecutionPolicy Bypass -Command { param($c) . $c; "$script:EngineEmitsJs" } -args (Join-Path $repo 'lib\Common.ps1')
Assert ("$emits" -eq 'True') "the engine library sets `$script:EngineEmitsJs ($emits)"
# A bare client id (contracts.md r4.2): found in the profile bundle the program names in JULES_PROFILE_BUNDLE (permit);
# without it, or with an id that is a path, nothing outside is read (deny)
$pbRoot = Join-Path $sb 'profile-unpacked'; New-Item -ItemType Directory -Force (Join-Path $pbRoot 'clients') | Out-Null
Copy-Item -LiteralPath $client -Destination (Join-Path $pbRoot 'clients\test.psd1')
$idProbe = {
    param($c, $bundle, $id)
    if ($bundle) { $env:JULES_PROFILE_BUNDLE = $bundle } else { Remove-Item Env:JULES_PROFILE_BUNDLE -ErrorAction SilentlyContinue }
    . $c
    try { "ok:$((Import-ClientProfile $id).ClientId)" } catch { 'refused' }
}
$idOn = & $exe -NoProfile -ExecutionPolicy Bypass -Command $idProbe -args (Join-Path $repo 'lib\Common.ps1'), $pbRoot, 'test'
$idOff = & $exe -NoProfile -ExecutionPolicy Bypass -Command $idProbe -args (Join-Path $repo 'lib\Common.ps1'), '', 'test'
$idPath = & $exe -NoProfile -ExecutionPolicy Bypass -Command $idProbe -args (Join-Path $repo 'lib\Common.ps1'), $pbRoot, '..\clients\test'
Assert ("$idOn" -eq 'ok:test') "permit: -Client test is found in JULES_PROFILE_BUNDLE ($idOn)"
Assert ("$idOff" -eq 'refused' -and "$idPath" -eq 'refused') "deny: without the bundle, and with a path for an id, nothing is read ($idOff, $idPath)"
# The #10 r1 review's finding 7: the id is judged before the disk is asked, so a folder of that name where the step runs
# does not stand in for the client; ids and paths are literal, so a bundle under "profile [1]" is found; an id with a
# newline behind it, and a path that does not start at a root, are refused as such, whatever the disk holds.
$pbOdd = Join-Path $sb 'profile [1]'; $cwdOdd = Join-Path $sb 'cwd'
[void][IO.Directory]::CreateDirectory((Join-Path $pbOdd 'clients')); [void][IO.Directory]::CreateDirectory((Join-Path $cwdOdd 'test')); [void][IO.Directory]::CreateDirectory((Join-Path $cwdOdd 'clients'))
foreach ($d in $pbOdd, $cwdOdd) { [IO.File]::Copy($client, (Join-Path $d 'clients\test.psd1')) }
$idProbe2 = {
    param($c, $bundle, $cwd)
    [IO.Directory]::SetCurrentDirectory($cwd); Set-Location -LiteralPath $cwd
    $env:JULES_PROFILE_BUNDLE = $bundle
    . $c
    foreach ($id in @('test', (Join-Path $bundle 'clients\test.psd1'), "test`n", 'clients\test.psd1', '.\clients\test.psd1', 'te[s]t')) {
        try { "ok:$((Import-ClientProfile $id).ClientId)" } catch { if ("$($_.Exception.Message)" -match 'weder ein K.rzel') { 'refused as no id and no path' } else { "other: $($_.Exception.Message)" } }
    }
}
$ids2 = @(& $exe -NoProfile -ExecutionPolicy Bypass -Command $idProbe2 -args (Join-Path $repo 'lib\Common.ps1'), $pbOdd, $cwdOdd | ForEach-Object { "$_" })
Assert ($ids2.Count -eq 6 -and $ids2[0] -eq 'ok:test' -and $ids2[1] -eq 'ok:test') "permit: an id with a folder of its name in the current folder, and a full path, both in a bundle named 'profile [1]' ($($ids2[0]), $($ids2[1]))"
Assert (@($ids2 | Select-Object -Skip 2 | Where-Object { $_ -ne 'refused as no id and no path' }).Count -eq 0) "deny: a newline behind the id, two relative paths that exist, and a wildcard ($(@($ids2 | Select-Object -Skip 2 | Select-Object -Unique) -join ' | '))"
# A client the step cannot read is its FEHLT line, keyed, and exit 1; step 20 -Uninstall goes on and says what stays
foreach ($s in @(@('00-Preflight.ps1', '00'), @('20-Install-Toolchain.ps1', '20'), @('45-Install-JulesLocal.ps1', '45'), @('50-Set-McpConfig.ps1', '50'))) {
    $r = Invoke-EngineStep $s[0] @('-Client', 'gibt-es-nicht', '-Report', 'json', '-WhatIf')
    $t = Test-ProtocolLines $r $s[1]
    Assert ($r.Code -eq 1 -and $t.Ok -and $r.Lines.Count -eq 1 -and $r.Lines[0].kind -eq 'miss' -and $r.Lines[0].text_key -eq 'engine.schritt.kundenprofil_fehlt') "deny: step $($s[1]) with an unknown client is one keyed miss line and exit 1 (exit $($r.Code), $($r.Lines.Count) line(s): $($r.Lines[0].kind) $($r.Lines[0].text_key))"
}
$r20c = Invoke-EngineStep '20-Install-Toolchain.ps1' @('-Client', 'gibt-es-nicht', '-Report', 'json', '-WhatIf', '-Uninstall')
Assert ($r20c.Code -eq 0 -and (Test-ProtocolLines $r20c '20').Ok -and @($r20c.Lines | Where-Object { $_.id -eq 'kundenprofil' -and $_.kind -eq 'note' }).Count -eq 1) "step 20 -Uninstall with an unknown client goes on and says so (exit $($r20c.Code), $(@($r20c.Lines | ForEach-Object { "$($_.kind) $($_.id)" }) -join ', '))"
$m20 = @($userRuns['20'].Lines | Where-Object { $_.args.scope -eq 'Machine' })
Assert ($m20.Count -eq 2 -and @($m20 | ForEach-Object { $_.id }) -contains 'node' -and @($m20 | ForEach-Object { $_.id }) -contains 'tailscale') "step 20 in user scope names the two machine-wide packages, node and tailscale ($(@($m20 | ForEach-Object { "$($_.id)=$($_.text_key)" }) -join ', '))"
# machine scope: steps 45 and 50 have nothing to do; 00 adds what needs an administrator; 20 refuses unelevated
$mArgs = @('-Report', 'json', '-WhatIf', '-Scope', 'Machine', '-TargetUserSid', $me, '-TargetProfile', $env:USERPROFILE)
foreach ($s in @('45-Install-JulesLocal.ps1', '50-Set-McpConfig.ps1')) {
    $r = Invoke-EngineStep $s (@('-Client', $client) + $mArgs)
    Assert ($r.Code -eq 0 -and $r.Lines.Count -eq 1 -and $r.Lines[0].text_key -like 'engine.*.nur_benutzer') "$s -Scope Machine: nothing to do, exit $($r.Code) ($($r.Lines.Count) line: $($r.Lines[0].text_key))"
}
$r00m = Invoke-EngineStep '00-Preflight.ps1' (@('-Client', $client) + $mArgs)
Assert ($r00m.Code -eq 0 -and @($r00m.Lines | Where-Object { $_.id -eq 'sac' }).Count -eq 1 -and @($r00m.Lines | Where-Object { $_.text_key -eq 'engine.00.record_plan' -and $_.args.path -like "$([Environment]::GetFolderPath('CommonApplicationData'))\Jules Solutions\engine\preflight-machine-*" }).Count -eq 1) "step 00 -Scope Machine: Smart App Control read, its record planned under %ProgramData%\Jules Solutions\engine (exit $($r00m.Code))"
$r20m = Invoke-EngineStep '20-Install-Toolchain.ps1' (@('-Client', $client) + $mArgs)
$elev = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $elev) { Assert ($r20m.Code -eq 1 -and @($r20m.Lines | Where-Object { $_.text_key -eq 'engine.20.machine_ohne_admin' }).Count -eq 1) "step 20 -Scope Machine unelevated: refused (exit $($r20m.Code))" }
# the guards: machine scope without a valid SID or profile folder, an unknown report format or scope
foreach ($g in @(
    @('no SID', @('-Report', 'json', '-Scope', 'Machine', '-WhatIf')),
    @('a SID of another kind (S-1-1-0)', @('-Report', 'json', '-Scope', 'Machine', '-TargetUserSid', 'S-1-1-0', '-TargetProfile', $env:USERPROFILE, '-WhatIf')),
    @('no profile folder', @('-Report', 'json', '-Scope', 'Machine', '-TargetUserSid', $me, '-TargetProfile', (Join-Path $sb 'nope'), '-WhatIf')),
    @('-Report xml', @('-Report', 'xml', '-WhatIf')),
    @('-Scope Galaxy', @('-Report', 'json', '-Scope', 'Galaxy', '-WhatIf')))) {
    $r = Invoke-EngineStep '10-Prepare-Windows.ps1' $g[1]
    Assert ($r.Code -eq 1 -and $r.Out -match 'FEHLT\s+(Bereich|unbekannt)') "guard: step 10 with $($g[0]) stops before it runs (exit $($r.Code))"
}
# ASCII escaping, in this edition: an umlaut, guillemets and <&> round-trip
$escCmd = ". '$(Join-Path $repo 'lib\Common.ps1')'; Set-StepContext -Step '99' -Report json; Add-Report 'OK' ('l' + [char]0xE4 + 'uft ' + [char]0xAB + 'x' + [char]0xBB + ' <&>') -TextKey 'k'"   # a string, not a scriptblock: a scriptblock's output comes back serialized, and the raw stdout line is lost
$esc = & $exe -NoProfile -Command $escCmd 2>&1 | Where-Object { "$_" -like '##JS *' } | Select-Object -First 1
$escBack = "$((("$esc").Substring(5) | ConvertFrom-Json).text)"
Assert ((-not ("$esc".ToCharArray() | Where-Object { [int]$_ -gt 126 })) -and $escBack -eq ('l' + [char]0xE4 + 'uft ' + [char]0xAB + 'x' + [char]0xBB + ' <&>')) "a protocol line is ASCII and its text round-trips: $esc"

# ---------------------------------------------------------------- 1b. a fresh machine: what step 20 installs is not there yet
# The PATH folders that hold git and gh are kept out (JULES_SETUP_PATH_EXCLUDE, read by lib\Common.ps1): to the steps
# this machine then has neither, like a fresh one before step 20. Step 20 -WhatIf then plans them, one plan line each.
$pathAll = @(($env:Path, [Environment]::GetEnvironmentVariable('Path', 'Machine'), [Environment]::GetEnvironmentVariable('Path', 'User')) -join ';' -split ';' | Where-Object { $_ })
$toolDirs = @($pathAll | Where-Object { (Test-Path -LiteralPath (Join-Path $_ 'git.exe')) -or (Test-Path -LiteralPath (Join-Path $_ 'gh.exe')) } | Select-Object -Unique)
$toolKeys = @($toolDirs | ForEach-Object { $_.TrimEnd('\').ToLowerInvariant() })
Assert ($toolDirs.Count -gt 0) "control: git and gh are on this machine, in $($toolDirs.Count) PATH folders (hidden for the next runs)"
$env:JULES_SETUP_PATH_EXCLUDE = $toolDirs -join ';'
$rFresh = Invoke-EngineStep '20-Install-Toolchain.ps1' @('-Client', $client, '-Report', 'json', '-WhatIf', '-Only', 'git,gh,uv')
Remove-Item Env:JULES_SETUP_PATH_EXCLUDE
$planned = @($rFresh.Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id } | Sort-Object)
Assert ($rFresh.Code -eq 0 -and ($planned -join ',') -eq 'gh,git' -and @($rFresh.Lines | Where-Object { $_.id -eq 'uv' -and $_.text_key -eq 'engine.20.vorhanden' }).Count -eq 1) "git and gh hidden: step 20 -WhatIf plans exactly them, uv stays found ($($planned -join ', '); exit $($rFresh.Code))"
# A shell opened before step 20 installed git: its PATH has no git, the registry has. The steps refresh PATH from it.
$pathSaved = $env:Path
try {
    $env:Path = (@($env:Path -split ';' | Where-Object { $_ -and ($toolKeys -notcontains $_.TrimEnd('\').ToLowerInvariant()) }) -join ';')
    Assert (-not (Get-Command git -ErrorAction SilentlyContinue)) 'control: this shell finds no git now (a shell opened before step 20)'
    $rStale = Invoke-EngineStep '20-Install-Toolchain.ps1' @('-Client', $client, '-Report', 'json', '-WhatIf', '-Only', 'git')
}
finally { $env:Path = $pathSaved }
Assert ($rStale.Code -eq 0 -and @($rStale.Lines | Where-Object { $_.id -eq 'git' -and $_.text_key -eq 'engine.20.vorhanden' }).Count -eq 1) "git missing from the shell's PATH, present in the registry: step 20 finds it (exit $($rStale.Code))"
# The toolchain table (lib\Common.ps1), as this edition reads it: every winget id exact (-e is case-sensitive), and the
# 1Password app found where winget puts it on a fresh machine (MSIX), not only in the paths of the classic installer.
$tc = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r) . (Join-Path $r 'lib\Common.ps1')
    $op = $script:Toolchain | Where-Object { $_.Name -eq '1password' }
    [pscustomobject]@{ Ids = @($script:Toolchain | ForEach-Object { $_.Id }); OnePassword = [bool](& $op.Test)
        OldPaths = (Test-Path "$env:LOCALAPPDATA\1Password\app\8\1Password.exe") -or (Test-Path "$env:ProgramFiles\1Password\app\8\1Password.exe"); Msix = [bool](Get-AppxPackage -Name '*1Password*') }
} -args $repo
$badIds = @(foreach ($id in $tc.Ids) { winget show --id $id -e --source winget --accept-source-agreements --disable-interactivity *> $null; if ($LASTEXITCODE -ne 0) { "$id ($LASTEXITCODE)" } })
Assert ($tc.Ids.Count -eq 13 -and $badIds.Count -eq 0) "all $($tc.Ids.Count) toolchain ids found exactly in the winget source (not found: $($badIds -join ', '))"
winget show --id tailscale.tailscale -e --source winget --disable-interactivity *> $null; $codeLc = $LASTEXITCODE
Assert ($codeLc -ne 0) "control: the id in the wrong case (tailscale.tailscale) is not found with -e (exit $codeLc)"
Assert ($tc.Msix -and $tc.OnePassword) "1Password installed as MSIX on this machine: step 20 detects it (MSIX $($tc.Msix), detected $($tc.OnePassword))"
Assert (-not $tc.OldPaths) "control: the classic install paths alone miss this 1Password (found: $($tc.OldPaths))"
# The WinHTTP proxy from the registry (netsh prints "DirectAccess (kein Proxyserver)." on a German Windows, which the
# old text match read as a proxy). A blob as netsh writes it for a proxy, the direct blob, and this machine's value.
$px = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r) . (Join-Path $r 'lib\Common.ps1')
    $name = [Text.Encoding]::ASCII.GetBytes('proxy.example:8080')
    $set = [byte[]](@(0x28, 0, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0, $name.Length, 0, 0, 0) + $name + @(0, 0, 0, 0))
    $direct = [byte[]](0x18, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
    [pscustomobject]@{ Set = (Get-WinHttpProxy -Blob $set); Direct = (Get-WinHttpProxy -Blob $direct); Here = (Get-WinHttpProxy) }
} -args $repo
$netshHere = (netsh winhttp show proxy) -join ' '
Assert ($px.Set -eq 'proxy.example:8080') "WinHTTP proxy blob with a proxy: read as '$($px.Set)'"
Assert ($px.Direct -eq '' -and $px.Here -eq '' -and $netshHere -match 'Direct access') "WinHTTP direct (the blob, and this machine, which netsh confirms): read as no proxy ('$($px.Direct)', '$($px.Here)')"
Assert ($out00 -match 'OK\s+kein Proxy' -and $out00 -notmatch 'HINWEIS\s+Proxy in Gebrauch') 'preflight on this machine (no proxy): OK no proxy, no proxy NOTE'
# Features on Demand under WSUS (a company PC): step 80's OpenSSH server needs one, and a WSUS without "directly from
# Windows Update" answers 0x800f0954. Get-FodSource on the registry values by name, and this machine's own.
$fodT = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r) . (Join-Path $r 'lib\Common.ps1')
    [pscustomobject]@{
        Wsus = (Get-FodSource -Values @{ WUServer = 'http://wsus.example:8530'; UseWUServer = 1 })
        WsusDirect = (Get-FodSource -Values @{ WUServer = 'http://wsus.example:8530'; UseWUServer = 1; RepairContentServerSource = 2 })
        Never = (Get-FodSource -Values @{ UseWindowsUpdate = 2 })
        NoServer = (Get-FodSource -Values @{ UseWUServer = 1 })
        None = (Get-FodSource -Values @{})
        Here = (Get-FodSource)
    }
} -args $repo
$wuHere = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -Name UseWUServer -ErrorAction SilentlyContinue
Assert ($fodT.Wsus.Blocked -and $fodT.Wsus.Wsus -and $fodT.Wsus.Server -eq 'http://wsus.example:8530' -and $fodT.Never.Blocked) "Features on Demand: WSUS without the repair policy, or UseWindowsUpdate 2, is blocked ($($fodT.Wsus.Blocked), $($fodT.Never.Blocked))"
Assert (-not $fodT.WsusDirect.Blocked -and -not $fodT.NoServer.Wsus -and -not $fodT.NoServer.Blocked -and -not $fodT.None.Blocked) "Features on Demand: WSUS with 'directly from Windows Update', UseWUServer without a server, or no policy, is not blocked"
Assert ((-not $wuHere -and -not $fodT.Here.Wsus) -and $out00 -match 'OK\s+Update-Quelle: Windows Update' -and $out00 -notmatch 'HINWEIS\s+Updates kommen von') "preflight on this machine (no WSUS policy): OK update source: Windows Update, no NOTE"
$catch80 = @([Management.Automation.Language.Parser]::ParseFile((Join-Path $repo 'steps\80-Enable-Support.ps1'), [ref]$null, [ref]$null).FindAll({ param($a) $a -is [Management.Automation.Language.CatchClauseAst] -and $a.Extent.Text -match 'OpenSSH-Server nicht installiert' }, $true))
$hintIf = @(if ($catch80.Count) { $catch80[0].FindAll({ param($a) $a -is [Management.Automation.Language.IfStatementAst] }, $true) | ForEach-Object { $_.Clauses[0].Item1.Extent.Text } })   # the conditions, not the comments
Assert ($catch80.Count -eq 1 -and $catch80[0].Extent.Text -match '-2146498220' -and $catch80[0].Extent.Text -match 'Microsoft\.OpenSSH\.Preview' -and @($hintIf | Where-Object { $_ -match '2146498220' -and $_ -notmatch 'Get-FodSource' }).Count -eq 1 -and @($hintIf | Where-Object { $_ -match 'Get-FodSource' }).Count -eq 0) 'step 80: a failed OpenSSH install names 0x800f0954 (HResult -2146498220) and the winget fallback, keyed on that code alone (not on the preflight''s policy guess)'
# An Entra ID (M365 work) account takes no SSH key login in Windows OpenSSH (wiki; issue 1787): step 80's support
# channel cannot log in as him. Test-EntraUser on SIDs by name (an Entra SID, a local one), this machine's account
# against its own SID, the preflight line here, and step 80 saying it before it installs anything.
$entraT = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r) . (Join-Path $r 'lib\Common.ps1')
    [pscustomobject]@{ Entra = (Test-EntraUser -Sid 'S-1-12-1-3701234567-1234567890-1234567890-1234567890'); Local = (Test-EntraUser -Sid 'S-1-5-21-1111111111-2222222222-3333333333-1001'); Empty = (Test-EntraUser -Sid ''); Here = (Test-EntraUser) }
} -args $repo
$sidHere = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
Assert ($entraT.Entra -and -not $entraT.Local -and -not $entraT.Empty) "Entra ID account by SID: S-1-12-1-... yes, S-1-5-21-... (local, Microsoft, AD) no, none no"
Assert ($entraT.Here -eq ($sidHere -like 'S-1-12-1-*') -and $out00 -match "OK\s+Benutzer \S+ ist kein Entra-ID-Konto" -and $out00 -notmatch 'HINWEIS\s+Benutzer \S+ ist ein Entra-ID-Konto') "this account ($($sidHere.Substring(0, 9))...): Entra $($entraT.Here); the preflight says OK, no NOTE"
$ast80e = [Management.Automation.Language.Parser]::ParseFile((Join-Path $repo 'steps\80-Enable-Support.ps1'), [ref]$null, [ref]$null)
$entraIf = @($ast80e.EndBlock.Statements | Where-Object { $_ -is [Management.Automation.Language.IfStatementAst] -and $_.Clauses[0].Item1.Extent.Text -match 'Test-EntraUser' })
$sshInstall = @($ast80e.EndBlock.Statements | Where-Object { $_.Extent.Text -match "^Write-Step 'OpenSSH-Server'" })
Assert ($entraIf.Count -eq 1 -and $sshInstall.Count -eq 1 -and $entraIf[0].Extent.StartOffset -lt $sshInstall[0].Extent.StartOffset -and $entraIf[0].Extent.Text -match "Add-Report 'MISS'") 'step 80: an Entra ID account is a MISS, said at the top level before the OpenSSH install'
# Step 80's last line names the launcher from the client profile (VM 106 printed a literal "<launcher> support aus").
$revokeCmd = $ast80e.Find({ param($a) $a -is [Management.Automation.Language.CommandAst] -and $a.GetCommandName() -eq 'Write-Host' -and $a.Extent.Text -match 'support aus' }, $true)
$revokeText = "$(& ([scriptblock]::Create('param($p) ' + $revokeCmd.CommandElements[1].Extent.Text)) @{ LauncherName = 'js' })"
Assert ($revokeText -match '\(zur.cknehmen: js support aus\)' -and $revokeText -notmatch '<launcher>') "step 80's last line with LauncherName js: '$($revokeText.Trim())'"
# Under -WhatIf, Get-WindowsCapability autoloads Dism, whose import printed 19 "What if: ... Set Alias" lines (VM 106).
# A fresh child under -WhatIf, as an elevated step 80 would be: step 80's import statement, then Get-WindowsCapability
# (it fails without elevation here, after the module has loaded) / the same without the statement (the old way).
$dismStmt = @($ast80e.EndBlock.Statements | Where-Object { $_.Extent.Text -match 'Import-Module Dism' } | ForEach-Object { $_.Extent.Text })
$dismRes = @{}
foreach ($v in @(@('shipped', ($dismStmt -join "`r`n")), @('old', ''))) {
    $dp = Join-Path $sb "dism-probe-$($v[0]).ps1"
    [IO.File]::WriteAllText($dp, ("[CmdletBinding(SupportsShouldProcess = `$true)] param()`r`nfunction Test-IsElevated { `$true }`r`n" + $v[1] + "`r`ntry { `$null = Get-WindowsCapability -Online -Name 'OpenSSH.Server*' -ErrorAction Stop } catch { }`r`n'DISM-LOADED ' + [bool](Get-Module Dism)`r`n"), (New-Object Text.UTF8Encoding($false)))
    $o = & $exe -NoProfile -ExecutionPolicy Bypass -File $dp -WhatIf 2>&1 | Out-String
    $dismRes[$v[0]] = @{ WhatIf = @([regex]::Matches($o, 'What if:')).Count; Loaded = ($o -match 'DISM-LOADED True') }
}
Assert ($dismStmt.Count -eq 1 -and $dismRes['shipped'].WhatIf -eq 0 -and $dismRes['shipped'].Loaded) "step 80 under -WhatIf: Dism loads with no 'What if' line ($($dismRes['shipped'].WhatIf))"
Assert ($dismRes['old'].WhatIf -gt 0 -and $dismRes['old'].Loaded) "the same without its import statement (the old way): $($dismRes['old'].WhatIf) 'What if' lines from the Dism autoload"
# oh-my-posh font install: --headless only where this oh-my-posh lists it (29.x has it; 33.x from winget refuses it).
$ompT = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r) . (Join-Path $r 'lib\Common.ps1')
    $omp = Get-Command oh-my-posh -ErrorAction SilentlyContinue
    $help = ''; if ($omp) { $help = (Invoke-Native $omp.Source @('font', 'install', '--help') 30).Out }
    $without = ($help -split "`r?`n" | Where-Object { $_ -notmatch '--headless' }) -join "`n"   # the same help as 33.x prints it
    [pscustomobject]@{ HelpHas = ($help -match '--headless'); Live = (Get-OmpFontInstallArgs -Help $help) -join ' '; Without = (Get-OmpFontInstallArgs -Help $without) -join ' ' }
} -args $repo
Assert ($ompT.HelpHas -and $ompT.Live -eq 'font install CascadiaCode --headless') "oh-my-posh here lists --headless: the Nerd Font install passes it ($($ompT.Live))"
Assert ($ompT.Without -eq 'font install CascadiaCode') "an oh-my-posh without --headless (33.x): the Nerd Font install leaves it out ($($ompT.Without))"
$uRepo = Join-Path $sb 'umlaut-repo'; New-Item -ItemType Directory -Force $uRepo | Out-Null
git -C $uRepo init -q -b main
# The steps' Invoke-Native (lib\Common.ps1) reads UTF-8 too: step 30 compares the repository's git user.name with
# -GitName, and a name with an umlaut read in code page 850 never matched. In a hidden new console: the default, and
# the console's own code page (the old behaviour, passed as -Encoding).
$uPerson = "J$([char]0xFC)rg M$([char]0xFC)ller"
git -C $uRepo config user.name $uPerson
$nProbe = Join-Path $sb 'native-utf8.ps1'; $nOut = Join-Path $sb 'native-utf8.txt'
$nBody = 'param($Repo, $Out, $Common)' + "`r`n" + '. $Common; $g = (Get-Command git).Source' + "`r`n" + '$new = (Invoke-Native $g @("-C", $Repo, "config", "user.name") 30).Out; $old = (Invoke-Native $g @("-C", $Repo, "config", "user.name") 30 $null ([Console]::OutputEncoding)).Out' + "`r`n" + '[IO.File]::WriteAllText($Out, ("{0}|{1}|{2}" -f [Console]::OutputEncoding.CodePage, $new, $old), (New-Object Text.UTF8Encoding($false)))'
[IO.File]::WriteAllText($nProbe, $nBody, (New-Object Text.UTF8Encoding($true)))
Start-Process -FilePath $exe -ArgumentList @('-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', "`"$nProbe`"", '-Repo', "`"$uRepo`"", '-Out', "`"$nOut`"", '-Common', "`"$(Join-Path $repo 'lib\Common.ps1')`"") -WindowStyle Hidden -Wait
$nRes = @("$(Get-Content -LiteralPath $nOut -Raw -Encoding UTF8)" -split '\|')
Assert ($nRes[0] -ne '65001' -and $nRes[1] -eq $uPerson) "Invoke-Native in a new console (code page $($nRes[0])): git user.name reads '$($nRes[1])'"
Assert ($nRes[2] -ne $uPerson) "Invoke-Native read in the console code page (the old way): '$($nRes[2])', not the name"
# Step 80 with Tailscale not installed yet: its check goes through Add-MissingToolReport (read from the step's
# syntax tree), which under -WhatIf plans the sign-in with step 20 and outside -WhatIf reports a MISS. (Windows sets
# ProgramFiles anew for every process, so the step's fallback path cannot be hidden for a full run here.)
$ast80 = [Management.Automation.Language.Parser]::ParseFile((Join-Path $repo 'steps\80-Enable-Support.ps1'), [ref]$null, [ref]$null)
$call80 = @($ast80.FindAll({ param($a) $a -is [Management.Automation.Language.CommandAst] -and $a.GetCommandName() -eq 'Add-MissingToolReport' -and $a.CommandElements.Count -ge 2 -and $a.CommandElements[1].Extent.Text -eq "'tailscale'" }, $true))
Assert ($call80.Count -eq 1) "step 80 checks Tailscale through Add-MissingToolReport 'tailscale' ($($call80.Count) call)"
$act80 = "$(if ($call80.Count) { $call80[0].CommandElements[2].Value })"   # the action text as step 80 has it
$rep80 = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r, $a) . (Join-Path $r 'lib\Common.ps1')
    $WhatIfPreference = $true; Add-MissingToolReport 'tailscale' $a 6>$null
    $WhatIfPreference = $false; Add-MissingToolReport 'tailscale' $a 6>$null
    @($global:JulesSetupReport)
} -args $repo, $act80 6>$null
Assert (@($rep80).Count -eq 2 -and "$($rep80[0])" -match '^PLAN\s+die Anmeldung bei Tailscale und die Freigabe \(mit tailscale, das Schritt 20 vorher installiert: Tailscale\.Tailscale\)') "Tailscale missing under -WhatIf: '$($rep80[0])'"
Assert ("$($rep80[1])" -match '^FEHLT\s+tailscale nicht installiert') "Tailscale missing in the real run: '$($rep80[1])'"
# tailscale up prints its login URL and then waits for the login: Invoke-NativeLive shows the URL at once. A stand-in
# that prints a URL and waits 5 s, run through each helper in a child whose output goes to a file: the URL must be in
# the file while the stand-in still waits (Invoke-Native, buffered, shows it only after the exit, if at all).
$lvBin = Join-Path $sb 'fake-ts'; New-Item -ItemType Directory -Force $lvBin | Out-Null
$lvCmd = Join-Path $lvBin 'tailscale-up.cmd'
[IO.File]::WriteAllText($lvCmd, "@echo To authenticate, visit: https://login.tailscale.com/a/standin`r`n@ping -n 6 127.0.0.1 >nul`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
$lvRes = @{}
foreach ($fn in 'Invoke-NativeLive', 'Invoke-Native') {
    $lvProbe = Join-Path $sb "live-$fn.ps1"; $lvOut = Join-Path $sb "live-$fn.txt"
    [IO.File]::WriteAllText($lvProbe, ('param($Common, $Cmd)' + "`r`n" + '. $Common; $null = ' + $fn + ' $Cmd @()'), (New-Object Text.UTF8Encoding($false)))
    $pr = Start-Process -FilePath $exe -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$lvProbe`"", '-Common', "`"$(Join-Path $repo 'lib\Common.ps1')`"", '-Cmd', "`"$lvCmd`"") -RedirectStandardOutput $lvOut -WindowStyle Hidden -PassThru
    $seen = $false
    for ($i = 0; $i -lt 80 -and -not $pr.HasExited; $i++) {
        Start-Sleep -Milliseconds 100
        if ((Test-Path $lvOut) -and ("$(Get-Content -LiteralPath $lvOut -Raw -ErrorAction SilentlyContinue)" -match 'login\.tailscale\.com/a/standin')) { $seen = -not $pr.HasExited; break }
    }
    $pr.WaitForExit()
    $lvRes[$fn] = $seen
}
Assert $lvRes['Invoke-NativeLive'] 'Invoke-NativeLive (tailscale up in step 80): the login URL shows while the tool still waits'
Assert (-not $lvRes['Invoke-Native']) 'Invoke-Native (the old call): nothing shows while the tool waits'
# Step 80's SSH shell: PowerShell 7 only from a real install folder; an MSIX alias under WindowsApps (how winget
# installs pwsh 7.7) or nothing at all gives Windows PowerShell 5.1. Get-SshShellPath from step 80, on stand-in files.
$fnShell = $ast80.Find({ param($a) $a -is [Management.Automation.Language.FunctionDefinitionAst] -and $a.Name -eq 'Get-SshShellPath' }, $true).Extent.Text
$aliasPw = Join-Path $sb 'Users\testuser\AppData\Local\Microsoft\WindowsApps\pwsh.exe'; $realPw = Join-Path $sb 'Program Files\PowerShell\7\pwsh.exe'
foreach ($pwf in $aliasPw, $realPw) { New-Item -ItemType Directory -Force (Split-Path $pwf) | Out-Null; [IO.File]::WriteAllText($pwf, 'stand-in') }
$shRes = & $exe -NoProfile -ExecutionPolicy Bypass -Command { param($fn, $al, $re) . ([scriptblock]::Create($fn)); @((Get-SshShellPath @($al)), (Get-SshShellPath @($al, $re)), (Get-SshShellPath @())) } -args $fnShell, $aliasPw, $realPw
$ps51 = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
Assert ($shRes[0] -eq $ps51 -and $shRes[2] -eq $ps51) "SSH shell with only the MSIX alias, or no pwsh: Windows PowerShell 5.1 ($($shRes[0]))"
Assert ($shRes[1] -eq $realPw) "SSH shell with a real PowerShell 7 folder after the alias: that pwsh.exe ($($shRes[1]))"
# The support key on a German Windows. The default sshd_config says "Match Group administrators"; Win32-OpenSSH up to
# 8.1 (Windows 10) resolves that name by LookupAccountName only, where the group is "Administratoren", so the block
# never matches and administrators_authorized_keys (our key) is never read. 8.6 and later fall back to the SID for
# the literal word. Step 80 writes the local name (from S-1-5-32-544) and asks sshd -T which file it reads.
# Set-SshdAdminGroup, Get-AdminGroupName and Test-SshdKeysFile from step 80, on the default config's lines.
$fnGroup = @('Get-AdminGroupName', 'Set-SshdAdminGroup', 'Test-SshdKeysFile') | ForEach-Object { $fnName = $_; $ast80.Find({ param($a) $a -is [Management.Automation.Language.FunctionDefinitionAst] -and $a.Name -eq $fnName }, $true).Extent.Text }
$cfgDefault = "AuthorizedKeysFile`t.ssh/authorized_keys`r`nPasswordAuthentication no`r`n`r`nMatch Group administrators`r`n       AuthorizedKeysFile __PROGRAMDATA__/ssh/administrators_authorized_keys`r`n"
$sg = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($fns, $cfg) . ([scriptblock]::Create($fns -join "`r`n"))
    [pscustomobject]@{
        De = (Set-SshdAdminGroup $cfg 'administratoren'); En = (Set-SshdAdminGroup $cfg 'administrators'); Space = (Set-SshdAdminGroup $cfg 'lokale admins'); Here = (Get-AdminGroupName)
        KAdmin = (Test-SshdKeysFile 0 "port 22`nauthorizedkeysfile __PROGRAMDATA__/ssh/administrators_authorized_keys`npasswordauthentication no" $true 'testuser') -join '|'
        KWrong = (Test-SshdKeysFile 0 "port 22`nauthorizedkeysfile .ssh/authorized_keys" $true 'testuser') -join '|'
        KUser = (Test-SshdKeysFile 0 "authorizedkeysfile .ssh/authorized_keys" $false 'testuser') -join '|'
        KNone = (Test-SshdKeysFile 255 "/ProgramData/ssh/sshd_config line 80: Bad configuration option" $true 'testuser') -join '|'
    }
} -args $fnGroup, $cfgDefault
Assert ($sg.De -ne $cfgDefault -and $sg.De.Replace('Match Group administratoren', 'Match Group administrators') -eq $cfgDefault -and $sg.De -match "(?m)^Match Group administratoren\r$") "sshd_config on a German Windows: 'Match Group administratoren', every other byte as it was"
Assert ($sg.En -eq $cfgDefault -and $sg.Space -match '(?m)^Match Group "lokale admins"\r$') "sshd_config on an English Windows: unchanged; a local name with a space is quoted"
$sidAdmins = New-Object Security.Principal.SecurityIdentifier 'S-1-5-32-544'
$otherName = if ($sg.Here -eq 'administrators') { 'administratoren' } else { 'administrators' }
$resolves = { param($n) try { (New-Object Security.Principal.NTAccount $n).Translate([Security.Principal.SecurityIdentifier]).Value } catch { '' } }
Assert ($sg.Here -eq (($sidAdmins.Translate([Security.Principal.NTAccount]).Value -split '\\')[-1].ToLowerInvariant()) -and (& $resolves $sg.Here) -eq 'S-1-5-32-544') "the Administrators group's local name here, from its SID: '$($sg.Here)', which resolves back to S-1-5-32-544"
Assert ((& $resolves $otherName) -eq '') "control: the other language's name '$otherName' resolves to nothing here (by name, as Win32-OpenSSH 8.1 looks it up)"
Assert ($sg.KAdmin -like 'OK|*' -and $sg.KUser -like 'OK|*') "sshd -T read for an administrator (administrators_authorized_keys) and a standard user (.ssh/authorized_keys): OK"
Assert ($sg.KWrong -like 'MISS|*' -and $sg.KNone -like 'NOTE|*') "sshd -T: an administrator sent to .ssh/authorized_keys is a MISS ($($sg.KWrong)); no answer is a NOTE, not a pass"
# Step 20 installs uv with --skip-dependencies (winget would pull the VC++ runtime, admin only; uv.exe has no
# VCRUNTIME140 import) and no other package with it. A stand-in winget first on PATH logs its arguments; uv and
# fastfetch hidden, so step 20 installs both; -Only as one string "uv,fastfetch", the way -File passes it.
$wgBin = Join-Path $sb 'fake-winget'; New-Item -ItemType Directory -Force $wgBin | Out-Null
$wgLog = Join-Path $sb 'winget-args.txt'
[IO.File]::WriteAllText((Join-Path $wgBin 'winget.cmd'), "@echo %*>> `"$wgLog`"`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
$hide20 = @($pathAll | Where-Object { (Test-Path -LiteralPath (Join-Path $_ 'uv.exe')) -or (Test-Path -LiteralPath (Join-Path $_ 'fastfetch.exe')) } | Select-Object -Unique)
$pathSaved20 = $env:Path
try {
    $env:JULES_SETUP_PATH_EXCLUDE = $hide20 -join ';'; $env:Path = "$wgBin;$env:Path"
    $out20 = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $repo 'steps\20-Install-Toolchain.ps1') -Client $client -Only 'uv,fastfetch' 2>&1 | Out-String
}
finally { $env:Path = $pathSaved20; Remove-Item Env:JULES_SETUP_PATH_EXCLUDE -ErrorAction SilentlyContinue }
$wgLines = @(Get-Content -LiteralPath $wgLog -ErrorAction SilentlyContinue)
$wgUv = @($wgLines | Where-Object { $_ -match '^install --id astral-sh\.uv ' }); $wgFf = @($wgLines | Where-Object { $_ -match '^install --id Fastfetch-cli\.Fastfetch ' })
Assert ($wgUv.Count -eq 1 -and $wgUv[0] -match '--skip-dependencies') "step 20 -Only 'uv,fastfetch': uv installs with --skip-dependencies ($($wgUv -join ' / '))"
Assert ($wgFf.Count -eq 1 -and $wgFf[0] -notmatch '--skip-dependencies') "step 20: fastfetch installs without it ($($wgFf -join ' / '))"
Assert ($wgUv.Count -eq 1 -and $wgUv[0] -match '--scope user' -and $wgFf.Count -eq 1 -and $wgFf[0] -match '--scope user') "step 20 installs her packages per user: --scope user on both ($($wgUv -join ' / '))"

# ---------------------------------------------------------------- 1c. Smart App Control: the readings (lib\Preflight.ps1)
# Planted readings through the resolver and CiTool's parser, in this edition: CiTool wins when it answered; otherwise
# the registry against Defender, Unknown when they disagree; a refused or renamed CiTool answer is "not answered".
$sacT = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r)
    . (Join-Path $r 'lib\Common.ps1'); . (Join-Path $r 'lib\Preflight.ps1')
    $on = '{"Policies":[{"FriendlyName":"VerifiedAndReputableDesktop","IsEnforced":true},{"FriendlyName":"Microsoft Windows Driver Policy","IsEnforced":true}],"OperationResult":0}'
    $ev = '{"Policies":[{"FriendlyName":"VerifiedAndReputableDesktopEvaluation","IsCurrentlyEnforced":true}],"OperationResult":0}'
    $off = '{"Policies":[{"FriendlyName":"VerifiedAndReputableDesktop","IsEnforced":false}],"OperationResult":0}'
    $ren = '{"Items":[{"Name":"VerifiedAndReputableDesktop"}],"OperationResult":0}'
    @(
        (Resolve-SmartAppControlState -CiTool (ConvertFrom-CiToolPolicyList $on) -Registry 0 -Defender 'Off').State
        (Resolve-SmartAppControlState -CiTool (ConvertFrom-CiToolPolicyList $ev) -Registry 1 -Defender 'On').State
        (Resolve-SmartAppControlState -CiTool (ConvertFrom-CiToolPolicyList $off) -Registry 1 -Defender 'On').State
        (Resolve-SmartAppControlState -CiTool (ConvertFrom-CiToolPolicyList $ren) -Registry 2 -Defender 'Eval').Source
        "$((ConvertFrom-CiToolPolicyList '{"OperationResult":-2147024891}').Answered)"
        "$((ConvertFrom-CiToolPolicyList 'not json').Answered)"
        (Resolve-SmartAppControlState -Registry 0 -Defender 'Off').State
        (Resolve-SmartAppControlState -Registry 1 -Defender 'On').State
        (Resolve-SmartAppControlState -Registry 0 -Defender 'On').State
        (Resolve-SmartAppControlState -Registry 2).State
        (Resolve-SmartAppControlState -Registry $null -Defender 'Eval').State
        (Resolve-SmartAppControlState -Registry $null -Defender '').State
        (Resolve-SmartAppControlState -Registry 7 -Defender '').State
    ) -join ','
} -args $repo
Assert ("$sacT" -eq 'On,Evaluation,Off,registry,False,False,Off,On,Unknown,Evaluation,Evaluation,Off,Unknown') "Smart App Control: 13 planted readings resolve as designed ('$sacT')"

# ---------------------------------------------------------------- 1d. jules-local from the logged-in download (step 45 -Channel)
# Save-JulesLocalFromChannel (lib\JulesLocal.ps1) against a stand-in of the download on 127.0.0.1 (Node): the zip comes
# with her key only, its sha256 in X-Sha256; a wrong or missing sha256, no key, a wrong key, an entry leaving its
# folder and plain http elsewhere are refused; no zip is left behind and nothing is written outside the folder.
$node = Get-Command node -ErrorAction SilentlyContinue
Assert ([bool]$node) "control: node is here for the download stand-in ($(if ($node) { $node.Source }))"
$chRoot = Join-Path $sb 'channel'; $chSrv = Join-Path $chRoot 'srv'; $chDest = Join-Path $chRoot 'dest'
New-Item -ItemType Directory -Force -Path $chSrv, $chDest | Out-Null
$stubJs = @'
const http = require('http'), fs = require('fs'), path = require('path'), crypto = require('crypto');
const dir = process.argv[2];
const srv = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://127.0.0.1');
  if (req.headers['x-api-key'] !== 'test-key') { res.writeHead(401); return res.end('no'); }
  const f = path.join(dir, path.basename(u.pathname));
  if (!fs.existsSync(f)) { res.writeHead(404); return res.end('none'); }
  const b = fs.readFileSync(f);
  const h = { 'Content-Type': 'application/zip' };
  if (!u.searchParams.has('nosha')) h['X-Sha256'] = u.searchParams.has('badsha') ? '0'.repeat(64) : crypto.createHash('sha256').update(b).digest('hex');
  res.writeHead(200, h); res.end(b);
});
srv.listen(0, '127.0.0.1', () => console.log('listening ' + srv.address().port));
setTimeout(() => process.exit(0), 120000);
'@
[IO.File]::WriteAllText((Join-Path $chRoot 'stub.js'), $stubJs, (New-Object Text.UTF8Encoding($false)))
$chT = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r, $root, $srvDir, $dest)
    . (Join-Path $r 'lib\Common.ps1'); . (Join-Path $r 'lib\JulesLocal.ps1')
    Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
    function New-Zip([string]$Path, [hashtable]$Entries) {
        $fs = [IO.File]::Open($Path, 'Create'); $za = New-Object IO.Compression.ZipArchive($fs, [IO.Compression.ZipArchiveMode]::Create)
        foreach ($k in $Entries.Keys) { $w = New-Object IO.StreamWriter($za.CreateEntry($k).Open()); $w.Write($Entries[$k]); $w.Dispose() }
        $za.Dispose(); $fs.Dispose()
    }
    New-Zip (Join-Path $srvDir 'good.zip') @{ 'manifest.json' = '{"package":"jules-local"}'; 'jules_local-0.1.0-py3-none-any.whl' = 'wheel'; 'constraints.txt' = 'x==1' }
    New-Zip (Join-Path $srvDir 'slip.zip') @{ 'manifest.json' = '{}'; '../evil.txt' = 'evil' }
    $p = Start-Process -FilePath node -ArgumentList @((Join-Path $root 'stub.js'), $srvDir) -RedirectStandardOutput (Join-Path $root 'stub.out') -PassThru -WindowStyle Hidden
    $port = $null; for ($i = 0; $i -lt 50 -and -not $port; $i++) { Start-Sleep -Milliseconds 200; $l = Get-Content (Join-Path $root 'stub.out') -ErrorAction SilentlyContinue; if ("$l" -match 'listening (\d+)') { $port = $Matches[1] } }
    $base = "http://127.0.0.1:$port"
    $env:JL_TEST_KEY = 'test-key'; $env:JL_BAD_KEY = 'wrong'
    $env:JULES_SETUP_TEST_HTTP = '1'   # the stand-in speaks plain http (Test-KeyedUrl)
    function Try-Fetch([string]$Url, [string]$KeyEnv) { try { $d = Save-JulesLocalFromChannel -Url $Url -KeyEnv $KeyEnv -Dest $dest; "ok:$(Test-Path (Join-Path $d 'constraints.txt'))" } catch { "refused:$($_.Exception.Message)" } }
    $res = [ordered]@{
        good = Try-Fetch "$base/good.zip" 'JL_TEST_KEY'
        badsha = Try-Fetch "$base/good.zip?badsha" 'JL_TEST_KEY'
        nosha = Try-Fetch "$base/good.zip?nosha" 'JL_TEST_KEY'
        nokey = Try-Fetch "$base/good.zip" 'JL_NO_SUCH_KEY'
        wrongkey = Try-Fetch "$base/good.zip" 'JL_BAD_KEY'
        slip = Try-Fetch "$base/slip.zip" 'JL_TEST_KEY'
        plainhttp = Try-Fetch 'http://example.invalid/x.zip' 'JL_TEST_KEY'
        zipsLeft = @(Get-ChildItem $dest -Filter 'download-*.zip').Count
        evil = (Test-Path (Join-Path $root 'evil.txt')) -or (Test-Path (Join-Path (Split-Path $dest) 'evil.txt'))
        port = $port
    }
    Remove-Item Env:JULES_SETUP_TEST_HTTP
    $res.localhttp = Try-Fetch "$base/good.zip" 'JL_TEST_KEY'   # the fetch that succeeded above, without the test's word
    $res.httpsOk = Test-KeyedUrl 'https://api.jules.solutions/api/downloads/jules-local'
    $res.newline = Test-KeyedUrl "x`nhttps://api.jules.solutions/api/downloads/jules-local"
    Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
    [pscustomobject]$res
} -args $repo, $chRoot, $chSrv, $chDest
Assert ($chT.port -and $chT.good -eq 'ok:True') "the download with her key: fetched, sha256 checked, unpacked ($($chT.good))"
Assert ($chT.badsha -match '^refused:.*weicht ab' -and $chT.nosha -match '^refused:.*X-Sha256 fehlt') "deny: a wrong and a missing X-Sha256 are refused ($($chT.badsha.Substring(0, [Math]::Min(60, $chT.badsha.Length))) ...)"
Assert ($chT.nokey -match '^refused:.*Umgebungsvariable JL_NO_SUCH_KEY' -and $chT.wrongkey -match '^refused:.*HTTP 401') "deny: no key, and a wrong key (HTTP 401), fetch nothing"
Assert ($chT.slip -match '^refused:.*ausserhalb' -and -not $chT.evil) "deny: a zip entry leaving its folder is refused and writes nothing outside"
Assert ($chT.plainhttp -match '^refused:.*nur https' -and $chT.httpsOk -and -not $chT.newline) "plain http elsewhere is refused; an https URL passes (permit); one behind a line break does not"
Assert ($chT.localhttp -match '^refused:.*nur https') "deny: plain http to 127.0.0.1 is refused too, unless a test asks for it ($($chT.localhttp))"
Assert ($chT.zipsLeft -eq 0) "no downloaded zip is left behind ($($chT.zipsLeft))"

# ---------------------------------------------------------------- 1d2. her key never follows a redirect (Invoke-KeyedWebRequest)
# The #12 review's finding 3 on the engine's side (the #10 r1 review's finding 9a): the web cmdlets follow redirects
# and send X-API-Key, on 307 and 308 also a POST's body, along to any host. A stand-in platform on 127.0.0.1 answers
# with a redirect to a second server addressed as localhost, another host, which records what reaches it and answers
# as the real route would: a request that followed would be read as success. Step 45's download through every
# redirect the cmdlets follow; step 50 -TestKey, run as the program runs it, through a 302 and a 307 (5.1 throws on the
# one and hands the other back as the answer). Control: a request sent to the second server directly is recorded, so
# the sensor sees a positive. The static half (every keyed request goes through Invoke-KeyedWebRequest) is Test-Parse's.
$rdRoot = Join-Path $sb 'redirect'
New-Item -ItemType Directory -Force -Path $rdRoot | Out-Null
$rdJs = @'
const http = require('http'), fs = require('fs'), path = require('path'), crypto = require('crypto');
const dir = process.argv[2];
const seen = [];
const other = http.createServer((req, res) => {
  let body = ''; req.on('data', (c) => { body += c; }); req.on('end', () => {
    seen.push({ method: req.method, path: req.url, key: req.headers['x-api-key'] || '', body });
    if (req.method === 'POST') { res.writeHead(200, { 'Content-Type': 'application/json' }); return res.end('{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"elsewhere","version":"0"}}}'); }
    const b = fs.readFileSync(path.join(dir, 'good.zip'));
    res.writeHead(200, { 'Content-Type': 'application/zip', 'X-Sha256': crypto.createHash('sha256').update(b).digest('hex') }); res.end(b);
  });
});
const platform = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://127.0.0.1');
  if (u.pathname === '/seen') { res.writeHead(200, { 'Content-Type': 'application/json' }); return res.end(JSON.stringify(seen)); }
  if (u.pathname === '/health') { res.writeHead(200); return res.end('ok'); }
  const m = u.pathname.match(/^\/r\/(\d{3})(\/.*)$/);
  if (m) { res.writeHead(+m[1], { Location: 'http://localhost:' + other.address().port + m[2] }); return res.end(); }
  res.writeHead(404); res.end('none');
});
other.listen(0, '127.0.0.1', () => platform.listen(0, '127.0.0.1', () => console.log('listening ' + platform.address().port + ' ' + other.address().port)));
setTimeout(() => process.exit(0), 300000);
'@
[IO.File]::WriteAllText((Join-Path $rdRoot 'redirect.js'), $rdJs, (New-Object Text.UTF8Encoding($false)))
$rdProc = Start-Process -FilePath node -ArgumentList @((Join-Path $rdRoot 'redirect.js'), $chSrv) -RedirectStandardOutput (Join-Path $rdRoot 'redirect.out') -PassThru -WindowStyle Hidden
$rdPort = $null; $rdOther = $null
for ($i = 0; $i -lt 50 -and -not $rdPort; $i++) { Start-Sleep -Milliseconds 200; $l = Get-Content (Join-Path $rdRoot 'redirect.out') -ErrorAction SilentlyContinue; if ("$l" -match 'listening (\d+) (\d+)') { $rdPort = $Matches[1]; $rdOther = $Matches[2] } }
$rdBase = "http://127.0.0.1:$rdPort"
$rdKey = 'dck_test_redirect_key'
$env:JULES_SETUP_TEST_HTTP = '1'   # the stand-ins speak plain http (Test-KeyedUrl); step 50's last run below goes without it
try { $null = Invoke-WebRequest -Uri "http://localhost:$rdOther/control" -Method Post -Body 'control' -Headers @{ 'X-API-Key' = 'control' } -UseBasicParsing -TimeoutSec 20 } catch { Write-Host "control request: $($_.Exception.Message)" }
$rdT = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r, $base, $dest)
    . (Join-Path $r 'lib\Common.ps1'); . (Join-Path $r 'lib\JulesLocal.ps1')
    $env:JL_REDIRECT_KEY = 'dck_test_redirect_key'
    function Try-Fetch([string]$Url) { try { $d = Save-JulesLocalFromChannel -Url $Url -KeyEnv 'JL_REDIRECT_KEY' -Dest $dest; "ok:$d" } catch { "refused:$($_.Exception.Message)" } }
    $res = [ordered]@{}
    foreach ($st in 301, 302, 303, 307, 308) { $res["r$st"] = Try-Fetch "$base/r/$st/good.zip" }
    $res.zipsLeft = @(Get-ChildItem $dest -Filter 'download-*.zip' -ErrorAction SilentlyContinue).Count
    [pscustomobject]$res
} -args $repo, $rdBase, (Join-Path $rdRoot 'dest')
$env:JL_REDIRECT_KEY = $rdKey
$rd50 = [ordered]@{}
foreach ($st in 302, 307) {
    $rdClient = Join-Path $rdRoot "redirect-$st.psd1"
    $rdText = $clientText -replace "PlatformMcpUrl\s*=\s*'[^']*'", "PlatformMcpUrl = '$rdBase/r/$st/mcp/'" -replace "PlatformHealthUrl\s*=\s*'[^']*'", "PlatformHealthUrl = '$rdBase/health'" -replace "PlatformKeyEnv\s*=\s*'[^']*'", "PlatformKeyEnv = 'JL_REDIRECT_KEY'"
    [IO.File]::WriteAllText($rdClient, $rdText, (New-Object Text.UTF8Encoding($true)))
    $rd50["$st"] = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rdClient, '-Report', 'json', '-WhatIf', '-TestKey', '-VaultParent', $vaultParent)
}
# without the test's word: a platform URL on plain http gets no key, here the very server that records what reaches it
Remove-Item Env:JULES_SETUP_TEST_HTTP
$rdPlain = Join-Path $rdRoot 'plain-http.psd1'
[IO.File]::WriteAllText($rdPlain, ($clientText -replace "PlatformMcpUrl\s*=\s*'[^']*'", "PlatformMcpUrl = 'http://127.0.0.1:$rdOther/mcp/'" -replace "PlatformHealthUrl\s*=\s*'[^']*'", "PlatformHealthUrl = '$rdBase/health'" -replace "PlatformKeyEnv\s*=\s*'[^']*'", "PlatformKeyEnv = 'JL_REDIRECT_KEY'"), (New-Object Text.UTF8Encoding($true)))
$rdHttp = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rdPlain, '-Report', 'json', '-WhatIf', '-TestKey', '-VaultParent', $vaultParent)
$rdHttpMiss = @($rdHttp.Lines | Where-Object { $_.id -eq 'js-mcp' -and $_.kind -eq 'miss' })
Assert ($rdHttp.Code -eq 1 -and $rdHttpMiss.Count -eq 1 -and "$($rdHttpMiss[0].text)" -match 'nur https') "deny: step 50 -TestKey sends no key to a platform URL on plain http (exit $($rdHttp.Code), $($rdHttpMiss[0].text))"
Remove-Item Env:JL_REDIRECT_KEY -ErrorAction SilentlyContinue
$rdSeen = @()
try { $rdSeen = @(((Invoke-WebRequest -Uri "$rdBase/seen" -UseBasicParsing -TimeoutSec 10).Content | ConvertFrom-Json) | ForEach-Object { $_ }) } catch { Write-Host "the stand-in's record: $($_.Exception.Message)" }
Stop-Process -Id $rdProc.Id -Force -ErrorAction SilentlyContinue
function Get-RdEvidence([string]$Text) {
    # the refusal itself when there is one, else the start of what came back
    $m = [regex]::Match($Text, 'Weiterleitung abgelehnt \(HTTP [^)]*\)')
    if ($m.Success) { return $m.Value }
    return $Text.Substring(0, [Math]::Min(70, $Text.Length))
}
$rdDl = @(301, 302, 303, 307, 308 | ForEach-Object { "$_ $(Get-RdEvidence "$($rdT."r$_")")" })
Assert ($rdPort -and @(301, 302, 303, 307, 308 | Where-Object { "$($rdT."r$_")" -notmatch '^refused:.*Weiterleitung abgelehnt \(HTTP (30[1-8]|3xx)\)' }).Count -eq 0) "deny: step 45's download refuses every redirect ($($rdDl -join ' | '))"
Assert ($rdT.zipsLeft -eq 0) "no zip is left behind after a refused redirect ($($rdT.zipsLeft))"
foreach ($st in 302, 307) {
    $run = $rd50["$st"]
    $miss = @($run.Lines | Where-Object { $_.id -eq 'js-mcp' -and $_.kind -eq 'miss' })
    $okLine = @($run.Lines | Where-Object { $_.text_key -eq 'engine.50.mcp_mit_schluessel' })
    $t50 = Test-ProtocolLines $run '50'
    $missText = if ($miss.Count) { "$($miss[0].text)" } else { '' }
    Assert ($run.Code -eq 1 -and $miss.Count -eq 1 -and $missText -match 'Weiterleitung abgelehnt' -and -not $okLine.Count -and $t50.Ok) "deny: step 50 -TestKey through a $st fails its key check on row js-mcp and names the redirect (exit $($run.Code), '$(Get-RdEvidence $missText)'); $($t50.Detail)"
}
$rdControl = @($rdSeen | Where-Object { "$($_.key)" -eq 'control' })
$rdCarried = @($rdSeen | Where-Object { "$($_.key)" -eq $rdKey -or "$($_.body)" -match 'initialize' })
Assert ($rdControl.Count -eq 1) "control: a request sent to the other host directly is recorded there with its header ($(@($rdSeen).Count) recorded)"
Assert (@($rdSeen).Count -eq 1 -and $rdCarried.Count -eq 0) "her key never reached the other host: $(@($rdSeen).Count) request(s) recorded there (the control), $($rdCarried.Count) with her key or step 50's body"

# ---------------------------------------------------------------- 1e. the library through -EngineLib (contracts.md section 2)
# A stand-in profile step of jules-setup dot-sources the engine's Common.ps1: with $JulesProfileBundleRoot its own
# clients\ and themes\ are found (permit); without it the engine's place is the root and neither is (deny).
$bRoot = Join-Path $sb 'profile-bundle'
New-Item -ItemType Directory -Force -Path (Join-Path $bRoot 'setup\steps'), (Join-Path $bRoot 'clients'), (Join-Path $bRoot 'themes\probe') | Out-Null
[IO.File]::WriteAllText((Join-Path $bRoot 'clients\probe.psd1'), "@{ ClientId = 'probe'; VaultParent = '%TEMP%'; VaultName = 'Probe.Life' }", (New-Object Text.ASCIIEncoding))
[IO.File]::WriteAllText((Join-Path $bRoot 'themes\probe\palette.json'), '{"name":"probe-palette"}', (New-Object Text.ASCIIEncoding))
$probeStep = @'
param([string]$EngineLib, [switch]$NoVar)
if (-not $NoVar) { $JulesProfileBundleRoot = Split-Path (Split-Path $PSScriptRoot -Parent) -Parent }
. (Join-Path $EngineLib 'Common.ps1')
$id = try { (Import-ClientProfile 'probe').ClientId } catch { 'NOTFOUND' }
$pal = try { (Get-Palette 'probe').name } catch { 'NOTFOUND' }
"root=$($script:BundleRoot)|client=$id|palette=$pal"
'@
[IO.File]::WriteAllText((Join-Path $bRoot 'setup\steps\30-Probe.ps1'), $probeStep, (New-Object Text.ASCIIEncoding))
$libDir = Join-Path $repo 'lib'
$elOn = "$(& $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $bRoot 'setup\steps\30-Probe.ps1') -EngineLib $libDir 2>&1 | Select-Object -Last 1)"
$elOff = "$(& $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $bRoot 'setup\steps\30-Probe.ps1') -EngineLib $libDir -NoVar 2>&1 | Select-Object -Last 1)"
Assert ($elOn -eq "root=$bRoot|client=probe|palette=probe-palette") "permit: a profile step on the engine's library finds its own client and palette ($elOn)"
Assert ($elOff -eq "root=$(Split-Path $repo -Parent)|client=NOTFOUND|palette=NOTFOUND") "deny: without its bundle root it finds neither ($elOff)"

# ---------------------------------------------------------------- 1f. real runs: every write is a change line
# Steps 45 and 50 run for real in the sandbox under -Report json (contracts.md section 1: a change line carries its
# undo, and none when she keeps the change), and then with -Uninstall. A stand-in jules-local that is already installed (a C# program answering
# "jules-local 9.9.9", compiled by Windows PowerShell's Add-Type, with its record and package files) lets step 45 reach
# its configuration file and glow without installing anything; a stand-in winget installs glow; step 50 writes .mcp.json,
# JS-MCP and jules-local into a vault of its own. claude is kept off PATH so nothing reads or writes the real Claude
# configuration. Machine scope refuses -RemoveSigning before it touches anything.
$rr = Join-Path $sb 'real'
$rrParent = Join-Path $rr 'home'; $rrVault = Join-Path $rrParent $testVault
$rrBin = Join-Path $rr 'jl-bin'; $rrVendor = Join-Path $rr 'vendor'; $rrWg = Join-Path $rr 'fake-winget'
New-Item -ItemType Directory -Force -Path (Join-Path $rrVault '.claude'), $rrBin, $rrVendor, $rrWg | Out-Null
[IO.File]::WriteAllText((Join-Path $rrVault '.claude\settings.json'), '{"permissions":{"allow":["Read","WebFetch"],"ask":[],"deny":[]}}', (New-Object Text.UTF8Encoding($false)))
$stubCs = 'public static class P { public static int Main(string[] a) { System.Console.WriteLine("jules-local 9.9.9"); return 0; } }'
& "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -Command { param($s, $o) Add-Type -TypeDefinition $s -OutputAssembly $o -OutputType ConsoleApplication } -args $stubCs, (Join-Path $rrBin 'jules.exe') | Out-Null
Copy-Item -LiteralPath (Join-Path $rrBin 'jules.exe') -Destination (Join-Path $rrBin 'jules-local-mcp.exe')
Assert ("$(& (Join-Path $rrBin 'jules.exe') --version)" -eq 'jules-local 9.9.9') 'control: the stand-in jules-local answers its version'
$whl = Join-Path $rrVendor 'jules_local-9.9.9-py3-none-any.whl'; $con = Join-Path $rrVendor 'constraints.txt'
[IO.File]::WriteAllText($whl, 'stand-in wheel'); [IO.File]::WriteAllText($con, 'x==1')
$commit = 'a' * 40
$man = [ordered]@{ package = 'jules-local'; version = '9.9.9'; commit = $commit; wheel = (Split-Path $whl -Leaf); wheelSha256 = (Get-Sha $whl); constraints = 'constraints.txt'; constraintsSha256 = (Get-Sha $con); python = '3.13' }
[IO.File]::WriteAllText((Join-Path $rrVendor 'manifest.json'), ($man | ConvertTo-Json), (New-Object Text.UTF8Encoding($false)))
$rrState = Join-Path $rr 'setup-state.json'
$st = [ordered]@{ version = 1; created = '2026-11-30'; julesLocal = [ordered]@{ version = '9.9.9'; commit = $commit; binDir = $rrBin; toolDir = (Join-Path $rr 'uv-tools'); installed = '2026-11-30' } }
[IO.File]::WriteAllText($rrState, ($st | ConvertTo-Json -Depth 5), (New-Object Text.UTF8Encoding($false)))
$rrClient = Join-Path $rr 'test.psd1'
[IO.File]::WriteAllText($rrClient, $clientText.Replace("VaultParent       = '$vaultParent'", "VaultParent       = '$rrParent'").Replace("JulesLocalBinDir  = '$jlBin'", "JulesLocalBinDir  = '$rrBin'").Replace("PlatformKeyEnv    = 'JULES_API_KEY'", "PlatformKeyEnv    = 'JULES_SANDBOX_NO_KEY'"), (New-Object Text.UTF8Encoding($true)))
Assert ((Import-PowerShellDataFile $rrClient).JulesLocalBinDir -eq $rrBin -and (Import-PowerShellDataFile $rrClient).VaultParent -eq $rrParent) 'control: the real-run client points into the sandbox'
[IO.File]::WriteAllText((Join-Path $rrWg 'winget.cmd'), "@echo %*>> `"$(Join-Path $rr 'winget-args.txt')`"`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
# The vault is a git repository (jules-setup's step 30 clones it): a stand-in git logs every call and reports .mcp.json
# as changed, so step 50 commits without the real git (no signing, no identity of his). A stand-in node.exe answers the
# Microsoft 365 sign-in ({"success": true}) and logs its arguments; the client for that run has both IDs, and a stand-in
# of the server installed from the committed lockfile, so nothing is fetched and nobody signs in.
New-Item -ItemType Directory -Force -Path (Join-Path $rrVault '.git') | Out-Null
$gitLog = Join-Path $rr 'git-args.txt'; $nodeLog = Join-Path $rr 'node-args.txt'
# With FAKE_GIT_CLEAN set it reports nothing changed. A stand-in uv answers step 45 -Uninstall, and a stand-in op answers
# step 50 -KeyItem with an item whose ids and value may appear in no line.
$uvLog = Join-Path $rr 'uv-args.txt'; $opJson = Join-Path $rr 'op-item.json'
[IO.File]::WriteAllText((Join-Path $rrWg 'uv.cmd'), "@echo %UV_TOOL_DIR% %*>> `"$uvLog`"`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
[IO.File]::WriteAllText($opJson, '{"id":"itemid0standin","vault":{"id":"vaultid0standin"},"fields":[{"id":"fieldid0standin","type":"CONCEALED","value":"dck_value0standin"}]}', (New-Object Text.ASCIIEncoding))
[IO.File]::WriteAllText((Join-Path $rrWg 'op.cmd'), "@type `"$opJson`"`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
[IO.File]::WriteAllText((Join-Path $rrWg 'git.cmd'), "@echo %*>> `"$gitLog`"`r`n@if defined FAKE_GIT_CLEAN exit /b 0`r`n@echo %* | findstr /c:`" status `" >nul && echo  M .mcp.json`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
$nodeCs = 'public static class N { public static int Main(string[] a) { System.IO.File.AppendAllText(@"' + $nodeLog + '", string.Join(" ", a) + "\n"); System.Console.WriteLine("{\"success\": true}"); return 0; } }'
& "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -Command { param($s, $o) Add-Type -TypeDefinition $s -OutputAssembly $o -OutputType ConsoleApplication } -args $nodeCs, (Join-Path $rrWg 'node.exe') | Out-Null
$rrMcp = Join-Path $rr 'mcp'; $m365Pkg = Join-Path $rrMcp 'ms365\node_modules\@softeria\ms-365-mcp-server'
New-Item -ItemType Directory -Force -Path (Join-Path $m365Pkg 'dist') | Out-Null
Copy-Item -LiteralPath (Join-Path $repo 'mcp\ms365\package-lock.json') -Destination (Join-Path $rrMcp 'ms365\package-lock.json')
$m365Ver = (Get-Content -Raw (Join-Path $repo 'mcp\ms365\package.json') | ConvertFrom-Json).dependencies.'@softeria/ms-365-mcp-server'
[IO.File]::WriteAllText((Join-Path $m365Pkg 'package.json'), "{`"version`": `"$m365Ver`"}", (New-Object Text.UTF8Encoding($false)))
[IO.File]::WriteAllText((Join-Path $m365Pkg 'dist\index.js'), '// stand-in', (New-Object Text.UTF8Encoding($false)))
$rrClientM = Join-Path $rr 'test-m365.psd1'
[IO.File]::WriteAllText($rrClientM, ([IO.File]::ReadAllText($rrClient)).Replace("M365ClientId      = ''", "M365ClientId      = '11111111-2222-3333-4444-555555555555'").Replace("M365TenantId      = ''", "M365TenantId      = '66666666-7777-8888-9999-000000000000'"), (New-Object Text.UTF8Encoding($true)))
Assert ((Import-PowerShellDataFile $rrClientM).M365TenantId -eq '66666666-7777-8888-9999-000000000000' -and "$(& (Join-Path $rrWg 'node.exe') x)" -match 'success') 'control: the Microsoft 365 client has both IDs, and the stand-in node answers'
Remove-Item -LiteralPath $nodeLog -ErrorAction SilentlyContinue
$rrCfg = Join-Path $rr 'jl-home\.config\jules\config.toml'
$writeVerb = '(geschrieben|angelegt|eingetragen|installiert|aktualisiert|angenommen|fragt jetzt)'
$keepWord = '(schon|nicht |bleibt|vorhanden|Pr.fung)'
$stateSaved = $env:JULES_SETUP_STATE; $pathSaved = $env:Path
$hideRR = @($pathAll | Where-Object { (Test-Path -LiteralPath (Join-Path $_ 'glow.exe')) -or (Test-Path -LiteralPath (Join-Path $_ 'claude.exe')) -or (Test-Path -LiteralPath (Join-Path $_ 'claude.cmd')) -or (Test-Path -LiteralPath (Join-Path $_ 'claude')) })   # the steps add the registry PATH back (Update-SessionPath), so the exclude list hides them
try {
    $env:JULES_SETUP_STATE = $rrState
    $env:JULES_SETUP_PATH_EXCLUDE = $hideRR -join ';'
    $env:Path = "$rrWg;$env:Path"
    # the real uv, op, git, node and winget must not answer these runs: every one resolves to its stand-in, or nothing runs
    $notOurs = @('uv', 'op', 'git', 'node', 'winget' | Where-Object { "$((Get-Command $_ -ErrorAction SilentlyContinue).Source)" -notlike "$rrWg\*" })
    if ($notOurs.Count) { throw "stand-ins not first on the PATH: $($notOurs -join ', ')" }
    $r45 = Invoke-EngineStep '45-Install-JulesLocal.ps1' @('-Client', $rrClient, '-Report', 'json', '-VendorDir', $rrVendor, '-BinDir', $rrBin, '-ConfigPath', $rrCfg, '-VaultParent', $rrParent)
    $w50 = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClient, '-Report', 'json', '-WhatIf', '-VaultParent', $rrParent)
    $r50 = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClient, '-Report', 'json', '-VaultParent', $rrParent)
    $w50m = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClientM, '-Report', 'json', '-WhatIf', '-M365Login', '-McpDir', $rrMcp, '-VaultParent', $rrParent)
    $r50m = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClientM, '-Report', 'json', '-M365Login', '-McpDir', $rrMcp, '-VaultParent', $rrParent)
    # step 00 for real, its record in the sandbox
    $r00 = Invoke-EngineStep '00-Preflight.ps1' @('-Client', $rrClient, '-Report', 'json', '-OutFile', (Join-Path $rr 'preflight.json'))
    # -WhatIf once everything is in place: the entries need no write, git still reports .mcp.json as changed, or does not
    $w50open = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClient, '-Report', 'json', '-WhatIf', '-VaultParent', $rrParent)
    $env:FAKE_GIT_CLEAN = '1'
    $w50clean = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClient, '-Report', 'json', '-WhatIf', '-VaultParent', $rrParent)
    # the key's item in 1Password, planned and for real
    $rrClientK = Join-Path $rr 'test-key.psd1'; Copy-Item -LiteralPath $rrClient -Destination $rrClientK
    $w50k = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClientK, '-Report', 'json', '-WhatIf', '-KeyItem', 'Testeintrag', '-VaultParent', $rrParent)
    $r50k = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClientK, '-Report', 'json', '-KeyItem', 'Testeintrag', '-VaultParent', $rrParent)
    Remove-Item Env:FAKE_GIT_CLEAN
    # two versions through -Channel, one after the other: the same package, the second zip with one file more
    $dlSrv = Join-Path $rr 'dl-srv'; $dlDest = Join-Path $rr 'dl'; New-Item -ItemType Directory -Force -Path $dlSrv | Out-Null
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    foreach ($z in 'a', 'b') {
        if ($z -eq 'b') { [IO.File]::WriteAllText((Join-Path $rrVendor 'note.txt'), 'second version') }
        [IO.Compression.ZipFile]::CreateFromDirectory($rrVendor, (Join-Path $dlSrv "$z.zip"))
    }
    $dlProc = Start-Process -FilePath $node.Source -ArgumentList @((Join-Path $chRoot 'stub.js'), $dlSrv) -RedirectStandardOutput (Join-Path $rr 'dl.out') -PassThru -WindowStyle Hidden
    $dlPort = $null; for ($i = 0; $i -lt 50 -and -not $dlPort; $i++) { Start-Sleep -Milliseconds 200; if ("$(Get-Content (Join-Path $rr 'dl.out') -ErrorAction SilentlyContinue)" -match 'listening (\d+)') { $dlPort = $Matches[1] } }
    $env:JL_TEST_KEY = 'test-key'; $env:JULES_SETUP_TEST_HTTP = '1'
    $chRuns = @(foreach ($z in 'a', 'b') { Invoke-EngineStep '45-Install-JulesLocal.ps1' @('-Client', $rrClient, '-Report', 'json', '-Channel', "http://127.0.0.1:$dlPort/$z.zip", '-KeyEnv', 'JL_TEST_KEY', '-DownloadDir', $dlDest, '-BinDir', $rrBin, '-ConfigPath', $rrCfg, '-VaultParent', $rrParent) })
    Stop-Process -Id $dlProc.Id -Force -ErrorAction SilentlyContinue
    Remove-Item Env:JL_TEST_KEY, Env:JULES_SETUP_TEST_HTTP
    $dlState = (Get-Content -Raw -LiteralPath $rrState | ConvertFrom-Json).julesLocalDownload
    $dlFolders = @(Get-ChildItem -LiteralPath $dlDest -Directory | ForEach-Object { $_.FullName })
    $written = @($rrCfg, (Join-Path $rrVault '.mcp.json') | Where-Object { Test-Path -LiteralPath $_ })   # before it all goes
    # everything back: step 50 with the Microsoft 365 parts (its server's folder recorded as installed by it), then step 45
    $stU = Get-Content -Raw -LiteralPath $rrState | ConvertFrom-Json
    $stU | Add-Member -NotePropertyName m365InstallDir -NotePropertyValue (Join-Path $rrMcp 'ms365') -Force
    [IO.File]::WriteAllText($rrState, ($stU | ConvertTo-Json -Depth 32), (New-Object Text.UTF8Encoding($false)))
    $u50 = Invoke-EngineStep '50-Set-McpConfig.ps1' @('-Client', $rrClientM, '-Report', 'json', '-Uninstall', '-McpDir', $rrMcp, '-VaultParent', $rrParent)
    $u45 = Invoke-EngineStep '45-Install-JulesLocal.ps1' @('-Client', $rrClient, '-Report', 'json', '-Uninstall', '-BinDir', $rrBin, '-VaultParent', $rrParent)
}
finally { $env:JULES_SETUP_STATE = $stateSaved; $env:Path = $pathSaved; Remove-Item Env:JULES_SETUP_PATH_EXCLUDE, Env:FAKE_GIT_CLEAN, Env:JL_TEST_KEY, Env:JULES_SETUP_TEST_HTTP -ErrorAction SilentlyContinue }
foreach ($x in @(@('45', $r45), @('50', $r50), @('50', $r50m))) {
    $t = Test-ProtocolLines $x[1] $x[0]
    $writes = @($x[1].Lines | Where-Object { "$($_.text)" -match $writeVerb -and "$($_.text)" -notmatch $keepWord })
    $notChange = @($writes | Where-Object { $_.kind -ne 'change' -or (-not $_.undo -and @($keptIds[$x[0]]) -notcontains $_.id) })
    Assert ($t.Ok -and $writes.Count -ge 1 -and $notChange.Count -eq 0) "step $($x[0]) for real: every write is a change line with its undo or kept ($($writes.Count) writes; $($t.Detail)$(if ($notChange.Count) { '; not a change: ' + (@($notChange | ForEach-Object { $_.text }) -join ' / ') }))"
}
$c45 = @($r45.Lines | Where-Object { $_.kind -eq 'change' })
Assert ($written -contains $rrCfg -and @($c45 | Where-Object { $_.id -eq 'jules-local-konfiguration' -and $_.undo -like '45-*-Uninstall' }).Count -eq 1 -and @($c45 | Where-Object { $_.id -eq 'glow' -and $_.undo }).Count -eq 1) "step 45 for real: its configuration file and glow are change lines ($(@($c45 | ForEach-Object { "$($_.id): $($_.text)" }) -join ' / '))"
$c50 = @($r50.Lines | Where-Object { $_.kind -eq 'change' })
Assert ($written -contains (Join-Path $rrVault '.mcp.json') -and @($c50 | Where-Object { $_.id -eq 'js-mcp' }).Count -eq 1 -and @($c50 | Where-Object { $_.id -eq 'jules-local' }).Count -eq 1 -and @($c50 | Where-Object { $_.id -eq 'jules-local-einstellungen' }).Count -eq 1 -and -not @($c50 | Where-Object { $keptIds['50'] -notcontains $_.id -and $_.undo -ne '50-Set-McpConfig.ps1 -Uninstall' }).Count) "step 50 for real: .mcp.json, its jules-local entry and settings.json are change lines, each undone by -Uninstall ($(@($c50 | ForEach-Object { "$($_.id): $($_.text)" }) -join ' / '))"
Assert ($r50.Out -notmatch 'claude mcp get') 'control: claude was kept out of the real run, so nothing read or wrote the real Claude configuration'
# Finding A of the #10 r2 review: the commit into her vault and the Microsoft 365 sign-in are kept change lines (no
# undo), each planned under -WhatIf on its row. The proof is what the stand-ins saw, not the words of the lines: every
# commit git was asked for has its change line, and so has the one sign-in node was asked for.
$commits = @(Get-Content -LiteralPath $gitLog -ErrorAction SilentlyContinue | Where-Object { $_ -match '(^| )commit( |$)' }).Count
$vgit = @(@($r50.Lines) + @($r50m.Lines) | Where-Object { $_.kind -eq 'change' -and $_.id -eq 'vault-git' })
Assert ($commits -ge 2 -and $vgit.Count -eq $commits -and -not @($vgit | Where-Object { $_.undo }).Count) "step 50 for real: each commit into her vault is a kept change line ($commits commits asked of git, $($vgit.Count) vault-git change lines, none with an undo)"
$logins = @(Get-Content -LiteralPath $nodeLog -ErrorAction SilentlyContinue | Where-Object { $_ -match '--login' }).Count
$signIn = @($r50m.Lines | Where-Object { $_.kind -eq 'change' -and $_.id -eq 'ms365-anmeldung' })
Assert ($logins -eq 1 -and $signIn.Count -eq 1 -and -not $signIn[0].undo -and @($r50m.Lines | Where-Object { $_.kind -eq 'change' -and $_.id -eq 'ms365' -and $_.undo -like '50-*-Uninstall' }).Count -eq 1) "step 50 -M365Login for real: the sign-in is a kept change line, the ms365 entry one with its undo ($logins sign-in asked of node; $(@($r50m.Lines | Where-Object { $_.kind -eq 'change' } | ForEach-Object { "$($_.id)" }) -join ', '))"
$p50 = @($w50.Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id }); $p50m = @($w50m.Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id })
Assert ($p50 -contains 'js-mcp' -and $p50 -contains 'vault-git' -and $p50m -contains 'ms365' -and $p50m -contains 'ms365-anmeldung' -and $p50m -contains 'vault-git') "step 50 -WhatIf plans the commit into a vault that is a git repository, and the sign-in ($($p50 -join ', ') | $($p50m -join ', '))"
Assert ($w50.Lines.Count -and $w50m.Lines.Count -and -not @(@($w50.Lines) + @($w50m.Lines) | Where-Object { $_.kind -eq 'change' }).Count) 'control: the -WhatIf runs report no change (a commit they asked for would also break the count of commits above)'
# Finding G of the #10 r3 review: what git already reports as changed goes with the real run's commit, so -WhatIf plans
# the commit then too, also when this run writes nothing itself. Control: git reports nothing, nothing is planned.
$plansOf = { param($run) @($run.Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id }) }
$pOpen = & $plansOf $w50open; $pClean = & $plansOf $w50clean
Assert ($w50open.Code -eq 0 -and "$pOpen" -eq 'vault-git') "step 50 -WhatIf, nothing to write, .mcp.json changed and not committed: the commit is planned ($($pOpen -join ', '))"
Assert ($w50clean.Code -eq 0 -and $w50clean.Lines.Count -and $pClean.Count -eq 0) "control: with nothing open in git, nothing is planned ($($pClean -join ', '))"
Assert (@(Get-Content -LiteralPath $gitLog | Where-Object { $_ -match ' status ' -and $_ -notmatch '^--no-optional-locks ' }).Count -eq 0) 'the status git is asked for takes no lock, so -WhatIf changes nothing in her vault'
# The #10 r1 review's finding 4: the reference holds the ids of her vault and item; it goes into the profile, never into a line
$idRx = 'op://|0standin'
Assert ([IO.File]::ReadAllText($rrClientK).Contains("PlatformKeyRef    = 'op://vaultid0standin/itemid0standin/fieldid0standin'")) 'control: step 50 -KeyItem wrote the reference it found into the client profile'
Assert (@($w50k.Lines | Where-Object { $_.kind -eq 'plan' -and $_.id -eq 'plattform-schluessel' }).Count -eq 1 -and @($r50k.Lines | Where-Object { $_.kind -eq 'change' -and $_.id -eq 'plattform-schluessel' -and -not $_.undo }).Count -eq 1 -and (Test-ProtocolLines $r50k '50').Ok -and $w50k.Out -notmatch $idRx -and $r50k.Out -notmatch $idRx) "step 50 -KeyItem names neither the reference nor an id nor the value, planned or for real ($(@($r50k.Lines | Where-Object { $_.id -eq 'plattform-schluessel' } | ForEach-Object { $_.text }) -join ' / '))"
# Finding H: step 00's record is a file she keeps, so a change without an undo
$t00 = Test-ProtocolLines $r00 '00'
Assert ((Test-Path -LiteralPath (Join-Path $rr 'preflight.json')) -and $t00.Ok -and @($r00.Lines | Where-Object { $_.id -eq 'bestandesaufnahme' -and $_.kind -eq 'change' -and $_.args.path -eq (Join-Path $rr 'preflight.json') }).Count -eq 1) "step 00 for real: its record is a kept change line ($($t00.Detail))"
# Finding J: the second download keeps the first on record, and -Uninstall removes both folders
$dlDetail = @($chRuns | ForEach-Object { "exit $($_.Code)" }) -join ', '
Assert ($chRuns.Count -eq 2 -and @($chRuns | Where-Object { -not (Test-ProtocolLines $_ '45').Ok }).Count -eq 0 -and $dlFolders.Count -eq 2 -and "$($dlState.path)" -ne "$(@($dlState.earlier)[0])" -and @(@($dlState.path) + @($dlState.earlier) | Where-Object { $dlFolders -contains $_ }).Count -eq 2) "step 45 -Channel twice: two folders, both on record ($dlDetail; $($dlFolders.Count) folders; path $(Split-Path "$($dlState.path)" -Leaf), earlier $(@($dlState.earlier | ForEach-Object { Split-Path $_ -Leaf }) -join ', '))"
Assert (@($dlFolders | Where-Object { Test-Path -LiteralPath $_ }).Count -eq 0 -and @($u45.Lines | Where-Object { "$($_.id)" -like 'jules-local-download*' -and $_.kind -eq 'change' } | ForEach-Object { $_.id } | Sort-Object -Unique).Count -eq 2) "step 45 -Uninstall removes both, each on its own row ($(@($u45.Lines | Where-Object { "$($_.id)" -like 'jules-local-download*' } | ForEach-Object { "$($_.kind) $($_.id)" }) -join ', '))"
# Finding H: what -Uninstall removes or restores is a change line without an undo. The proof is the disk and what the
# stand-ins were asked for; the state it leaves names nothing of these any more.
$ids50 = @('js-mcp', 'jules-local', 'jules-local-einstellungen', 'ms365', 'ms365-server', 'ms365-webfetch'); $ids45 = @('glow', 'jules-local', 'jules-local-konfiguration')
foreach ($x in @(@('50', $u50, $ids50), @('45', $u45, $ids45))) {
    $t = Test-ProtocolLines $x[1] $x[0]
    $got = @($x[1].Lines | Where-Object { $_.kind -eq 'change' } | ForEach-Object { $_.id })
    $want = $x[2]
    Assert ($x[1].Code -eq 0 -and $t.Ok -and @($want | Where-Object { $got -notcontains $_ }).Count -eq 0) "step $($x[0]) -Uninstall for real: each removal is a change line without an undo ($($got -join ', '); $($t.Detail))"
}
$settingsNow = Get-Content -Raw -LiteralPath (Join-Path $rrVault '.claude\settings.json') | ConvertFrom-Json
$gone = @((Join-Path $rrVault '.mcp.json'), $rrCfg, (Join-Path $rrMcp 'ms365') | Where-Object { Test-Path -LiteralPath $_ })
$uvAsked = @(Get-Content -LiteralPath $uvLog -ErrorAction SilentlyContinue | Where-Object { $_ -match ' tool ' }); $wgAsked = @(Get-Content -LiteralPath (Join-Path $rr 'winget-args.txt') | Where-Object { $_ -match '^uninstall ' })
Assert ($gone.Count -eq 0 -and "$($settingsNow.permissions.allow)" -eq 'Read WebFetch' -and -not $settingsNow.PSObject.Properties['enabledMcpjsonServers']) "control: the files are gone and settings.json is as it was (left: $($gone -join ', '))"
Assert ($uvAsked.Count -eq 1 -and $uvAsked[0] -match 'tool uninstall jules-local' -and $uvAsked[0].StartsWith((Join-Path $rr 'uv-tools')) -and $wgAsked.Count -eq 1 -and $wgAsked[0] -match 'charmbracelet\.glow') "control: uv and winget were asked to uninstall once each, uv in the sandbox ($($uvAsked -join ' / ') | $($wgAsked -join ' / '))"
# -WhatIf plans what the real run writes: the configuration file, and glow, with and without -Channel
# (glow is hidden, as in the real runs, so the glow plan is asserted on every machine, this one included)
try {
    $env:JULES_SETUP_PATH_EXCLUDE = $hideRR -join ';'
    $w45 = Invoke-EngineStep '45-Install-JulesLocal.ps1' @('-Client', $rrClient, '-Report', 'json', '-WhatIf', '-VendorDir', $rrVendor, '-BinDir', $rrBin, '-ConfigPath', (Join-Path $rr 'none\config.toml'), '-VaultParent', $rrParent)
    $wc45 = Invoke-EngineStep '45-Install-JulesLocal.ps1' @('-Client', $rrClient, '-Report', 'json', '-WhatIf', '-Channel', 'https://api.jules.solutions/api/downloads/jules-local', '-BinDir', $rrBin, '-ConfigPath', (Join-Path $rr 'none\config.toml'), '-VaultParent', $rrParent)
}
finally { Remove-Item Env:JULES_SETUP_PATH_EXCLUDE -ErrorAction SilentlyContinue }
foreach ($x in @(@('-WhatIf', $w45), @('-Channel -WhatIf', $wc45))) {
    $plans = @($x[1].Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id })
    Assert (@($x[1].Lines | Where-Object { $_.kind -eq 'plan' -and $_.id -eq 'jules-local-konfiguration' -and "$($_.text)" -like 'jules-local-Konfiguration schreiben*' }).Count -eq 1 -and $plans -contains 'glow') "step 45 $($x[0]): its configuration file and glow are planned ($($plans -join ', '))"
}
Assert (@($wc45.Lines | Where-Object { $_.kind -eq 'plan' -and $_.id -eq 'jules-local-download' }).Count -eq 1) "step 45 -Channel -WhatIf: the download folder is planned on its row ($(@($wc45.Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id }) -join ', '))"
# Finding C of the #10 r2 review: -Uninstall removes the folder -Channel unpacked into, and only one named as
# Save-JulesLocalFromChannel names it. Each run's state names a download and nothing else step 45 would undo.
$dlOk = Join-Path $rr 'download\jules-local-0123456789ab'; $dlOdd = Join-Path $rr 'download\not-ours'
New-Item -ItemType Directory -Force -Path $dlOk, $dlOdd | Out-Null
[IO.File]::WriteAllText((Join-Path $dlOk 'manifest.json'), '{}'); [IO.File]::WriteAllText((Join-Path $dlOdd 'keep.txt'), 'x')
$uRuns = @{}
foreach ($d in @(@('ours', $dlOk), @('odd', $dlOdd))) {
    $sf = Join-Path $rr "state-dl-$($d[0]).json"
    [IO.File]::WriteAllText($sf, ([ordered]@{ version = 1; created = '2026-12-02'; julesLocalDownload = [ordered]@{ path = $d[1] } } | ConvertTo-Json -Depth 4), (New-Object Text.UTF8Encoding($false)))
    try { $env:JULES_SETUP_STATE = $sf; $uRuns[$d[0]] = Invoke-EngineStep '45-Install-JulesLocal.ps1' @('-Client', $rrClient, '-Report', 'json', '-Uninstall', '-BinDir', $rrBin, '-VaultParent', $rrParent) }
    finally { $env:JULES_SETUP_STATE = $stateSaved }
}
Assert (-not (Test-Path -LiteralPath $dlOk) -and $uRuns['ours'].Code -eq 0 -and @($uRuns['ours'].Lines | Where-Object { $_.id -eq 'jules-local-download' -and $_.kind -eq 'change' -and -not $_.undo }).Count -eq 1 -and (Test-ProtocolLines $uRuns['ours'] '45').Ok) "step 45 -Uninstall: the download folder it unpacked is removed ($(@($uRuns['ours'].Lines | Where-Object { $_.id -eq 'jules-local-download' } | ForEach-Object { $_.text }) -join ' / '))"
Assert ((Test-Path -LiteralPath (Join-Path $dlOdd 'keep.txt')) -and @($uRuns['odd'].Lines | Where-Object { $_.id -eq 'jules-local-download' -and $_.kind -eq 'note' }).Count -eq 1) 'deny: a download path in the state that -Channel did not name stays'
# finding 1 of the #10 review: machine scope refuses -RemoveSigning and names no CurrentUser store; user scope does not refuse it
$rs = Invoke-EngineStep '10-Prepare-Windows.ps1' @('-Report', 'json', '-Scope', 'Machine', '-TargetUserSid', $me, '-TargetProfile', $env:USERPROFILE, '-Uninstall', '-RemoveSigning', '-WhatIf')
Assert ($rs.Code -eq 1 -and @($rs.Lines | Where-Object { $_.id -eq 'signatur' -and $_.kind -eq 'miss' }).Count -eq 1) "step 10 -Scope Machine -Uninstall -RemoveSigning: refused (exit $($rs.Code))"
# finding D of the r2 review: the refusal stops the step, so the certificate removal (its rows signatur*) never runs
Assert (-not @($rs.Lines | Where-Object { "$($_.id)" -like 'signatur*' -and $_.kind -ne 'miss' }).Count) "step 10 -Scope Machine -Uninstall -RemoveSigning: nothing of the certificate removal runs ($(@($rs.Lines | ForEach-Object { "$($_.kind) $($_.id)" }) -join ', '))"
# finding 11 of the r1 review: machine scope does the long paths alone (HKLM), none of her parts (the execution
# policy, winget's sources); Get-StatePath puts the machine record under %ProgramData%, hers under %LOCALAPPDATA%
$r10m = Invoke-EngineStep '10-Prepare-Windows.ps1' @('-Report', 'json', '-Scope', 'Machine', '-TargetUserSid', $me, '-TargetProfile', $env:USERPROFILE, '-WhatIf')
$r10u = $userRuns['10']
Assert (@($r10m.Lines | Where-Object { $_.id -eq 'langpfade' }).Count -ge 1 -and -not @($r10m.Lines | Where-Object { $_.id -in 'skriptrichtlinie', 'winget-quellen' }).Count -and @($r10u.Lines | Where-Object { $_.id -in 'skriptrichtlinie', 'winget-quellen' }).Count -ge 2) "step 10 -Scope Machine: the long paths only, none of her parts; user scope has them (machine: $(@($r10m.Lines | ForEach-Object { $_.id }) -join ', '))"
$sp = & $exe -NoProfile -ExecutionPolicy Bypass -Command {
    param($r, $sid, $prof)
    Remove-Item Env:JULES_SETUP_STATE -ErrorAction SilentlyContinue
    . (Join-Path $r 'lib\Common.ps1')
    $u = Get-StatePath
    Set-StepContext -Step 'x' -Scope Machine -TargetUserSid $sid -TargetProfile $prof
    [pscustomobject]@{ User = $u; Machine = (Get-StatePath) }
} -args $repo, $me, $env:USERPROFILE
Assert ($sp.Machine -like "$env:ProgramData\*" -and $sp.Machine -notlike "$env:LOCALAPPDATA*" -and $sp.User -like "$env:LOCALAPPDATA\*") "Get-StatePath: machine scope $($sp.Machine), user scope $($sp.User)"
$rsU = Invoke-EngineStep '10-Prepare-Windows.ps1' @('-Client', $client, '-Report', 'json', '-Uninstall', '-RemoveSigning', '-WhatIf')
Assert (-not @($rsU.Lines | Where-Object { $_.id -eq 'signatur' -and $_.kind -eq 'miss' }).Count -and (Test-ProtocolLines $rsU '10').Ok) "permit: in user scope -RemoveSigning is not refused (exit $($rsU.Code))"

# ---------------------------------------------------------------- 1g. the elevated phase finds no program through a user's folders
# The program starts machine-scope steps with JULES_ENGINE_MACHINE (internal/elevate). Then the PATH refresh leaves the
# user PATH from the registry out, and winget comes only from App Installer's all-users folder under
# %ProgramFiles%\WindowsApps, never from an alias in a folder the user can write. Read-only: no registry value changes.
$apps = Join-Path ([Environment]::GetFolderPath('ProgramFiles')) 'WindowsApps'
$commonPath = Join-Path $repo 'lib\Common.ps1'
$userOnly = @([Environment]::GetEnvironmentVariable('Path', 'User') -split ';' | Where-Object { $_ -and (([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';') -notcontains $_) } | ForEach-Object { $_.TrimEnd('\') })
$sysPath = Join-Path $env:SystemRoot 'System32'
$pathProbe = {
    param($c, $mode, $start)
    $env:Path = $start
    if ($mode -eq '1') { $env:JULES_ENGINE_MACHINE = '1' } else { Remove-Item Env:JULES_ENGINE_MACHINE -ErrorAction SilentlyContinue }
    . $c
    $env:Path
}
$pMachine = "$(& $exe -NoProfile -ExecutionPolicy Bypass -Command $pathProbe -args $commonPath, '1', $sysPath)"
$pUser = "$(& $exe -NoProfile -ExecutionPolicy Bypass -Command $pathProbe -args $commonPath, '0', $sysPath)"
$leak = @($userOnly | Where-Object { @($pMachine -split ';' | ForEach-Object { $_.TrimEnd('\') }) -contains $_ })
Assert ($userOnly.Count -ge 1 -and $leak.Count -eq 0) "elevated phase: no folder of the user PATH on the step's PATH ($($userOnly.Count) user-only folders, $($leak.Count) on it)"
Assert (@($userOnly | Where-Object { @($pUser -split ';' | ForEach-Object { $_.TrimEnd('\') }) -contains $_ }).Count -eq $userOnly.Count) 'control: in user scope the PATH refresh adds the user PATH'
$wgProbe = {
    param($c, $mode, $which, $fakeDir, $pathFirst)
    if ($mode -eq '1') { $env:JULES_ENGINE_MACHINE = '1' } else { Remove-Item Env:JULES_ENGINE_MACHINE -ErrorAction SilentlyContinue }
    if ($pathFirst) { $env:Path = "$pathFirst;$env:Path" }
    . $c
    $q = switch ($which) {
        'store' { { Get-AppxPackage -Name 'Microsoft.DesktopAppInstaller' } }
        'fake' { [scriptblock]::Create("[pscustomobject]@{ InstallLocation = '$fakeDir'; Version = '99.0' }") }
        default { $null }
    }
    $w = if ($q) { Get-WingetCommand -AppxQuery $q } else { Get-WingetCommand }
    "$(if ($w) { $w.Source })"
}
$fakeApp = Join-Path $sb 'fake-appinstaller'; New-Item -ItemType Directory -Force $fakeApp | Out-Null
[IO.File]::WriteAllText((Join-Path $fakeApp 'winget.exe'), 'stand-in')
$wgExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'   # machine-scope steps run in this one
$wStore = "$(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $wgProbe -args $commonPath, '1', 'store', '')"
$wFake = "$(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $wgProbe -args $commonPath, '1', 'fake', $fakeApp)"
$wUser = "$(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $wgProbe -args $commonPath, '0', 'store', '')"
Assert ($wStore -like "$apps\*\winget.exe") "elevated phase: winget is App Installer's own, under %ProgramFiles%\WindowsApps ($wStore)"
Assert ($wFake -eq '') "deny: a winget.exe in a folder outside %ProgramFiles%\WindowsApps is never taken ('$wFake')"
Assert ($wUser -and $wUser -notlike "$apps\*") "control: in user scope winget is the one on PATH ($wUser)"
# a winget planted first on the PATH: ignored in the elevated phase; control: found in user scope, so the plant is visible
$plantedWg = Join-Path $fakeApp 'winget.exe'
$wPlant = "$(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $wgProbe -args $commonPath, '1', 'store', '', $fakeApp)"
$wPlantU = "$(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $wgProbe -args $commonPath, '0', 'store', '', $fakeApp)"
Assert ($wPlant -like "$apps\*\winget.exe" -and $wPlant -ne $plantedWg) "elevated phase: a winget planted first on the PATH is ignored ($wPlant)"
Assert ($wPlantU -eq $plantedWg) "control: in user scope the planted winget is found ($wPlantU)"
# a planted JULES_SETUP_STATE: ignored in the elevated phase (the record stays under %ProgramData%); control: honoured for tests
$stProbe = {
    param($c, $mode, $planted, $sid, $prof)
    if ($mode -eq '1') { $env:JULES_ENGINE_MACHINE = '1' } else { Remove-Item Env:JULES_ENGINE_MACHINE -ErrorAction SilentlyContinue }
    $env:JULES_SETUP_STATE = $planted
    . $c
    Set-StepContext -Step '99' -Scope 'Machine' -TargetUserSid $sid -TargetProfile $prof | Out-Null
    'STATE=' + (Get-StatePath)
}
$plantedState = Join-Path $sb 'planted-state.json'
$stM = @(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $stProbe -args $commonPath, '1', $plantedState, $me, $env:USERPROFILE | Where-Object { "$_" -like 'STATE=*' }) -join ''
$stT = @(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $stProbe -args $commonPath, '0', $plantedState, $me, $env:USERPROFILE | Where-Object { "$_" -like 'STATE=*' }) -join ''
$machineState = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'Jules Solutions\engine\setup-state-machine.json'
Assert ($stM -eq "STATE=$machineState") "elevated phase: a planted JULES_SETUP_STATE is ignored ($stM)"
Assert ($stT -eq "STATE=$plantedState") "control: outside the elevated phase JULES_SETUP_STATE is honoured for tests ($stT)"
# the machine PATH (review of #13, finding 7): in the elevated phase only folders no standard user can write. A folder
# this account owns and writes, with a stand-in node.exe, and a missing folder are left out; System32 stays. Read-only:
# the probe sets the PATH of its own process, the machine PATH is only read.
$plantDir = Join-Path $sb 'machine-path-plant'; New-Item -ItemType Directory -Force $plantDir | Out-Null
[IO.File]::WriteAllText((Join-Path $plantDir 'node.exe'), 'stand-in')
$missingDir = Join-Path $sb 'machine-path-missing'
$mpProbe = {
    param($c, $mode, $start)
    $env:Path = $start
    if ($mode -eq '1') { $env:JULES_ENGINE_MACHINE = '1' } else { Remove-Item Env:JULES_ENGINE_MACHINE -ErrorAction SilentlyContinue }
    . $c
    'PATH=' + $env:Path
    foreach ($d in @("$([Environment]::GetEnvironmentVariable('Path', 'Machine'))" -split ';' | ForEach-Object { $_.Trim() } | Where-Object { $_ })) {
        'MACHINE=' + $(if (Test-AdminOnlyFolder ([Environment]::ExpandEnvironmentVariables($d))) { 'ok' } else { 'drop' }) + '|' + $d
    }
    'ROOT=' + (Test-AdminOnlyFolder ($env:SystemDrive + '\'))
}
$mpStart = "$sysPath;$plantDir;$missingDir"
$mpM = @(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $mpProbe -args $commonPath, '1', $mpStart)
$mpU = @(& $wgExe -NoProfile -ExecutionPolicy Bypass -Command $mpProbe -args $commonPath, '0', $mpStart)
$mp7 = @(& $exe -NoProfile -ExecutionPolicy Bypass -Command $mpProbe -args $commonPath, '1', $mpStart)
$pathOf = { param($out) @((@($out | Where-Object { "$_" -like 'PATH=*' }) -join '').Substring(5) -split ';' | ForEach-Object { $_.TrimEnd('\') }) }
$partsM = & $pathOf $mpM; $partsU = & $pathOf $mpU; $parts7 = & $pathOf $mp7
Assert ($partsM -notcontains $plantDir -and $partsM -notcontains $missingDir -and $partsM -contains $sysPath) "elevated phase: a PATH folder this account writes, and a missing one, are left out; System32 stays ($($partsM.Count) folders)"
Assert ($parts7 -notcontains $plantDir -and $parts7 -contains $sysPath) "elevated phase, edition $($Edition): the same PATH filter ($($parts7.Count) folders)"
Assert ($partsU -contains $plantDir) 'control: in user scope the same folder stays on the PATH'
Assert (@($mpM | Where-Object { "$_" -eq 'ROOT=False' }).Count -eq 1) "deny: the drive's root, owned by an administrator account but open to every signed-in user's new folders, is not admin-only"
$mpRows = @($mpM | Where-Object { "$_" -like 'MACHINE=*' } | ForEach-Object { $v, $d = "$_".Substring(8).Split('|', 2); [pscustomobject]@{ Ok = ($v -eq 'ok'); Dir = $d.TrimEnd('\') } })
$mpWrong = @($mpRows | Where-Object { $_.Ok -ne ($partsM -contains $_.Dir) })
$mpDropped = @($mpRows | Where-Object { -not $_.Ok } | ForEach-Object { $_.Dir })
Assert ($mpRows.Count -ge 1 -and @($mpRows | Where-Object Ok).Count -ge 1 -and $mpWrong.Count -eq 0) "elevated phase: each of $($mpRows.Count) machine PATH folders is on the step's PATH exactly when it is admin-only; $($mpDropped.Count) left out$(if ($mpDropped.Count) { ': ' + ($mpDropped -join ', ') }); $($mpWrong.Count) misplaced$(if ($mpWrong.Count) { ': ' + (($mpWrong | ForEach-Object { $_.Dir }) -join ', ') })"

# ---------------------------------------------------------------- 5. every row has its id
# contracts.md section 1: id is required on change, check and plan lines, and the window drops a line without one
# (internal/gui/progress.go). Over every step run above, user and machine scope, -WhatIf, real and -Uninstall.
$noId = @($allRuns | ForEach-Object { $run = $_; $run.Lines | Where-Object { $_.kind -in 'change', 'check', 'plan' -and -not "$($_.id)" } | ForEach-Object { "$($run.Name.Split(' ')[0]): $($_.kind) $("$($_.text)".Substring(0, [Math]::Min(60, "$($_.text)".Length)))" } })
$rowLines = @($allRuns | ForEach-Object { $_.Lines | Where-Object { $_.kind -in 'change', 'check', 'plan' } }).Count
Assert ($allRuns.Count -ge 20 -and $rowLines -ge 100 -and $noId.Count -eq 0) "every change, check and plan line names its row: $($allRuns.Count) runs, $rowLines such lines, $($noId.Count) without an id$(if ($noId.Count) { ': ' + (($noId | Select-Object -First 5) -join ' / ') })"

# ---------------------------------------------------------------- 6. the real machine is untouched
$after = Get-Snapshot
foreach ($k in $before.Keys) { Assert ("$($before[$k])" -eq "$($after[$k])") "real machine unchanged: $k" }
Write-Host "`n$($script:fails) assertion(s) failed, edition $Edition" -ForegroundColor $(if ($script:fails) { 'Red' } else { 'White' })
Remove-Item Env:JULES_SETUP_STATE -ErrorAction SilentlyContinue
if ($script:fails) { exit 1 } else { exit 0 }
