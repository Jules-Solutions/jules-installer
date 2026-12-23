# Stands in for Windows' firewall in front of one of the gate's texts (rule_windows_test.go, fakeFirewall): the rules are
# in a file, each a flat object with every property. With module loading off, a firewall cmdlet that is not replaced here
# does not exist, so no text can reach the machine's own rules.
Import-Module Microsoft.PowerShell.Utility, Microsoft.PowerShell.Management
$PSModuleAutoLoadingPreference = 'None'
if (Get-Module NetSecurity) { throw 'the real NetSecurity module is loaded' }
# The gate names its module first. Here the cmdlets below are that module: the real one is never loaded.
function Import-Module { param([Parameter(Mandatory)][string]$Name) if ($Name -ne 'NetSecurity') { throw "no module $Name here" } }

function Read-Fake { @([IO.File]::ReadAllText('@FILE@') | ConvertFrom-Json | ForEach-Object { $_ }) }
# Whether an enabled block rule for TCP 22 stands: with @GUARD@, no change may end that (r3 finding 4).
function Test-Block([object[]]$Rules) {
    [bool]@($Rules | Where-Object { $_.Enabled -eq 'True' -and $_.Action -eq 'Block' -and $_.Protocol -eq 'TCP' -and "$($_.LocalPort)" -eq '22' })
}
function Write-Fake([object[]]$Rules) {
    if ('@GUARD@' -and (Test-Block @(Read-Fake)) -and -not (Test-Block $Rules)) { throw 'a moment without a block rule' }
    [IO.File]::WriteAllText('@FILE@', (ConvertTo-Json -InputObject @($Rules) -Depth 5))
}

function Get-NetFirewallRule {
    [CmdletBinding()] param([string]$Name, [Parameter(ValueFromPipeline)]$InputObject)
    process {
        if ($InputObject) { return $InputObject }
        $r = @(Read-Fake | Where-Object { -not $Name -or $_.Name -like $Name })
        # A real one: no rule for a Name is an error, no rule for a wildcard is not.
        if ('@FAIL@' -in 'Get-NetFirewallRule', "Get-NetFirewallRule $Name") { Write-Error 'planted failure of Get-NetFirewallRule' }
        elseif ($Name -and -not $r -and $Name -notmatch '\*') { Write-Error "no rule named $Name" -Category ObjectNotFound } else { $r }
    }
}
function Get-FakeFilter {
    [CmdletBinding()] param([string]$Protocol, [Parameter(ValueFromPipeline)]$InputObject)
    process { if ($InputObject) { $InputObject } else { Read-Fake | Where-Object { -not $Protocol -or $_.Protocol -eq $Protocol } } }
}
foreach ($f in 'Address', 'Port', 'Application', 'Service', 'InterfaceType', 'Interface', 'Security') {
    Set-Item "function:Get-NetFirewall${f}Filter" (Get-Item function:Get-FakeFilter).ScriptBlock
}
function Remove-NetFirewallRule {
    [CmdletBinding()] param([Parameter(Mandatory)][string]$Name)
    if ('@FAIL@' -eq 'Remove-NetFirewallRule') { Write-Error 'planted failure of Remove-NetFirewallRule'; return }
    Write-Fake @(Read-Fake | Where-Object { $_.Name -ne $Name })
}

# The writing cmdlets take the real ones' parameters, by the real names, and no other. @LACKS@ names those that this
# Windows does not have: they are neither parameters nor properties.
$lacks = @('@LACKS@' -split ',' | Where-Object { $_ })
$common = 'Enabled', 'Profile', 'Platform', 'Direction', 'Action', 'EdgeTraversalPolicy', 'Owner', 'LocalAddress', 'RemoteAddress',
    'Protocol', 'LocalPort', 'RemotePort', 'Program', 'Package', 'Service', 'InterfaceAlias', 'InterfaceType', 'LocalUser', 'RemoteUser',
    'RemoteMachine', 'Authentication', 'Encryption', 'DynamicTarget', 'LocalOnlyMapping', 'LooseSourceMapping', 'PolicyAppId',
    'PackageFamilyName', 'RemoteDynamicKeywordAddresses' | Where-Object { $lacks -notcontains $_ }
$params = ($common | ForEach-Object { "`$$_" }) -join ', '
Invoke-Expression "function Set-NetFirewallRule { [CmdletBinding()] param([Parameter(Mandatory)][string]`$Name, `$NewDisplayName, $params) Set-Fake `$PSBoundParameters }"
Invoke-Expression "function New-NetFirewallRule { [CmdletBinding()] param([Parameter(Mandatory)][string]`$Name, [Parameter(Mandatory)]`$DisplayName, $params) New-Fake `$PSBoundParameters }"

function Copy-Fake($Rule, $Given) {
    foreach ($k in $Given.Keys) {
        if ($common -notcontains $k -or $Rule.Stuck -eq $k) { continue }
        $Rule.$k = $Given[$k]
        # As Windows does: an IPv4 network is kept with its mask.
        if ($k -eq 'RemoteAddress') { $Rule.$k = @($Given[$k] | ForEach-Object { $_ -replace '^([\d.]+)/10$', '$1/255.192.0.0' }) }
    }
    # What Windows refuses, whole, in its own words (measured on Windows 11, Server 2025 and Server 2022).
    if ($Rule.Protocol -ne 'UDP' -and ($Rule.LocalOnlyMapping -or $Rule.LooseSourceMapping)) { throw 'Invalid flags specified.' }
    if ($Rule.DynamicTarget -ne 'Any' -and ("$($Rule.LocalPort)" -ne 'Any' -or "$($Rule.RemoteAddress)" -ne 'Any')) {
        throw 'Logical endpoints (trust tuples) cannot be combined with specific addresses or ports.'
    }
}
function Set-Fake($Given) {
    # A real cmdlet's error does not end the script by itself; the gate's text must ask for that.
    if ('@FAIL@' -eq 'Set-NetFirewallRule') { Write-Error 'planted failure of Set-NetFirewallRule'; return }
    $all = @(Read-Fake)
    $hit = @($all | Where-Object { $_.Name -eq $Given['Name'] })
    if (-not $hit) { throw "no rule named $($Given['Name'])" }
    # Measured: the condition stays through every such call, and some of them stall the machine.
    if ($hit | Where-Object { $_.PolicyAppId -or $_.LocalUser -like '*POLICYAPPID:*' }) { throw 'a Set on a rule with a policy app id' }
    foreach ($r in $hit) {
        Copy-Fake $r $Given
        if ($Given.ContainsKey('NewDisplayName')) { $r.DisplayName = $Given['NewDisplayName'] }
    }
    Write-Fake $all
}
function New-Fake($Given) {
    if ('@FAIL@' -eq 'New-NetFirewallRule') { Write-Error 'planted failure of New-NetFirewallRule'; return }
    $all = @(Read-Fake)
    if ($all | Where-Object { $_.Name -eq $Given['Name'] }) { throw "a rule named $($Given['Name']) exists" }
    $r = [pscustomobject]@{
        Name = $Given['Name']; DisplayName = $Given['DisplayName']; Enabled = 'True'; Direction = 'Inbound'; Action = 'Allow'; Profile = 'Any'
        Platform = @(); Owner = ''; EdgeTraversalPolicy = 'Block'; Protocol = 'Any'; LocalPort = 'Any'; RemotePort = 'Any'; LocalAddress = 'Any'
        RemoteAddress = @('Any'); Program = 'Any'; Package = ''; Service = 'Any'; InterfaceAlias = 'Any'; InterfaceType = 'Any'
        LocalUser = 'Any'; RemoteUser = 'Any'; RemoteMachine = 'Any'; Authentication = 'NotRequired'; Encryption = 'NotRequired'
        DynamicTarget = 'Any'; LocalOnlyMapping = $false; LooseSourceMapping = $false; PolicyAppId = ''; PackageFamilyName = ''
        RemoteDynamicKeywordAddresses = @()
    }
    foreach ($x in $lacks) { $r.PSObject.Properties.Remove($x) }
    Copy-Fake $r $Given
    Write-Fake ($all + $r)
    $r
}
