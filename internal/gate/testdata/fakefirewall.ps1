# Stands in for Windows' firewall in front of one of the gate's texts (rule_windows_test.go, fakeFirewall): the rules are
# in a file, each a flat object with every property. With module loading off, a firewall cmdlet that is not replaced here
# does not exist, so no text can reach the machine's own rules.
Import-Module Microsoft.PowerShell.Utility, Microsoft.PowerShell.Management
$PSModuleAutoLoadingPreference = 'None'
if (Get-Module NetSecurity) { throw 'the real NetSecurity module is loaded' }

function Read-Fake { @([IO.File]::ReadAllText('@FILE@') | ConvertFrom-Json | ForEach-Object { $_ }) }
function Write-Fake([object[]]$Rules) { [IO.File]::WriteAllText('@FILE@', (ConvertTo-Json -InputObject @($Rules) -Depth 5)) }

function Get-NetFirewallRule {
    [CmdletBinding()] param([string]$Name, [Parameter(ValueFromPipeline)]$InputObject)
    process {
        if ($InputObject) { return $InputObject }
        $r = @(Read-Fake | Where-Object { -not $Name -or $_.Name -eq $Name })
        if ($Name -and -not $r) { Write-Error "no rule named $Name" } else { $r }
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
    Write-Fake @(Read-Fake | Where-Object { $_.Name -ne $Name })
}

# The writing cmdlets take the real ones' parameters, by the real names, and no other.
$common = 'Enabled', 'Profile', 'Platform', 'Direction', 'Action', 'EdgeTraversalPolicy', 'Owner', 'LocalAddress', 'RemoteAddress',
    'Protocol', 'LocalPort', 'RemotePort', 'Program', 'Package', 'Service', 'InterfaceAlias', 'InterfaceType', 'LocalUser', 'RemoteUser',
    'RemoteMachine', 'Authentication', 'Encryption'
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
}
function Set-Fake($Given) {
    if ('@FAIL@' -eq 'Set-NetFirewallRule') { throw 'planted failure of Set-NetFirewallRule' }
    $all = @(Read-Fake)
    $hit = @($all | Where-Object { $_.Name -eq $Given['Name'] })
    if (-not $hit) { throw "no rule named $($Given['Name'])" }
    foreach ($r in $hit) {
        Copy-Fake $r $Given
        if ($Given.ContainsKey('NewDisplayName')) { $r.DisplayName = $Given['NewDisplayName'] }
    }
    Write-Fake $all
}
function New-Fake($Given) {
    if ('@FAIL@' -eq 'New-NetFirewallRule') { throw 'planted failure of New-NetFirewallRule' }
    $all = @(Read-Fake)
    if ($all | Where-Object { $_.Name -eq $Given['Name'] }) { throw "a rule named $($Given['Name']) exists" }
    $r = [pscustomobject]@{
        Name = $Given['Name']; DisplayName = $Given['DisplayName']; Enabled = 'True'; Direction = 'Inbound'; Action = 'Allow'; Profile = 'Any'
        Platform = @(); Owner = ''; EdgeTraversalPolicy = 'Block'; Protocol = 'Any'; LocalPort = 'Any'; RemotePort = 'Any'; LocalAddress = 'Any'
        RemoteAddress = @('Any'); Program = 'Any'; Package = ''; Service = 'Any'; InterfaceAlias = 'Any'; InterfaceType = 'Any'
        LocalUser = 'Any'; RemoteUser = 'Any'; RemoteMachine = 'Any'; Authentication = 'NotRequired'; Encryption = 'NotRequired'
    }
    Copy-Fake $r $Given
    Write-Fake ($all + $r)
    $r
}
