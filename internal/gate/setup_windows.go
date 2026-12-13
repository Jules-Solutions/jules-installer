//go:build windows

package gate

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

// What the support setup and the removal (internal/support, t32) read and do through the gate's own code, so the
// baseline setup records is the gate's own reading and the removal ends jules-support's processes as the gate does.

// ObserveAs reads the tamper fingerprint as the gate service will, its binary being exe (the installed copy in
// %ProgramFiles%\Jules Solutions, not the program that runs setup). Setup records it as the baseline.
func ObserveAs(exe string) (Fingerprint, error) {
	w, err := newWinSystem(Identity{}, "")
	if err != nil {
		return Fingerprint{}, err
	}
	w.exe = exe
	return w.Observe()
}

// Ask sends one command to the running gate on its pipe, as her window does (setup's read-back "status", the removal's
// "remove"). The client checks that the pipe's server is the service JulesSupportGate.
func Ask(cmd Command, timeout time.Duration) (Response, error) {
	return callGate(Request{Cmd: cmd}, timeout)
}

// SupportProcessCount counts the processes running as jules-support, found by name as the guard does; 0 when the
// account does not exist.
func SupportProcessCount() (int, error) {
	id, err := supportIdentity()
	if errors.Is(err, windows.ERROR_NONE_MAPPED) {
		return 0, nil // no such account: no processes of it
	}
	if err != nil {
		return 0, err
	}
	procs, err := processes(func(string) bool { return true })
	if err != nil {
		return 0, err
	}
	mine, err := SupportPIDs(procs, id.SupportSID)
	if err != nil {
		return 0, err
	}
	return len(mine), nil
}

// EndSupportProcessesByName ends every process running as jules-support, its SID resolved by name; nothing when the
// account does not exist.
func EndSupportProcessesByName() error {
	id, err := supportIdentity()
	if errors.Is(err, windows.ERROR_NONE_MAPPED) {
		return nil // no such account: nothing to end
	}
	if err != nil {
		return err
	}
	w, err := newWinSystem(id, "")
	if err != nil {
		return fmt.Errorf("the gate's system: %w", err)
	}
	return w.EndSupportProcesses()
}

// RuleReadScript reads the firewall rule named name, by its Name, as one JSON line: whether it exists, whether it is
// enabled, its whole shape (the tamper check's rendering) and its remote addresses.
func RuleReadScript(name string) (string, error) {
	if !ruleNameOK(name) {
		return "", fmt.Errorf("%q is not a rule name the gate reads", name)
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$r = Get-NetFirewallRule -Name '%s' -ErrorAction SilentlyContinue
if (-not $r) { '{"exists":false}'; return }
`, name) + ruleFiltersPS + `
[pscustomobject]@{ exists = $true; enabled = ([string]$r.Enabled -eq 'True'); shape = ` + ruleShapePS + `; remote = @($a.RemoteAddress) } | ConvertTo-Json -Compress`, nil
}

// ruleNameOK: a rule Name the scripts may quote (letters, digits, '-', '_', '.').
func ruleNameOK(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// BlockRuleScript makes the block rule anew exactly as Repair does: setup creates it with this, so the rule setup
// makes and the rule Repair restores are the same rule.
func BlockRuleScript(remote []string, enabled bool) (string, error) {
	return repairRuleScript(Fingerprint{RuleRemote: remote, BlockEnabled: enabled})
}

// AdminMemberSIDs lists the SIDs in the local Administrators group, as the tamper check reads them.
func AdminMemberSIDs() ([]string, error) { return adminMembers() }

// StartTypeName is a service start type in the fingerprint's words: manual, automatic, disabled.
func StartTypeName(t uint32) string { return startTypeName(t) }

// ParseRuleRemote reads a JSON list that PowerShell 5.1 may have written as a bare string.
func ParseRuleRemote(raw []byte) ([]string, error) { return stringOrList(raw) }
