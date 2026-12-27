# A fresh PowerShell for each start, as somebody who types the install line has it: does a program that ends at once lose
# its exit code? And one that runs for half a second?
param([string]$Shell, [int]$N = 150)
$ways = [ordered]@{
    'as install.ps1' = '$s = @{ FilePath = $env:PROG; NoNewWindow = $true; PassThru = $true }; $p = Start-Process @s -ArgumentList ''--help'' -RedirectStandardError $env:ERRF -RedirectStandardOutput $env:OUTF; $p.WaitForExit(); $s.ArgumentList = ''--headless''; $p = Start-Process @s; $null = $p.Handle; $p.WaitForExit(); "code=[$($p.ExitCode)]"'
    'Process.Start'  = '$i = New-Object Diagnostics.ProcessStartInfo $env:PROG, ''--headless''; $i.UseShellExecute = $false; $p = [Diagnostics.Process]::Start($i); $p.WaitForExit(); "code=[$($p.ExitCode)]"'
}
$env:PROG = Join-Path $PWD 'seven.exe'; $env:ERRF = Join-Path $env:TEMP 'e.txt'; $env:OUTF = Join-Path $env:TEMP 'o.txt'
foreach ($wait in '0s', '500ms') {
    $env:WAIT = $wait
    foreach ($w in $ways.Keys) {
        $got = @{}
        for ($i = 0; $i -lt $N; $i++) { $o = ($ways[$w] | & $Shell -NoProfile -NonInteractive -Command - 2>&1 | Out-String); $m = [regex]::Match($o, 'code=\[(.*?)\]'); $c = if ($m.Success) { "[$($m.Groups[1].Value)]" } else { 'no answer' }; $got[$c]++ }
        "{0,-15} runs {1,-5} {2,-10}: {3}" -f $w, $wait, $Shell, (($got.Keys | Sort-Object | ForEach-Object { "$_ $($got[$_])" }) -join ', ')
    }
}
