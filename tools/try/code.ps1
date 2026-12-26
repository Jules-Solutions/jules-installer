# How often does a program that ends at once lose its exit code? install.ps1's way, and the way that keeps the handle of the start.
param([int]$N = 300)
$cmd = Join-Path $env:SystemRoot 'System32\cmd.exe'
foreach ($way in 'Start-Process, then Handle', 'Process.Start') {
    $lost = 0; $wrong = 0
    for ($i = 0; $i -lt $N; $i++) {
        if ($way -like 'Start-*') { $s = @{ FilePath = $cmd; NoNewWindow = $true; PassThru = $true }; $p = Start-Process @s -ArgumentList '/d', '/c', 'exit 7'; $null = $p.Handle }
        else { $psi = New-Object Diagnostics.ProcessStartInfo $cmd, '/d /c exit 7'; $psi.UseShellExecute = $false; $p = [Diagnostics.Process]::Start($psi) }
        $p.WaitForExit(); $c = $p.ExitCode
        if ($null -eq $c) { $lost++ } elseif ($c -ne 7) { $wrong++ }
    }
    "{0,-28} PowerShell {1}: {2} of {3} without a code, {4} with a wrong one" -f $way, $PSVersionTable.PSVersion, $lost, $N, $wrong
}
