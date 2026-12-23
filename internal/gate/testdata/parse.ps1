# Takes PowerShell texts apart with PowerShell's own parser and runs none of them (rule_windows_test.go, parsePS).
param([Parameter(Mandatory)][string]$File)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
$texts = [IO.File]::ReadAllText($File) | ConvertFrom-Json
$out = [ordered]@{}
foreach ($t in $texts.PSObject.Properties) {
    $tokens = $null; $errs = $null
    $ast = [Management.Automation.Language.Parser]::ParseInput($t.Value, [ref]$tokens, [ref]$errs)
    $commands = @(foreach ($c in $ast.FindAll({ $args[0] -is [Management.Automation.Language.CommandAst] }, $true)) {
        $els = @($c.CommandElements)
        $argv = @(for ($i = 1; $i -lt $els.Count; $i++) {
            $e = $els[$i]
            if ($e -is [Management.Automation.Language.CommandParameterAst]) {
                [pscustomobject]@{ Param = $e.ParameterName; Const = ''; Block = $false; Text = $e.Extent.Text }
                if ($e.Argument) { [pscustomobject]@{ Param = ''; Const = [string]$e.Argument.Value; Block = $false; Text = $e.Argument.Extent.Text } }
            } else {
                $const = ''
                if ($e -is [Management.Automation.Language.ConstantExpressionAst]) { $const = [string]$e.Value }
                [pscustomobject]@{ Param = ''; Const = $const; Block = $e -is [Management.Automation.Language.ScriptBlockExpressionAst]; Text = $e.Extent.Text }
            }
        })
        [pscustomobject]@{
            Name     = [string]$c.GetCommandName()
            Text     = $c.Extent.Text
            Position = [array]::IndexOf(@($c.Parent.PipelineElements), $c)
            Args     = $argv
        }
    })
    $members = @($ast.FindAll({
        $n = $args[0]
        $n -is [Management.Automation.Language.InvokeMemberExpressionAst] -or
        ($n -is [Management.Automation.Language.MemberExpressionAst] -and $n.Static) -or
        $n -is [Management.Automation.Language.RedirectionAst] -or
        # ${function:x} = ..., ${alias:x} = ...: a new meaning for a command's name.
        ($n -is [Management.Automation.Language.AssignmentStatementAst] -and
            $n.Left.Find({ $args[0] -is [Management.Automation.Language.VariableExpressionAst] -and $args[0].VariablePath.IsDriveQualified }, $true))
    }, $true) | ForEach-Object { $_.Extent.Text })
    $out[$t.Name] = [pscustomobject]@{ Errors = @($errs | ForEach-Object { $_.Message }); Commands = $commands; Members = $members }
}
[pscustomobject]$out | ConvertTo-Json -Depth 8 -Compress
