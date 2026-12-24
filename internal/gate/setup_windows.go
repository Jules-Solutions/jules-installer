//go:build windows

package gate

import (
	"errors"
	"fmt"
	"strings"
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
// enabled, its whole shape (the tamper check's rendering) and its remote addresses. Only Windows' own "no such rule"
// means that it does not exist; a firewall that cannot be read is an error, never an absent rule.
func RuleReadScript(name string) (string, error) {
	if !ruleNameOK(name) {
		return "", fmt.Errorf("%q is not a rule name the gate reads", name)
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
try { $r = Get-NetFirewallRule -Name '%s' -ErrorAction Stop } catch {
  if ($_.CategoryInfo.Category -ne 'ObjectNotFound') { throw }
  '{"exists":false}'; return
}
`, name) + ruleFiltersPS + `
[pscustomobject]@{ exists = $true; enabled = ([string]$r.Enabled -eq 'True'); shape = ` + ruleShapePS + `; remote = @($a.RemoteAddress) } | ConvertTo-Json -Compress`, nil
}

// FirewallOffScript lists, as one JSON line, the network profiles whose firewall is off (off) and how many profiles it
// read (read): fewer than three is a reading that missed one.
const FirewallOffScript = `$ErrorActionPreference = 'Stop'
$p = @(Get-NetFirewallProfile -PolicyStore ActiveStore)
$off = @($p | Where-Object { [string]$_.Enabled -ne 'True' } | ForEach-Object { [string]$_.Name })
[pscustomobject]@{ read = $p.Count; off = $off } | ConvertTo-Json -Compress`

// OtherPort22Script lists, as a JSON list, the enabled inbound rules other than the named ones that allow TCP 22: the
// tamper check's own selection (ruleScript).
func OtherPort22Script(except ...string) (string, error) {
	var names []string
	for _, n := range except {
		if !ruleNameOK(n) {
			return "", fmt.Errorf("%q is not a rule name the gate reads", n)
		}
		names = append(names, "'"+n+"'")
	}
	return `$ErrorActionPreference = 'Stop'
$not = @(` + strings.Join(names, ",") + `)
$o = @(Get-NetFirewallPortFilter -Protocol TCP | Where-Object { @($_.LocalPort) -contains '22' } | Get-NetFirewallRule |
  Where-Object { $_.Enabled -eq 'True' -and $_.Direction -eq 'Inbound' -and $_.Action -eq 'Allow' -and $not -notcontains $_.Name } |
  ForEach-Object { if ($_.DisplayName) { $_.DisplayName } else { $_.Name } })
ConvertTo-Json -Compress -InputObject $o`, nil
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

// EventChannelEnabled reads whether OpenSSH/Operational, the gate's witness of every login, is on.
func EventChannelEnabled() (bool, error) { return channelEnabled() }

// ServiceInstalled reports whether this PC has the gate's service. It asks for no more than an ordinary user may read.
func ServiceInstalled() (bool, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return false, err
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, windows.CloseServiceHandle(h)
}

// AdminMemberSIDs lists the SIDs in the local Administrators group, as the tamper check reads them.
func AdminMemberSIDs() ([]string, error) { return adminMembers() }

// StartTypeName is a service start type in the fingerprint's words: manual, automatic, disabled.
func StartTypeName(t uint32) string { return startTypeName(t) }

// ParseRuleRemote reads a rule's remote addresses from RuleReadScript's answer, in the spelling the gate writes
// (remoteList), as the tamper check does.
func ParseRuleRemote(raw []byte) ([]string, error) { return remoteList(raw) }

// ParseNames reads a JSON list of names that PowerShell 5.1 may have written as a bare string.
func ParseNames(raw []byte) ([]string, error) { return stringOrList(raw) }
