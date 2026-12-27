# Test-JulesLocalHolders.ps1 - step 45 never calls `uv tool install` while the installed jules-local runs (task
# 01A2405EBCC3): uv deletes the tool's environment first, so a running program leaves the installed version broken.
# Runs steps\45-Install-JulesLocal.ps1 for real in a folder of its own: a stand-in uv logs every call and "installs" by
# copying a program that answers the new version; the holders are real running programs. Nothing outside -Root changes.
# The same for -Uninstall: step 45 does not call `uv tool uninstall` while one runs, and step 20 keeps uv until jules-local
# is gone, so that the same two steps take both once that program has ended. After a removal that stopped half way the step
# takes the start files uv no longer knows, and jules-local counts as removed only when nothing of it is on the disk. What
# could not be looked at counts as left.
# CI runs it on windows-latest in both editions:
#   powershell -NoProfile -ExecutionPolicy Bypass -File engine\windows\tools\Test-JulesLocalHolders.ps1
#   pwsh       -NoProfile -File engine\windows\tools\Test-JulesLocalHolders.ps1
# Exit 0: every assertion held. Exit 1: the ASSERT FAIL lines say which did not.

param([string]$Root = (Join-Path ([IO.Path]::GetTempPath()) ('jl-holders-' + [Guid]::NewGuid().ToString('N').Substring(0, 8))))
$ErrorActionPreference = 'Stop'
$engine = Split-Path $PSScriptRoot -Parent
$exe = (Get-Process -Id $PID).Path
$script:fails = 0
function Assert([bool]$Cond, [string]$Text) { if ($Cond) { Write-Host "ASSERT OK    $Text" } else { $script:fails++; Write-Host "ASSERT FAIL  $Text" -ForegroundColor Red } }
function Write-Text([string]$Path, [string]$Text, [bool]$Bom = $false) { [IO.File]::WriteAllText($Path, $Text, (New-Object Text.UTF8Encoding($Bom))) }
function Get-Sha([string]$Path) { $h = [Security.Cryptography.SHA256]::Create(); try { (([BitConverter]::ToString($h.ComputeHash([IO.File]::ReadAllBytes($Path)))) -replace "-", "").ToLower() } finally { $h.Dispose() } }

New-Item -ItemType Directory -Force -Path $Root | Out-Null
$Root = (Get-Item -LiteralPath $Root).FullName
$bin = Join-Path $Root 'bin'; $tools = Join-Path $Root 'tools'; $envDir = Join-Path $tools 'jules-local\Scripts'
$old = Join-Path $Root 'old'; $new = Join-Path $Root 'new'; $vendor = Join-Path $Root 'vendor'; $fake = Join-Path $Root 'fake'; $home2 = Join-Path $Root 'home'
New-Item -ItemType Directory -Force -Path $bin, $envDir, $old, $new, $vendor, $fake, (Join-Path $home2 'Test.Life') | Out-Null

$holder = $null
try {
# the stand-in programs: they answer their version, and "hold" keeps them running
foreach ($v in @(@($old, '1.0.0'), @($new, '9.9.9'))) {
    $cs = 'public static class P { public static int Main(string[] a) { if (a.Length > 0 && a[0] == "hold") { System.Threading.Thread.Sleep(300000); return 0; } System.Console.WriteLine("jules-local ' + $v[1] + '"); return 0; } }'
    & "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -Command { param($s, $o) Add-Type -TypeDefinition $s -OutputAssembly $o -OutputType ConsoleApplication } -args $cs, (Join-Path $v[0] 'jules.exe') | Out-Null
    Copy-Item -LiteralPath (Join-Path $v[0] 'jules.exe') -Destination (Join-Path $v[0] 'jules-local-mcp.exe')
}
$uvLog = Join-Path $Root 'uv.txt'
[IO.File]::WriteAllText((Join-Path $fake 'uv.cmd'), "@echo off`r`necho %*>>`"$uvLog`"`r`nif `"%2`"==`"dir`" if exist `"$fake\nodir`" exit /b 2`r`nif `"%2`"==`"dir`" echo $tools`r`nif `"%2`"==`"install`" copy /y `"$new\*.exe`" `"$bin`" >nul`r`nif not `"%2`"==`"uninstall`" exit /b 0`r`nif exist `"$fake\half`" (rmdir /s /q `"$tools\jules-local`" & echo Removed dangling environment for jules-local& exit /b 0)`r`nif exist `"$fake\unknown`" (echo error: jules-local is not installed& exit /b 2)`r`nrmdir /s /q `"$tools\jules-local`"`r`ndel /q `"$bin\*.exe`"`r`nexit /b 0`r`n", (New-Object Text.ASCIIEncoding))
$wingetLog = Join-Path $Root 'winget.txt'
[IO.File]::WriteAllText((Join-Path $fake 'winget.cmd'), "@echo %*>>`"$wingetLog`"`r`n@exit /b 0`r`n", (New-Object Text.ASCIIEncoding))
$whl = Join-Path $vendor 'jules_local-9.9.9-py3-none-any.whl'; $con = Join-Path $vendor 'constraints.txt'
Write-Text $whl 'stand-in wheel'; Write-Text $con 'x==1'
Write-Text (Join-Path $vendor 'manifest.json') ([ordered]@{ package = 'jules-local'; version = '9.9.9'; commit = ('b' * 40); wheel = (Split-Path $whl -Leaf); wheelSha256 = (Get-Sha $whl); constraints = 'constraints.txt'; constraintsSha256 = (Get-Sha $con); python = '3.12' } | ConvertTo-Json)
$client = Join-Path $Root 'test.psd1'
Write-Text $client @"
@{
    ClientId = 'test'; PersonName = 'Test Person'; FirstName = 'Test'; VaultName = 'Test.Life'; VaultParent = '$home2'; LauncherName = 'js'
    PlatformMcpUrl = 'https://mcp.jules.solutions/mcp/'; PlatformHealthUrl = 'https://mcp.jules.solutions/health'; PlatformApiUrl = 'https://mcp.jules.solutions'
    PlatformKeyEnv = 'JULES_API_KEY'; PlatformKeyRef = ''; JulesLocalBinDir = '$bin'; JulesLocalAgentName = 'test'; M365ClientId = ''; M365TenantId = ''
    SupportKeyFile = 'keys\jules-support.pub'; SupportKeyLabel = 'jules-solutions-support'; ExtraPackages = @()
}
"@ $true

function Reset-Install { New-Item -ItemType Directory -Force -Path $bin, $envDir | Out-Null; Copy-Item -Path (Join-Path $old '*.exe') -Destination $bin -Force; Copy-Item -LiteralPath (Join-Path $old 'jules.exe') -Destination (Join-Path $envDir 'python.exe') -Force }
function Invoke-Step45 {
    Remove-Item -LiteralPath $uvLog, (Join-Path $Root 'state.json') -Force -ErrorAction SilentlyContinue
    $saved = @{ Path = $env:Path; State = $env:JULES_SETUP_STATE; Exclude = $env:JULES_SETUP_PATH_EXCLUDE }; $ErrorActionPreference = 'Continue'
    try {
        $env:Path = "$fake;$env:Path"; $env:JULES_SETUP_STATE = Join-Path $Root 'state.json'
        # glow is hidden, as on a new PC, so every machine takes the step's same path
        $env:JULES_SETUP_PATH_EXCLUDE = @($env:Path -split ';' | Where-Object { $_ -and (Test-Path -LiteralPath (Join-Path $_ 'glow.exe')) }) -join ';'
        $o = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $engine 'steps\45-Install-JulesLocal.ps1') -Client $client -Report json -VendorDir $vendor -BinDir $bin -ToolDir $tools -ConfigPath (Join-Path $Root 'config.toml') -VaultParent $home2 2>&1 | Out-String
        $code = $LASTEXITCODE
    }
    finally { $env:Path = $saved.Path; $env:JULES_SETUP_STATE = $saved.State; $env:JULES_SETUP_PATH_EXCLUDE = $saved.Exclude }
    # the record of this install only: a PC without glow gets it from this step too, and the state file says so
    $sf = Join-Path $Root 'state.json'; $recorded = $false
    if (Test-Path -LiteralPath $sf) { $recorded = [bool]([IO.File]::ReadAllText($sf) | ConvertFrom-Json).PSObject.Properties['julesLocal'] }
    $calls = @(); if (Test-Path -LiteralPath $uvLog) { $calls = @([IO.File]::ReadAllLines($uvLog)) }
    $lines = @($o -split "`r?`n" | Where-Object { $_ -like '##JS *' } | ForEach-Object { $_.Substring(5) | ConvertFrom-Json })
    [pscustomobject]@{ Code = $code; Out = $o; Installs = @($calls | Where-Object { $_ -like 'tool install*' }).Count; Calls = $calls; Miss = @($lines | Where-Object { $_.kind -eq 'miss' -and $_.id -eq 'jules-local' }); Installed = @($lines | Where-Object { $_.kind -eq 'change' -and $_.id -eq 'jules-local' }).Count; Version = "$(& (Join-Path $bin 'jules.exe') --version)"; Recorded = $recorded }
}
    # deny: each program uv would have to delete or replace, running
    foreach ($h in @((Join-Path $bin 'jules-local-mcp.exe'), (Join-Path $envDir 'python.exe'))) {
        Reset-Install
        $holder = Start-Process -FilePath $h -ArgumentList 'hold' -PassThru -WindowStyle Hidden
        Start-Sleep -Milliseconds 500
        $name = Split-Path $h -Leaf
        Assert (-not $holder.HasExited) "control: $name runs"
        $r = Invoke-Step45
        Assert ($r.Installs -eq 0 -and $r.Code -eq 1 -and $r.Version -eq 'jules-local 1.0.0') "deny: with $name running uv installs nothing, the step fails and the installed version still answers (installs $($r.Installs), exit $($r.Code), $($r.Version))"
        $t = "$($r.Miss | Select-Object -First 1 -ExpandProperty text -ErrorAction SilentlyContinue)"
        Assert ($r.Miss.Count -eq 1 -and $t -like "*$name (PID $($holder.Id))*" -and $t -like '*Claude Code schliessen*nochmals*') "deny: the report names $name, its process and the way out ($t)"
        Assert ($r.Out -match '"engine\.45\.laeuft_noch"') 'deny: the window gets its text'
        Assert (-not $r.Recorded) 'deny: the state file records no install of jules-local'
        Stop-Process -Id $holder.Id -Force; $holder.WaitForExit(); $holder = $null
        Start-Sleep -Milliseconds 500
        # permit: the same install once that program ended
        $r = Invoke-Step45
        Assert ($r.Installs -eq 1 -and $r.Installed -eq 1 -and $r.Miss.Count -eq 0 -and $r.Recorded -and $r.Version -eq 'jules-local 9.9.9') "permit: with $name ended the same step installs (installs $($r.Installs), $($r.Version))"
    }
    # -Uninstall, steps 45 and 20 as the undo runs them: with a program of jules-local running, and again once it ended
    function Invoke-Undo([string]$Script, [string[]]$More = @()) {
        Remove-Item -LiteralPath $uvLog, $wingetLog -Force -ErrorAction SilentlyContinue
        $saved = @{ Path = $env:Path; State = $env:JULES_SETUP_STATE }; $ErrorActionPreference = 'Continue'
        try {
            $env:Path = "$fake;$env:Path"; $env:JULES_SETUP_STATE = $stateFile
            $o = & $exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $engine "steps\$Script") -Client $client -Report json -Uninstall @More 2>&1 | Out-String
            $code = $LASTEXITCODE
        }
        finally { $env:Path = $saved.Path; $env:JULES_SETUP_STATE = $saved.State }
        $log = { param($p) if (Test-Path -LiteralPath $p) { [IO.File]::ReadAllLines($p) } }
        $s = [IO.File]::ReadAllText($stateFile) | ConvertFrom-Json
        [pscustomobject]@{ Code = $code; Out = $o; Uv = @(& $log $uvLog | Where-Object { $_ -like 'tool uninstall*' }).Count; Winget = @(& $log $wingetLog | Where-Object { $_ -match '^uninstall' }) -join '; '
            Lines = @($o -split "`r?`n" | Where-Object { $_ -like '##JS *' } | ForEach-Object { $_.Substring(5) | ConvertFrom-Json }); Recorded = [bool]$s.julesLocal; Programs = @($s.toolchainInstalled | Where-Object { $_ }) -join ', ' }
    }
    $stateFile = Join-Path $Root 'undo-state.json'
    function Write-UndoState {
        Write-Text $stateFile ([ordered]@{ version = 1; julesLocal = [ordered]@{ version = '1.0.0'; commit = ('a' * 40); binDir = $bin; toolDir = $tools; installed = '2026-12-01' }; toolchainInstalled = @('astral-sh.uv', 'GitHub.cli') } | ConvertTo-Json -Depth 5)
    }
    $places = @('-VendorDir', $vendor, '-BinDir', $bin, '-ToolDir', $tools, '-ConfigPath', (Join-Path $Root 'config.toml'), '-VaultParent', $home2)
    foreach ($h in @((Join-Path $bin 'jules-local-mcp.exe'), (Join-Path $envDir 'python.exe'))) {
        Reset-Install; $name = Split-Path $h -Leaf
        Write-UndoState
        $holder = Start-Process -FilePath $h -ArgumentList 'hold' -PassThru -WindowStyle Hidden
        Start-Sleep -Milliseconds 500
        Assert (-not $holder.HasExited) "undo, control: $name runs"
        $r = Invoke-Undo '45-Install-JulesLocal.ps1' (@('-WhatIf') + $places)
        Assert ($r.Code -eq 0 -and $r.Uv -eq 0 -and @($r.Lines | Where-Object { $_.kind -eq 'plan' -and $_.id -eq 'jules-local' }).Count -eq 1) "undo, permit: the list names jules-local while $name runs (exit $($r.Code))"
        $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places; $miss = @($r.Lines | Where-Object { $_.kind -eq 'miss' })
        Assert ($r.Code -eq 1 -and $r.Uv -eq 0 -and $r.Recorded -and "$(& (Join-Path $bin 'jules.exe') --version)" -eq 'jules-local 1.0.0') "undo, deny: with $name running uv removes nothing, the installed version still answers (exit $($r.Code), uninstalls $($r.Uv), recorded $($r.Recorded))"
        Assert ($miss.Count -eq 1 -and $miss[0].id -eq 'jules-local' -and $miss[0].text_key -eq 'engine.45.laeuft_noch' -and $miss[0].text -like "*$name (PID $($holder.Id))*") "undo, deny: the line names $name and its process, and the window has its text ($($miss.Count): $($miss | ForEach-Object { $_.text }))"
        $r = Invoke-Undo '20-Install-Toolchain.ps1' @('-WhatIf')
        $rows = @($r.Lines | Where-Object { $_.kind -eq 'plan' } | ForEach-Object { $_.id }) -join ', '
        Assert ($r.Code -eq 0 -and $rows -eq 'gh, uv' -and -not $r.Winget) "undo, permit: the list names both programs as the window knows them, uv too, which a good run takes away (exit $($r.Code), $rows)"
        $r = Invoke-Undo '20-Install-Toolchain.ps1'
        Assert ($r.Code -eq 0 -and $r.Winget -notmatch 'astral-sh\.uv' -and $r.Winget -match 'GitHub\.cli' -and $r.Programs -eq 'astral-sh.uv') "undo, deny: uv stays while jules-local is there, another program goes (exit $($r.Code), winget: $($r.Winget), recorded: $($r.Programs))"
        Stop-Process -Id $holder.Id -Force; $holder.WaitForExit(); $holder = $null
        Start-Sleep -Milliseconds 500
        $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places
        Assert ($r.Code -eq 0 -and $r.Uv -eq 1 -and -not $r.Recorded) "undo, permit: with $name ended the same step takes jules-local away (exit $($r.Code), uninstalls $($r.Uv), recorded $($r.Recorded))"
        $r = Invoke-Undo '20-Install-Toolchain.ps1'
        Assert ($r.Code -eq 0 -and $r.Winget -match 'astral-sh\.uv' -and -not $r.Programs) "undo, permit: and then uv goes (exit $($r.Code), winget: $($r.Winget), recorded: $($r.Programs))"
    }
    # without uv jules-local cannot go: the line is jules-local's, because that is what is left
    Reset-Install; Write-UndoState
    $all = @($env:Path, [Environment]::GetEnvironmentVariable('Path', 'Machine'), [Environment]::GetEnvironmentVariable('Path', 'User')) -join ';'
    $hide = @($all -split ';' | Where-Object { $_.Trim() } | Where-Object { $d = $_.Trim(); @('exe', 'cmd', 'ps1' | Where-Object { Test-Path -LiteralPath (Join-Path $d "uv.$_") }).Count })
    $saved = $env:JULES_SETUP_PATH_EXCLUDE; Rename-Item -LiteralPath (Join-Path $fake 'uv.cmd') 'uv.off'
    try { $env:JULES_SETUP_PATH_EXCLUDE = $hide -join ';'; $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places }
    finally { $env:JULES_SETUP_PATH_EXCLUDE = $saved; Rename-Item -LiteralPath (Join-Path $fake 'uv.off') 'uv.cmd' }
    $miss = @($r.Lines | Where-Object { $_.kind -eq 'miss' })
    Assert ($r.Code -eq 1 -and $r.Recorded -and $miss.Count -eq 1 -and $miss[0].id -eq 'jules-local' -and $miss[0].text -like 'uv nicht installiert*') "undo, deny: without uv jules-local is what is left, and the line says so (exit $($r.Code), $($miss | ForEach-Object { "$($_.id): $($_.text)" }))"
    # the disk decides whether jules-local is gone, not uv's answer. A start file as uv makes it names the Python it starts.
    # Beside it lie three that stay: a program of somebody else's; a start file of a jules-local that works in another place;
    # and a program that carries the words, as an installer with this script inside may, but no whole path
    $start = Join-Path $bin 'jules-local-mcp.exe'; $others = @('other.exe', 'elsewhere.exe', 'words.exe' | ForEach-Object { Join-Path $bin $_ })
    $else = Join-Path $Root 'else\jules-local\Scripts\python.exe'; New-Item -ItemType Directory -Force -Path (Split-Path $else) | Out-Null; Copy-Item -LiteralPath (Join-Path $old 'jules.exe') -Destination $else
    function Set-Start([string]$Python = "$tools\jules-local\Scripts\python.exe", [string]$File = $start) { Write-Text $File "MZ start file `0$Python`0" }
    Reset-Install; Write-UndoState; Set-Start; Remove-Item -LiteralPath (Join-Path $bin 'jules.exe')
    Copy-Item -LiteralPath (Join-Path $old 'jules.exe') -Destination $others[0]; Set-Start $else $others[1]; Write-Text $others[2] "MZ IndexOf('\jules-local\Scripts\python.exe')"
    [IO.File]::WriteAllText((Join-Path $fake 'half'), '')
    $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places
    Assert ($r.Code -eq 0 -and $r.Uv -eq 1 -and -not $r.Recorded -and -not (Test-Path -LiteralPath $start) -and @($others | Where-Object { Test-Path -LiteralPath $_ }).Count -eq 3) "undo, permit: after a removal that stopped half way the start file goes too, and what is not left over stays (exit $($r.Code), recorded $($r.Recorded), left: $(@(Get-ChildItem -LiteralPath $bin -File -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join ', '))"
    Reset-Install; Write-UndoState; Set-Start; $reader = [IO.File]::Open($start, 'Open', 'Read', 'ReadWrite')   # as a virus scanner may have it: nobody runs it, and nobody can delete it
    try { $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places } finally { $reader.Close() }
    $miss = @($r.Lines | Where-Object { $_.kind -eq 'miss' })
    Assert ($r.Code -eq 1 -and $r.Recorded -and $miss.Count -eq 1 -and $miss[0].id -eq 'jules-local' -and $miss[0].text -like "*geblieben: *jules-local-mcp.exe") "undo, deny: a start file that cannot go counts as left, and the record stays (exit $($r.Code), $($miss | ForEach-Object { $_.text }))"
    Rename-Item -LiteralPath (Join-Path $fake 'half') 'unknown'; Reset-Install; Write-UndoState; Set-Start
    $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places; $miss = @($r.Lines | Where-Object { $_.kind -eq 'miss' })
    Assert ($r.Code -eq 1 -and $r.Recorded -and $miss.Count -eq 1 -and $miss[0].text -like "*geblieben: *tools\jules-local" -and (Test-Path -LiteralPath $start)) "undo, deny: ""not installed"" with the environment still there is no removal (exit $($r.Code), $($miss | ForEach-Object { $_.text }))"
    Remove-Item -LiteralPath (Split-Path $envDir) -Recurse -Force
    $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places
    Assert ($r.Code -eq 0 -and -not $r.Recorded -and -not (Test-Path -LiteralPath $start)) "undo, permit: ""not installed"" with nothing left is one (exit $($r.Code), recorded $($r.Recorded))"
    Remove-Item -LiteralPath (Join-Path $fake 'unknown'); Remove-Item -LiteralPath $others
    # what could not be looked at is not gone: the line names it, the record stays, and once it can be looked at the same step ends
    $free = @('Z', 'Y', 'X', 'W', 'V', 'U', 'T' | Where-Object { -not [IO.Directory]::Exists("${_}:\") })[0]
    function Set-Right([string]$Path, [string]$Deny) {
        if ($Deny) { & icacls.exe $Path /deny "*S-1-1-0:($Deny)" | Out-Null } else { & icacls.exe $Path /remove:d '*S-1-1-0' | Out-Null }
        if ($LASTEXITCODE) { throw "icacls $Path" }
    }
    $home3 = Split-Path $envDir
    foreach ($c in @(
            @{ What = 'a start file nobody may read'; Uv = 'half'; Line = "nicht zu pr*fen: $start"; Do = { Set-Right $start 'RD' }; Back = { Set-Right $start } }
            @{ What = 'a start file whose Python is on a drive that is not there'; Uv = 'half'; Line = "nicht zu pr*fen: $start"; Do = { Set-Start "${free}:\jules-local\Scripts\python.exe" }; Back = { Set-Start } }
            @{ What = 'a folder of start files nobody may list'; Uv = 'half'; Line = "nicht zu pr*fen: $bin"; Do = { Set-Right $bin 'RD' }; Back = { Set-Right $bin } }
            @{ What = 'an environment uv does not name'; Uv = 'half'; Line = "geblieben: $start; nicht zu pr*fen: der Ordner, in dem uv jules-local hat"; Do = { Write-Text (Join-Path $fake 'nodir') '' }; Back = { Remove-Item -LiteralPath (Join-Path $fake 'nodir') } }
            @{ What = 'an environment Windows does not show'; Uv = 'unknown'; Line = "nicht zu pr*fen: $home3"; Do = { Set-Right $home3 'RA'; Set-Right $tools 'RD' }; Back = { Set-Right $tools; Set-Right $home3; Remove-Item -LiteralPath $home3 -Recurse -Force } }
        )) {
        Reset-Install; Write-UndoState; Set-Start; Write-Text (Join-Path $fake $c.Uv) ''
        & $c.Do
        try { $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places } finally { & $c.Back }
        $miss = @($r.Lines | Where-Object { $_.kind -eq 'miss' })
        Assert ($r.Code -eq 1 -and $r.Recorded -and $miss.Count -eq 1 -and $miss[0].id -eq 'jules-local' -and $miss[0].text -like "jules-local nicht ganz entfernt, $($c.Line)" -and (Test-Path -LiteralPath $start)) "undo, deny: $($c.What) counts as left, and the record stays (exit $($r.Code), recorded $($r.Recorded), $($miss | ForEach-Object { $_.text }))"
        $r = Invoke-Undo '45-Install-JulesLocal.ps1' $places
        Assert ($r.Code -eq 0 -and -not $r.Recorded -and -not (Test-Path -LiteralPath $start)) "undo, permit: and then the same step ends (exit $($r.Code), recorded $($r.Recorded))"
        Remove-Item -LiteralPath (Join-Path $fake $c.Uv)
    }
    # permit: a program that merely cannot be written is not a running one; one that is only being read is not either
    Reset-Install
    (Get-Item -LiteralPath (Join-Path $envDir 'python.exe')).IsReadOnly = $true
    $reader = [IO.File]::Open((Join-Path $bin 'jules-local.exe'), 'OpenOrCreate', 'Read', 'ReadWrite')
    try { $r = Invoke-Step45 } finally { $reader.Close(); (Get-Item -LiteralPath (Join-Path $envDir 'python.exe')).IsReadOnly = $false }
    Assert ($r.Installs -eq 1 -and $r.Miss.Count -eq 0) "permit: a read-only and an opened program do not count as running (installs $($r.Installs))"
}
finally {
    if ($holder -and -not $holder.HasExited) { Stop-Process -Id $holder.Id -Force; $holder.WaitForExit() }
    Remove-Item -LiteralPath $Root -Recurse -Force -ErrorAction SilentlyContinue
}
Write-Host ("{0} failed, PowerShell {1}" -f $script:fails, $PSVersionTable.PSVersion)
if ($script:fails) { exit 1 } else { exit 0 }
