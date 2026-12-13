// Package support is the support gate's machine setup and its removal in the elevated phase (support-gate.md, "Machine
// setup" 1 to 7 and "Removal" 1 to 10; package task t32): two MachineTasks of internal/elevate, run by the one
// administrator process, every change read back. The machine is an interface: the Windows one is real
// (machine_windows.go: Win32 calls and inline PowerShell commands with deadlines, never a script file), the tests use a
// fake that records the order and fails any step on demand.
package support

import (
	"encoding/base64"
	"errors"
	"regexp"
	"sort"
	"unicode/utf16"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

// SupportUser is the account sshd lets in (contracts section 6).
const SupportUser = gate.SupportUser

// OpenSSHRule is the OpenSSH capability's own firewall rule, selected by its Name (contracts section 6): setup disables
// it and records whether it existed before; the removal leaves it disabled unless it was enabled before setup.
const OpenSSHRule = "OpenSSH-Server-In-TCP"

// BlockRemote are the block rule's remote addresses: the tailnet's IPv4 and IPv6 ranges (support-gate.md, setup 6).
var BlockRemote = []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}

// RuleState is one firewall rule, read by its Name.
type RuleState struct {
	Exists  bool
	Enabled bool
	Shape   string   // the gate's shape text (gate.BlockRuleShape for a rule as setup makes it)
	Remote  []string // remote addresses
}

// ServiceState is one service as the service manager has it.
type ServiceState struct {
	Exists    bool
	Running   bool
	StartType string // manual, automatic, disabled (the gate's names)
	Deps      []string
}

// FileACL is who owns a file and who is granted access to it.
type FileACL struct {
	Owner     string
	Protected bool
	Grantees  []string
}

// ErrProfileInUse: jules-support's profile hive is still loaded (it stays loaded after SSH logons until the next boot,
// 0x80070020 on VM 250), so the profile is deleted at the next boot.
var ErrProfileInUse = errors.New("the profile is in use until the next boot")

// ErrNoMachine: the support gate is set up and removed on Windows only.
var ErrNoMachine = errors.New("the support gate exists on Windows only")

// Machine is every effect and reading the setup and the removal need. Names of rules, services and tasks are passed in
// by the caller; nothing selects a firewall rule by its display name.
type Machine interface {
	// Capability reads the OpenSSH server capability (OpenSSH.Server~~~~...): its full name and whether it is installed.
	Capability() (name string, installed bool, err error)
	AddCapability(name string) error
	RemoveCapability(name string) error

	Rule(name string) (RuleState, error)
	SetRuleEnabled(name string, enabled bool) error
	// CreateBlockRule makes the block rule gate.BlockRuleName: inbound, block, TCP 22 from BlockRemote, profile Any,
	// enabled.
	CreateBlockRule() error
	RemoveRule(name string) error

	// User reads a local user account by name.
	User(name string) (sid string, exists bool, err error)
	// CreateSupportUser creates jules-support with a long random password that is kept nowhere, or gives an existing
	// one a new such password; it returns the SID.
	CreateSupportUser() (sid string, err error)
	DeleteUser(name string) error
	AddAdministrator(name string) error
	IsAdministrator(sid string) (bool, error)
	// SetHidden writes (true) or removes (false) the account's SpecialAccounts\UserList value.
	SetHidden(name string, hidden bool) error
	Hidden(name string) (bool, error)
	// AccountName is the account name of a SID (her account, for the sshd read-back).
	AccountName(sid string) (string, error)
	// DeleteProfile deletes a user's profile by SID; ErrProfileInUse while its hive is loaded.
	DeleteProfile(sid string) error
	ProfileExists(sid string) (bool, error)

	// SSHFile reads a file in %ProgramData%\ssh.
	SSHFile(name string) (b []byte, exists bool, err error)
	// WriteSSHFile writes a file there; adminOnly gives it the owner Administrators and the protected DACL SYSTEM plus
	// Administrators.
	WriteSSHFile(name string, b []byte, adminOnly bool) error
	RemoveSSHFile(name string) error
	SSHFileACL(name string) (FileACL, error)
	HostKeysExist() (bool, error)
	AdminGroupName() (string, error)
	// SshdTest runs sshd -t; SshdEffective runs sshd -T -C user=<user>,host=localhost,addr=127.0.0.1.
	SshdTest() error
	SshdEffective(user string) (Effective, error)

	Service(name string) (ServiceState, error)
	StartService(name string) error
	StopService(name string) error
	// SetSshdStart sets sshd's start type and dependencies.
	SetSshdStart(startType string, deps []string) error
	// CreateGateService creates (or points at exe again) the service gate.ServiceName: LocalSystem, start Automatic,
	// "<exe> gate run", restarted 5 s after a failure.
	CreateGateService(exe string) error
	DeleteService(name string) error

	DefaultShell() (value string, set bool, err error)
	SetDefaultShell(value string) error
	ClearDefaultShell() error
	// ShellPath is the SSH shell: PowerShell 7 from its machine-wide install folder, else Windows PowerShell 5.1 in
	// System32; never a per-user path.
	ShellPath() (string, error)
	// PowerShell is Windows PowerShell 5.1 in System32.
	PowerShell() (string, error)

	// InstalledExe is %ProgramFiles%\Jules Solutions\jules-installer.exe, the copy the elevated phase installed.
	InstalledExe() (string, error)
	// PrepareGateDir creates or accepts %ProgramData%\Jules Solutions\gate and gate\baseline with the protected DACL
	// SYSTEM plus Administrators, refusing a planted folder.
	PrepareGateDir() error
	GateFile(name string) (b []byte, exists bool, err error)
	WriteGateFile(name string, b []byte) error
	RenameGateFile(from, to string) error

	RegisterTask(folder, name, xml string) error
	// Tasks lists the tasks in a folder; a missing folder has none.
	Tasks(folder string) ([]string, error)
	DeleteTask(folder, name string) error
	DeleteTaskFolder(folder string) error
	TaskExists(folder, name string) (bool, error)

	// CreateShortcut makes the Start-menu entry «Jules Fernwartung» for every user: target with args, started in the
	// window state ShortcutShowCmd.
	CreateShortcut(target, args string) error
	// Shortcut reads the entry back.
	Shortcut() (ShortcutState, error)
	RemoveShortcut() error

	// Observe reads the gate's tamper fingerprint as the gate service will, its binary being exe.
	Observe(exe string) (gate.Fingerprint, error)
	// EnableEventChannel enables OpenSSH/Operational, the gate's witness of every login (the gate goes deaf and
	// closes without it).
	EnableEventChannel() error
	// GateStatus asks the running gate over its pipe; GateRemove sends "remove" (it closes and locks).
	GateStatus() (gate.Response, error)
	GateRemove() (gate.Response, error)
	SupportProcesses() (int, error)
	EndSupportProcesses() error

	// HerGateDir is the folder the gate's parts in a user's session write to, <profile>\AppData\Local\JulesSolutions\gate
	// (her helper's log, the Start-menu window's WebView2 folder); exists is false when it is absent. A link on the
	// way from the profile folder to it refuses: the removal never follows a link out of her profile.
	HerGateDir(profile string) (dir string, exists bool, err error)
	// RemoveTree removes a HerGateDir folder and everything in it without following a link (a link is removed, not
	// what it points to). What is in use (the window's WebView2 files while the window runs) is marked for deletion at
	// the next boot and listed in pending.
	RemoveTree(dir string) (pending []string, err error)
	// DeletesAtBoot lists the paths Windows deletes at the next boot (PendingFileRenameOperations).
	DeletesAtBoot() ([]string, error)
}

// ShortcutState is the Start-menu entry as read back.
type ShortcutState struct {
	Exists       bool
	Target, Args string
	ShowCmd      int // the window state it starts the program in: 1 normal, 3 maximized, 7 minimized without focus
}

// ShortcutShowCmd is SW_SHOWMINNOACTIVE, the entry's window state. The release binary is a console program that
// frees its console when it is alone on it (#20); started minimized, that console stays out of sight for the moment
// it exists, and her window opens as its own.
const ShortcutShowCmd = 7

// HerGateDirParts are the folders from a profile folder down to the gate's own folder in it (%LOCALAPPDATA% is
// <profile>\AppData\Local; it is not one of the folders Windows redirects).
var HerGateDirParts = []string{"AppData", "Local", "JulesSolutions", "gate"}

// accountSID: a local, domain or Entra user account (the gate's ValidAccountSID).
var accountSID = regexp.MustCompile(`^S-1-(5-21|12-1)(-\d+){2,}$`)

// EncodeCommand is PowerShell's -EncodedCommand form of a script: base64 of its UTF-16LE text. Nothing in the script
// passes through a command line's quoting.
func EncodeCommand(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i] = byte(c)
		b[2*i+1] = byte(c >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
