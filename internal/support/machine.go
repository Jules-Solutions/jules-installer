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
	// Capability reads the OpenSSH server capability (OpenSSH.Server~~~~...): its full name and its state in Windows' own
	// words (CapInstalled, CapUninstallPending, or another).
	Capability() (name, state string, err error)
	AddCapability(name string) error
	RemoveCapability(name string) error

	Rule(name string) (RuleState, error)
	SetRuleEnabled(name string, enabled bool) error
	// CreateBlockRule makes the block rule gate.BlockRuleName as the gate's Repair does: inbound, block, TCP 22 from
	// BlockRemote, profile Any, enabled. One that stands is put right in place, and a stand-in goes.
	CreateBlockRule() error
	RemoveRule(name string) error
	// FirewallOff lists the network profiles (Domain, Private, Public) whose firewall is off.
	FirewallOff() ([]string, error)
	// OtherPort22Rules lists the enabled inbound rules that allow TCP 22, other than OpenSSHRule and the block rule.
	OtherPort22Rules() ([]string, error)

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
	// SSHDir lists the names in %ProgramData%\ssh and whether the folder is there. CheckSSHDir refuses it, changing nothing, when it is a
	// link, belongs to someone other than the Administrators or SYSTEM, or holds something that does. PrepareSSHDir
	// makes it, or takes it over after the same check, with a DACL that lets only SYSTEM and the Administrators write.
	// Any user may create folders in %ProgramData%.
	SSHDir() (names []string, exists bool, err error)
	CheckSSHDir() error
	PrepareSSHDir() error
	// RemoveFromSSHDir removes one file or folder in it, RemoveSSHDir all of it.
	RemoveFromSSHDir(name string) error
	RemoveSSHDir() error
	// StockSshdConfig is the sshd_config Windows ships beside sshd.exe.
	StockSshdConfig() ([]byte, error)
	HostKeysExist() (bool, error)
	// MakeHostKeys makes the host keys without starting sshd.
	MakeHostKeys() error
	AdminGroupName() (string, error)
	// SshdTest runs sshd -t; SshdEffective runs sshd -T, as SYSTEM, for a connection of user from addr.
	SshdTest() error
	SshdEffective(user, addr string) (Effective, error)

	// SshdProgram is the sshd.exe its service runs, and whether it lies where only administrators can write: setup runs
	// it as administrator and as SYSTEM.
	SshdProgram() (path string, protected bool, err error)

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
	// WriteGateFile is on the disk when it returns.
	WriteGateFile(name string, b []byte) error
	GateDirExists() (bool, error)
	RemoveGateDir() error
	// ClearRuns removes the results of earlier elevated runs. The running one writes its own after it.
	ClearRuns() error

	// PrepareTaskFolder makes the folder anew, whatever was in it, with a DACL that lets only SYSTEM and the
	// Administrators in: any signed-in user may create a folder and tasks below the scheduler's root.
	PrepareTaskFolder(folder string) error
	RegisterTask(folder, name, xml string) error
	// Tasks lists the tasks in a folder and whether the folder is there.
	Tasks(folder string) (names []string, exists bool, err error)
	// DeleteTaskFolder removes the folder with everything in it.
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
	// EventChannel reads and SetEventChannel turns OpenSSH/Operational on or off: the gate's witness of every login (the gate goes deaf and
	// closes without it).
	EventChannel() (on bool, err error)
	SetEventChannel(on bool) error
	// GateStatus asks the running gate over its pipe; GateRemove sends "remove" (it closes and locks).
	GateStatus() (gate.Response, error)
	GateRemove() (gate.Response, error)
	SupportProcesses() (int, error)
	EndSupportProcesses() error

	// RemoveHerFiles removes the folder the gate's parts in a user's session write to,
	// <profile>\AppData\Local\JulesSolutions\gate (her helper's log, the Start-menu window's WebView2 folder), and
	// everything in it. It never leaves the profile folder, whatever links are in it or are put there while it runs.
	RemoveHerFiles(profile string) (HerFiles, error)
}

// The capability's states that setup and removal tell apart (Get-WindowsCapability's State, never translated).
const (
	CapInstalled        = "Installed"
	CapUninstallPending = "UninstallPending" // Windows finishes it at the next restart
)

// HerFiles is what RemoveHerFiles met in one profile.
type HerFiles struct {
	Found bool // the folder was there
	InUse bool // a program holds files in it, so not everything went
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
