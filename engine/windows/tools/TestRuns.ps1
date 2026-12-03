# TestRuns.ps1 - what every test harness run shares, in one place. Dot-sourced by tools\Test-Sandbox.ps1 and
# tools\Test-Signing.ps1.
#
# 1. The names a run gives the real machine. Each harness's "real machine unchanged" check leaves them out, so a run
#    sees only his real entries, never its own or those of a run in parallel:
#      Test-Sandbox: vault Test-<8 hex>.Life, one per run: scheduled tasks "Jules Solutions - Sicherung|Wartung
#                    Test-<hex>.Life", notice sender JulesSolutions.Launcher.Test<hex>Life.
#      Test-Signing: vault Signing.Life: step 70 with -NoTask (no scheduled task), notice sender
#                    JulesSolutions.Launcher.SigningLife.
# 2. One harness run per console. winget and claude set the console's code page to 65001 while they run and put back
#    what they found when they end; two of them overlapping in one console (two runs side by side) can put back the
#    wrong one, and from then on every umlaut a launcher prints reaches the harness mangled (seen 28 Nov: two winget
#    processes in one console left it at 65001). A run refuses to start (exit 3) while another harness run is attached
#    to its console; this process and its ancestors (a wrapper shell, a harness that starts this one and waits) are not
#    counted. Each Bash or PowerShell tool call, each Start-Process without -NoNewWindow, has a console of its own.

$SigningVault = 'Signing.Life'
$testNameRx = ' Test(-[0-9a-f]{8})?\.Life$'                                  # scheduled tasks
$testAppRx = '^JulesSolutions\.Launcher\.(Test([0-9a-f]{8})?|Signing)Life$'   # notice senders (AppUserModelId)
$harnessRx = 'Test-(Sandbox|Signing)\.ps1'

function Get-RealJulesTasks {
    (@(Get-ScheduledTask -TaskName 'Jules Solutions*' -ErrorAction SilentlyContinue | Where-Object { $_.TaskName -notmatch $testNameRx } | ForEach-Object { $_.TaskName }) | Sort-Object) -join ','
}
function Get-RealJulesAppIds {
    (@(Get-ChildItem 'HKCU:\Software\Classes\AppUserModelId' -ErrorAction SilentlyContinue | Where-Object { $_.PSChildName -like 'JulesSolutions*' -and $_.PSChildName -notmatch $testAppRx } | ForEach-Object { $_.PSChildName }) | Sort-Object) -join ','
}

function Get-ConsoleRuns {
    # The processes attached to THIS console (GetConsoleProcessList) and, among them, the other harness runs. Attached
    # is $null when it could not be read (more processes than the buffer); an empty list when no console is attached.
    if (-not ('JulesTestRuns.Kernel32' -as [type])) {
        Add-Type -Namespace JulesTestRuns -Name Kernel32 -MemberDefinition '[DllImport("kernel32.dll")] public static extern uint GetConsoleProcessList(uint[] list, uint count);'
    }
    $buf = New-Object 'uint32[]' 4096
    $n = [JulesTestRuns.Kernel32]::GetConsoleProcessList($buf, 4096)
    if ($n -gt 4096) { return [pscustomobject]@{ Attached = $null; Others = @() } }
    $attached = @(if ($n -gt 0) { $buf[0..($n - 1)] })
    $all = @{}
    foreach ($p in @(Get-CimInstance Win32_Process -Property ProcessId, ParentProcessId, CommandLine -ErrorAction SilentlyContinue)) { $all[[uint32]$p.ProcessId] = $p }
    $self = @{}; $cur = [uint32]$PID
    for ($i = 0; $i -lt 64 -and -not $self.ContainsKey($cur); $i++) { $self[$cur] = $true; if (-not $all.ContainsKey($cur)) { break }; $cur = [uint32]$all[$cur].ParentProcessId }
    $others = @($attached | Where-Object { -not $self.ContainsKey($_) -and $all.ContainsKey($_) -and "$($all[$_].CommandLine)" -match $harnessRx } | ForEach-Object { $all[$_] })
    return [pscustomobject]@{ Attached = $attached; Others = $others }
}
function Assert-OneRunPerConsole([string]$Harness) {
    $c = Get-ConsoleRuns
    if ($null -eq $c.Attached) { Write-Host "$Harness refuses to start: the processes of this console could not be read" -ForegroundColor Red; exit 3 }
    if (@($c.Others).Count) {
        $list = (@($c.Others) | ForEach-Object { $cl = "$($_.CommandLine)"; $i = [Math]::Max(0, $cl.IndexOf('Test-')); "pid $($_.ProcessId) $($cl.Substring($i, [Math]::Min(100, $cl.Length - $i)))" }) -join '; '
        Write-Host "$Harness refuses to start: one harness run per console, and this console already runs $list. Start each run in a console of its own (its own Bash or PowerShell call, or Start-Process)." -ForegroundColor Red
        exit 3
    }
}
