# ProtocolRules.ps1 - what Test-Parse.ps1 (the source, in CI) and Test-Sandbox.ps1 (the lines a run sends) both hold the
# steps' ##JS lines to (guided-installer contracts.md section 1). Dot-sourced by both.

# The changes a step deliberately keeps on -Uninstall, by step and row: their change lines carry no undo, and the window
# lists them as "bleibt". Every other change line of a run that is not -Uninstall names its undo, a command line.
$keptIds = @{ '00' = @('bestandesaufnahme'); '10' = @('winget-quellen'); '50' = @('plattform-schluessel', 'vault-git', 'ms365-anmeldung') }
