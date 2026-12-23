//go:build windows

package support

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/winenv"
)

// winMachine is the real machine. Every PowerShell call is an inline command (-EncodedCommand, never a script file)
// in Windows PowerShell 5.1 from System32, killed at its deadline.
type winMachine struct{}

func systemMachine() Machine { return winMachine{} }

// Deadlines of the PowerShell calls and the service waits.
const (
	psRead       = 2 * time.Minute  // a firewall or task read
	psEffect     = 2 * time.Minute  // a firewall or task change, the Start-menu entry
	psCapability = 30 * time.Minute // Add-/Remove-WindowsCapability downloads from Windows Update
	serviceWait  = 30 * time.Second
	sshdRun      = 30 * time.Second
)

var (
	modnetapi32                 = windows.NewLazySystemDLL("netapi32.dll")
	procNetUserAdd              = modnetapi32.NewProc("NetUserAdd")
	procNetUserDel              = modnetapi32.NewProc("NetUserDel")
	procNetUserSetInfo          = modnetapi32.NewProc("NetUserSetInfo")
	procNetLocalGroupAddMembers = modnetapi32.NewProc("NetLocalGroupAddMembers")
	moduserenv                  = windows.NewLazySystemDLL("userenv.dll")
	procDeleteProfileW          = moduserenv.NewProc("DeleteProfileW")
)

const (
	nerrUserExists   = 2224
	nerrUserNotFound = 2221
	ufScript         = 0x0001
	ufDontExpire     = 0x10000
	ufCantChange     = 0x0040
	userPrivUser     = 1
	profileList      = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`
	userListKey      = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList`
	openSSHKey       = `SOFTWARE\OpenSSH`
	adminOnlySDDL    = "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)"
	publicKeySDDL    = "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;AU)" // every signed-in user may read it
	gateDirSDDL      = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	// sshDirSDDL is the DACL Windows' own OpenSSH gives %ProgramData%\ssh: every user may read, only SYSTEM and the
	// Administrators may write.
	sshDirSDDL  = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;AU)"
	sshDirDepth = 2 // the files, and what is in logs

	// taskFolderSDDL: setup's task folders. Below the root, Windows lets every signed-in user create tasks. The owner is
	// named because an owner may change the DACL.
	taskFolderSDDL = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

	shortcutName = "Jules Fernwartung.lnk"
)

// drainWait bounds the wait for the rest of a program's output once it has ended or was stopped. On a PC under full
// load the output can lag behind the program's end by more than a second.
const drainWait = 15 * time.Second

// psHead comes before every script. Progress records off (ps). The answer in UTF-8: without it PowerShell writes in the
// console's OEM code page (850 on a German Windows), and a name such as «Jules Fernwartung Wächter» comes back garbled.
const psHead = "$ProgressPreference = 'SilentlyContinue'\n[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false\n"

// withModule names the firewall's module before the first of its commands. Without it, the first such command after a
// start makes PowerShell search all its module folders: 25 to 27 s on a fresh Windows 11, against 3 s with it.
func withModule(script string) string {
	if !strings.Contains(script, "-NetFirewall") {
		return script
	}
	return "Import-Module NetSecurity\n" + script
}

// ps runs one inline command and returns its output.
func ps(timeout time.Duration, script string) (string, error) {
	exe, err := winMachine{}.PowerShell()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// Progress records off: without a console, PowerShell writes them to stderr as CLIXML ("Preparing modules for
	// first use" on a fresh machine).
	cmd, done, err := winenv.Command(ctx, exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand",
		EncodeCommand(psHead+withModule(script)))
	if err != nil {
		return "", err
	}
	defer done()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = drainWait
	// The answer is stdout alone; stderr (errors, warnings, any CLIXML) only explains a failure.
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	s := strings.TrimSpace(stdout.String())
	if ctx.Err() != nil {
		return s, fmt.Errorf("powershell: no answer within %s", timeout)
	}
	if err != nil {
		e := strings.TrimSpace(stderr.String() + "\n" + s)
		if len(e) > 600 {
			e = e[:600]
		}
		return s, fmt.Errorf("powershell: %w: %s", err, e)
	}
	return s, nil
}

// psQuotes are the characters PowerShell takes for a single quote: the ASCII one and the four typographic ones. Each
// ends a single-quoted text, and each stands for itself when it is doubled.
var psQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// quote is a PowerShell single-quoted literal.
func quote(s string) string { return "'" + psQuotes.Replace(s) + "'" }

// --- the capability -------------------------------------------------------------------------------------------------

var capabilityName = regexp.MustCompile(`^OpenSSH\.Server~~~~[0-9.]+$`)

func (winMachine) Capability() (string, string, error) {
	out, err := ps(psRead, `$c = Get-WindowsCapability -Online -Name 'OpenSSH.Server*' -ErrorAction Stop | Select-Object -First 1
if (-not $c) { 'none' } else { "$($c.Name)|$($c.State)" }`)
	if err != nil {
		return "", "", err
	}
	if out == "none" {
		return "", "", errors.New("this Windows offers no OpenSSH server capability (a managed update source?)")
	}
	name, state, _ := strings.Cut(lastLine(out), "|")
	if !capabilityName.MatchString(name) || state == "" {
		return "", "", fmt.Errorf("the capability reads as %q", out)
	}
	return name, state, nil
}

func capabilityScript(verb, name string) (string, error) {
	if !capabilityName.MatchString(name) {
		return "", fmt.Errorf("%q is not the OpenSSH server capability", name)
	}
	return fmt.Sprintf("%s-WindowsCapability -Online -Name %s -ErrorAction Stop | Out-Null", verb, quote(name)), nil
}

func (winMachine) AddCapability(name string) error {
	s, err := capabilityScript("Add", name)
	if err != nil {
		return err
	}
	if _, err = ps(psCapability, s); err != nil && strings.Contains(strings.ToLower(err.Error()), "0x800f0954") {
		return fmt.Errorf("%w (0x800f0954: the update source, a WSUS, offers no optional features)", err)
	}
	return err
}

func (winMachine) RemoveCapability(name string) error {
	s, err := capabilityScript("Remove", name)
	if err != nil {
		return err
	}
	_, err = ps(psCapability, s)
	return err
}

// --- firewall rules, by Name ----------------------------------------------------------------------------------------

func (winMachine) Rule(name string) (RuleState, error) {
	s, err := gate.RuleReadScript(name)
	if err != nil {
		return RuleState{}, err
	}
	out, err := ps(psRead, s)
	if err != nil {
		return RuleState{}, err
	}
	return parseRule(lastLine(out))
}

func parseRule(s string) (RuleState, error) {
	var raw struct {
		Exists  bool            `json:"exists"`
		Enabled bool            `json:"enabled"`
		Shape   string          `json:"shape"`
		Remote  json.RawMessage `json:"remote"`
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return RuleState{}, fmt.Errorf("rule reading %q: %w", s, err)
	}
	remote, err := gate.ParseRuleRemote(raw.Remote)
	if err != nil {
		return RuleState{}, err
	}
	return RuleState{Exists: raw.Exists, Enabled: raw.Enabled, Shape: raw.Shape, Remote: remote}, nil
}

func (winMachine) FirewallOff() ([]string, error) {
	out, err := ps(psRead, gate.FirewallOffScript)
	if err != nil {
		return nil, err
	}
	return parseFirewallOff(lastLine(out))
}

func parseFirewallOff(s string) ([]string, error) {
	var raw struct {
		Read int             `json:"read"`
		Off  json.RawMessage `json:"off"`
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, fmt.Errorf("the firewall's profiles read as %q: %w", s, err)
	}
	if raw.Read != 3 {
		return nil, fmt.Errorf("%d firewall profiles read, want 3 (domain, private, public)", raw.Read)
	}
	return gate.ParseNames(raw.Off)
}

func (winMachine) OtherPort22Rules() ([]string, error) {
	s, err := gate.OtherPort22Script(OpenSSHRule, gate.BlockRuleName)
	if err != nil {
		return nil, err
	}
	out, err := ps(psRead, s)
	if err != nil {
		return nil, err
	}
	return gate.ParseNames([]byte(lastLine(out)))
}

// ruleEnabledScript turns the rule name on or off.
func ruleEnabledScript(name string, enabled bool) string {
	state := "False"
	if enabled {
		state = "True"
	}
	return fmt.Sprintf("Set-NetFirewallRule -Name %s -Enabled %s -ErrorAction Stop", quote(name), state)
}

func (winMachine) SetRuleEnabled(name string, enabled bool) error {
	if _, err := gate.RuleReadScript(name); err != nil {
		return err
	}
	_, err := ps(psEffect, ruleEnabledScript(name, enabled))
	return err
}

// createBlockRuleScript makes the block rule, enabled.
func createBlockRuleScript() (string, error) { return gate.BlockRuleScript(BlockRemote, true) }

func (winMachine) CreateBlockRule() error {
	s, err := createBlockRuleScript()
	if err != nil {
		return err
	}
	_, err = ps(psEffect, s)
	return err
}

func (winMachine) RemoveRule(name string) error {
	if _, err := gate.RuleReadScript(name); err != nil {
		return err
	}
	_, err := ps(psEffect, fmt.Sprintf("Remove-NetFirewallRule -Name %s -ErrorAction Stop", quote(name)))
	return err
}

// --- the account ---------------------------------------------------------------------------------------------------

func (winMachine) User(name string) (string, bool, error) {
	host, err := windows.ComputerName()
	if err != nil {
		return "", false, err
	}
	sid, _, kind, err := windows.LookupSID("", host+`\`+name)
	if errors.Is(err, windows.ERROR_NONE_MAPPED) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if kind != windows.SidTypeUser {
		return "", false, fmt.Errorf("%s is not a user account (type %d)", name, kind)
	}
	return sid.String(), true, nil
}

// userInfo1 is USER_INFO_1.
type userInfo1 struct {
	Name        *uint16
	Password    *uint16
	PasswordAge uint32
	Priv        uint32
	HomeDir     *uint16
	Comment     *uint16
	Flags       uint32
	ScriptPath  *uint16
}

// randomPassword is the 43 characters of 32 random bytes in base64, plus one of each class Windows' complexity rule asks
// for. It lives in memory only and is overwritten after use.
func randomPassword() ([]uint16, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	s := base64.RawURLEncoding.EncodeToString(b) + "aA1!"
	for i := range b {
		b[i] = 0
	}
	return windows.UTF16FromString(s)
}

func zero(u []uint16) {
	for i := range u {
		u[i] = 0
	}
}

func (m winMachine) CreateSupportUser() (string, error) {
	pw, err := randomPassword()
	if err != nil {
		return "", err
	}
	defer zero(pw)
	name, _ := windows.UTF16PtrFromString(SupportUser)
	comment, _ := windows.UTF16PtrFromString("Jules Fernwartung: das Konto, mit dem sich Jules über SSH anmeldet.")
	ui := userInfo1{Name: name, Password: &pw[0], Priv: userPrivUser, Comment: comment, Flags: ufScript | ufDontExpire | ufCantChange}
	r, _, _ := procNetUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&ui)), 0)
	switch r {
	case 0:
	case nerrUserExists:
		// setup's own account from an earlier run: a new random password, kept nowhere either
		r, _, _ = procNetUserSetInfo.Call(0, uintptr(unsafe.Pointer(name)), 1003, uintptr(unsafe.Pointer(&struct{ p *uint16 }{&pw[0]})), 0)
		if r != 0 {
			return "", fmt.Errorf("NetUserSetInfo: %w", windows.Errno(r))
		}
	default:
		return "", fmt.Errorf("NetUserAdd: %w", windows.Errno(r))
	}
	sid, ok, err := m.User(SupportUser)
	if err != nil || !ok {
		return "", fmt.Errorf("%s after NetUserAdd: %v", SupportUser, err)
	}
	return sid, nil
}

func (winMachine) DeleteUser(name string) error {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	if r, _, _ := procNetUserDel.Call(0, uintptr(unsafe.Pointer(n))); r != 0 && r != nerrUserNotFound {
		return fmt.Errorf("NetUserDel: %w", windows.Errno(r))
	}
	return nil
}

func administratorsName() (string, error) {
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return "", err
	}
	name, _, _, err := sid.LookupAccount("")
	return name, err
}

func (winMachine) AddAdministrator(name string) error {
	group, err := administratorsName()
	if err != nil {
		return err
	}
	g, _ := windows.UTF16PtrFromString(group)
	host, err := windows.ComputerName()
	if err != nil {
		return err
	}
	member, _ := windows.UTF16PtrFromString(host + `\` + name)
	info := struct{ DomainAndName *uint16 }{member} // LOCALGROUP_MEMBERS_INFO_3
	if r, _, _ := procNetLocalGroupAddMembers.Call(0, uintptr(unsafe.Pointer(g)), 3, uintptr(unsafe.Pointer(&info)), 1); r != 0 && r != uintptr(windows.ERROR_MEMBER_IN_ALIAS) {
		return fmt.Errorf("NetLocalGroupAddMembers: %w", windows.Errno(r))
	}
	return nil
}

func (winMachine) IsAdministrator(sid string) (bool, error) {
	members, err := gate.AdminMemberSIDs()
	if err != nil {
		return false, err
	}
	for _, m := range members {
		if m == sid {
			return true, nil
		}
	}
	return false, nil
}

func (winMachine) SetHidden(name string, hidden bool) error {
	if !hidden {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, userListKey, registry.SET_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer k.Close()
		if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, userListKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetDWordValue(name, 0)
}

func (winMachine) Hidden(name string) (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, userListKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil && v == 0, err
}

// AccountName is the name sshd matches for the account: the plain name for a local account, domain\name otherwise.
func (winMachine) AccountName(sid string) (string, error) {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return "", err
	}
	name, domain, _, err := s.LookupAccount("")
	if err != nil {
		return "", err
	}
	host, err := windows.ComputerName()
	if err != nil {
		return "", err
	}
	if strings.EqualFold(domain, host) {
		return strings.ToLower(name), nil
	}
	return strings.ToLower(domain + `\` + name), nil
}

func (winMachine) DeleteProfile(sid string) error {
	if !accountSID.MatchString(sid) {
		return fmt.Errorf("%q is not an account SID", sid)
	}
	p, _ := windows.UTF16PtrFromString(sid)
	r, _, e := procDeleteProfileW.Call(uintptr(unsafe.Pointer(p)), 0, 0)
	if r != 0 {
		return nil
	}
	if errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%w: %v", ErrProfileInUse, e)
	}
	return fmt.Errorf("DeleteProfile: %w", e)
}

func (winMachine) ProfileExists(sid string) (bool, error) {
	if !accountSID.MatchString(sid) {
		return false, fmt.Errorf("%q is not an account SID", sid)
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, profileList+`\`+sid, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	k.Close()
	return true, nil
}

// --- %ProgramData%\ssh and sshd ------------------------------------------------------------------------------------

func sshDir() (string, error) {
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(pd, "ssh"), nil
}

func sshPath(name string) (string, error) {
	switch name {
	case SshdConfigFile, SupportKeysFile, AdminKeysFile:
	default:
		return "", fmt.Errorf("%q is not a file setup writes in %%ProgramData%%\\ssh", name)
	}
	dir, err := sshDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func (winMachine) SSHDir() ([]string, bool, error) {
	dir, err := sshDir()
	if err != nil {
		return nil, false, err
	}
	return dirNames(dir)
}

// dirNames lists what is in dir and whether dir is there.
func dirNames(dir string) ([]string, bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, true, nil
}

// exists reports whether something is at p, a link itself included.
func exists(p string) (bool, error) {
	_, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (winMachine) CheckSSHDir() error {
	dir, err := sshDir()
	if err != nil {
		return err
	}
	return elevate.CheckDir(dir, sshDirDepth)
}

func (winMachine) PrepareSSHDir() error {
	dir, err := sshDir()
	if err != nil {
		return err
	}
	if err := elevate.SecureDir(dir, sshDirSDDL); err != nil {
		return err
	}
	return elevate.CheckTree(dir, sshDirDepth)
}

func (winMachine) RemoveFromSSHDir(name string) error {
	dir, err := sshDir()
	if err != nil {
		return err
	}
	return removeAdminDir(dir, name)
}

func (winMachine) RemoveSSHDir() error {
	dir, err := sshDir()
	if err != nil {
		return err
	}
	return removeAdminDir(filepath.Dir(dir), filepath.Base(dir))
}

// removeAdminDir removes the entry name and everything in it from parent, through a handle on parent that no link inside can
// lead out of.
func removeAdminDir(parent, name string) error {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(name)
}

func (winMachine) SSHFile(name string) ([]byte, bool, error) {
	p, err := sshPath(name)
	if err != nil {
		return nil, false, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// writeAtomic writes b next to p and renames it into place; sddl, when set, is given to the new file first, so it
// never exists at p with another DACL. Both the bytes and the rename are on the disk when it returns: setup's record
// must survive a power cut in the step it announces.
func writeAtomic(p string, b []byte, sddl string) error {
	tmp := p + newSuffix
	if err := writeSynced(tmp, b); err != nil {
		os.Remove(tmp)
		return err
	}
	if sddl != "" {
		if err := setSDDL(tmp, sddl); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename to %s: %w", p, err)
	}
	return nil
}

// setSDDL gives the file at p the owner and the protected DACL of sddl.
func setSDDL(p, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner, nil, dacl, nil); err != nil {
		return fmt.Errorf("the owner and DACL of %s: %w", p, err)
	}
	return nil
}

// writeSynced writes b to a new or emptied file at p and flushes it to the disk.
func writeSynced(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (winMachine) WriteSSHFile(name string, b []byte, adminOnly bool) error {
	p, err := sshPath(name)
	if err != nil {
		return err
	}
	sddl := ""
	if adminOnly {
		sddl = adminOnlySDDL
	}
	return writeAtomic(p, b, sddl)
}

func (winMachine) RemoveSSHFile(name string) error {
	p, err := sshPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (winMachine) SSHFileACL(name string) (FileACL, error) {
	p, err := sshPath(name)
	if err != nil {
		return FileACL{}, err
	}
	return fileACL(p)
}

// fileACL reads who owns the file at p and who is granted access to it.
func fileACL(p string) (FileACL, error) {
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return FileACL{}, err
	}
	return aclOf(sd)
}

func aclOf(sd *windows.SECURITY_DESCRIPTOR) (FileACL, error) {
	var a FileACL
	owner, _, err := sd.Owner()
	if err != nil {
		return FileACL{}, err
	}
	a.Owner = owner.String()
	ctl, _, err := sd.Control()
	if err != nil {
		return FileACL{}, err
	}
	a.Protected = ctl&windows.SE_DACL_PROTECTED != 0
	dacl, _, err := sd.DACL()
	if err != nil {
		return FileACL{}, err
	}
	if dacl == nil {
		a.Grantees = []string{"S-1-1-0"} // a NULL DACL grants everyone everything
		return a, nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return FileACL{}, err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			a.Grantees = append(a.Grantees, fmt.Sprintf("ace-type-%d", ace.Header.AceType)) // refused by checkAdminACL
			continue
		}
		a.Grantees = append(a.Grantees, (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String())
	}
	return a, nil
}

func (winMachine) HostKeysExist() (bool, error) {
	p, err := sshPath(SshdConfigFile)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(p), HostKeyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// StockSshdConfig is the sshd_config Windows ships beside sshd.exe, the one sshd copies into place at its first start.
func (winMachine) StockSshdConfig() ([]byte, error) {
	exe, err := sshdExe()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(filepath.Dir(exe), "sshd_config_default"))
}

// MakeHostKeys runs ssh-keygen -A, which is what sshd's own first start runs, without the service and so without a
// port. Each file then gets the Administrators as its owner: ssh-keygen gives it to the person who runs it, and sshd
// refuses such a private key, as setup's own check of the folder refuses either half.
func (winMachine) MakeHostKeys() error {
	exe, err := sshdExe()
	if err != nil {
		return err
	}
	if _, err := runTool(filepath.Join(filepath.Dir(exe), "ssh-keygen.exe"), "-A"); err != nil {
		return err
	}
	dir, err := sshDir()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !hostKeyFile.MatchString(e.Name()) {
			continue
		}
		sddl := adminOnlySDDL
		if strings.HasSuffix(e.Name(), ".pub") {
			sddl = publicKeySDDL
		}
		if err := setSDDL(filepath.Join(dir, e.Name()), sddl); err != nil {
			return err
		}
	}
	return nil
}

func (winMachine) AdminGroupName() (string, error) {
	name, err := administratorsName()
	return strings.ToLower(name), err
}

// SshdProgram: Windows lets only administrators write below System32 and Program Files.
func (winMachine) SshdProgram() (string, bool, error) {
	exe, err := sshdExe()
	if err != nil {
		return "", false, err
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return "", false, err
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", false, err
	}
	return exe, below(sys, exe) || below(programs, exe), nil
}

// below reports whether p lies below dir, by its name.
func below(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// sshdExe is the sshd.exe the service runs, from the service's binary path, else System32\OpenSSH.
func sshdExe() (string, error) {
	var path string
	_ = withService(gate.SshdService, func(s *mgr.Service) error {
		c, err := s.Config()
		if err == nil {
			path = c.BinaryPathName
		}
		return err
	})
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, `"`) {
		if i := strings.Index(path[1:], `"`); i >= 0 {
			path = path[1 : 1+i]
		}
	} else if i := strings.Index(strings.ToLower(path), ".exe"); i >= 0 {
		path = path[:i+4]
	}
	if path == "" || !strings.EqualFold(filepath.Ext(path), ".exe") {
		sys, err := windows.GetSystemDirectory()
		if err != nil {
			return "", err
		}
		path = filepath.Join(sys, "OpenSSH", "sshd.exe")
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("sshd.exe: %w", err)
	}
	return path, nil
}

func runSshd(args ...string) (string, error) {
	exe, err := sshdExe()
	if err != nil {
		return "", err
	}
	return runTool(exe, args...)
}

// runTool runs one of OpenSSH's programs with a deadline and returns what it printed.
func runTool(exe string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sshdRun)
	defer cancel()
	cmd, done, err := winenv.Command(ctx, exe, args...)
	if err != nil {
		return "", err
	}
	defer done()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = drainWait
	out, err := cmd.CombinedOutput()
	what := filepath.Base(exe) + " " + strings.Join(args, " ")
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("%s: no answer within %s", what, sshdRun)
	}
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", what, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (winMachine) SshdTest() error {
	_, err := runSshd("-t")
	return err
}

// systemOut is where a command run as SYSTEM leaves its answer, in the gate's folder (SYSTEM and Administrators only).
const systemOut = "sshd-antwort.json"

// askSshdScript runs sshd -T as SYSTEM: a one-shot task in a folder of its own that only SYSTEM and the Administrators
// can open. sshd answers for another account to SYSTEM alone; asked by an administrator it ends with "unable to
// resolve user" as soon as its settings hold a Match Group line, and Windows' own settings do.
func askSshdScript(powershell, sshd, spec, out string) (string, error) {
	clear, err := deleteTaskFolderScript(SetupTaskFolder)
	if err != nil {
		return "", err
	}
	name, err := ownTaskFolder(SetupTaskFolder)
	if err != nil {
		return "", err
	}
	inner := psHead + fmt.Sprintf(`$o = (& %s -T -C %s 2>&1 | ForEach-Object { "$_" }) -join "`+"`n"+`"
$j = ConvertTo-Json -Compress -InputObject ([pscustomobject]@{ exit = $LASTEXITCODE; out = $o })
[IO.File]::WriteAllText(%[3]s + '.neu', $j)
[IO.File]::Move(%[3]s + '.neu', %[3]s)`, quote(sshd), quote(spec), quote(out))
	return clear + fmt.Sprintf(`$out = %s
Remove-Item -LiteralPath $out, ($out + '.neu') -Force -ErrorAction SilentlyContinue
%stry {
  $t = $s.NewTask(0)
  $t.Settings.DisallowStartIfOnBatteries = $false; $t.Settings.StopIfGoingOnBatteries = $false
  $t.Settings.ExecutionTimeLimit = 'PT1M'
  $a = $t.Actions.Create(0); $a.Path = %s; $a.Arguments = '-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand %s'
  $null = $d.RegisterTaskDefinition('sshd', $t, 6, 'S-1-5-18', $null, 5).Run($null)
  $until = (Get-Date).AddSeconds(60)
  while (-not (Test-Path -LiteralPath $out)) {
    if ((Get-Date) -gt $until) { throw 'the task that asks sshd gave no answer within 60 s' }
    Start-Sleep -Milliseconds 200
  }
  [IO.File]::ReadAllText($out)
} finally {
  Clear-TaskFolder $d; $s.GetFolder('\').DeleteFolder(%s, 0)
  Remove-Item -LiteralPath $out -Force -ErrorAction SilentlyContinue
}`, quote(out), makeTaskFolderScript(name), quote(powershell), EncodeCommand(inner), quote(name)), nil
}

func (m winMachine) SshdEffective(user, addr string) (Effective, error) {
	if err := CheckSSHUserName(user); err != nil {
		return nil, err
	}
	if net.ParseIP(addr) == nil {
		return nil, fmt.Errorf("%q is not an address", addr)
	}
	sshd, err := sshdExe()
	if err != nil {
		return nil, err
	}
	powershell, err := m.PowerShell()
	if err != nil {
		return nil, err
	}
	out, err := gatePath(systemOut)
	if err != nil {
		return nil, err
	}
	spec := "user=" + user + ",host=" + addr + ",addr=" + addr
	script, err := askSshdScript(powershell, sshd, spec, out)
	if err != nil {
		return nil, err
	}
	raw, err := ps(psEffect, script)
	if err != nil {
		return nil, fmt.Errorf("sshd -T -C %s: %w", spec, err)
	}
	return parseSshdAnswer(spec, lastLine(raw))
}

func parseSshdAnswer(spec, raw string) (Effective, error) {
	var a struct {
		Exit *int   `json:"exit"`
		Out  string `json:"out"`
	}
	if err := json.Unmarshal([]byte(raw), &a); err != nil || a.Exit == nil {
		return nil, fmt.Errorf("sshd -T -C %s: the answer reads as %q (%v)", spec, raw, err)
	}
	if *a.Exit != 0 {
		return nil, fmt.Errorf("sshd -T -C %s: exit %d: %s", spec, *a.Exit, strings.TrimSpace(a.Out))
	}
	return ParseEffective(a.Out), nil
}

// --- services ------------------------------------------------------------------------------------------------------

func withService(name string, f func(s *mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return err
	}
	defer s.Close()
	return f(s)
}

func (winMachine) Service(name string) (ServiceState, error) {
	var st ServiceState
	err := withService(name, func(s *mgr.Service) error {
		c, err := s.Config()
		if err != nil {
			return err
		}
		q, err := s.Query()
		if err != nil {
			return err
		}
		st = ServiceState{Exists: true, Running: q.State == svc.Running || q.State == svc.StartPending,
			StartType: gate.StartTypeName(c.StartType), Deps: c.Dependencies}
		return nil
	})
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return ServiceState{}, nil
	}
	return st, err
}

func waitState(s *mgr.Service, want svc.State) error {
	deadline := time.Now().Add(serviceWait)
	for {
		q, err := s.Query()
		if err == nil && q.State == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("state %d after %s, want %d (%v)", q.State, serviceWait, want, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (winMachine) StartService(name string) error {
	return withService(name, func(s *mgr.Service) error {
		if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		return waitState(s, svc.Running)
	})
}

func (winMachine) StopService(name string) error {
	return withService(name, func(s *mgr.Service) error {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
		return waitState(s, svc.Stopped)
	})
}

var startTypes = map[string]uint32{"manual": mgr.StartManual, "automatic": mgr.StartAutomatic, "disabled": mgr.StartDisabled}

func (winMachine) SetSshdStart(startType string, deps []string) error {
	t, ok := startTypes[startType]
	if !ok {
		return fmt.Errorf("start type %q", startType)
	}
	block, err := dependencyBlock(deps)
	if err != nil {
		return err
	}
	return withService(gate.SshdService, func(s *mgr.Service) error {
		return windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, t, windows.SERVICE_NO_CHANGE,
			nil, nil, nil, &block[0], nil, nil, nil)
	})
}

// dependencyBlock is a service's dependency list as ChangeServiceConfig takes it: each name ended by a zero, the list by
// one more. An empty list is an empty text, not NULL: NULL keeps the old list, which is what mgr's UpdateConfig passes.
func dependencyBlock(deps []string) ([]uint16, error) {
	if len(deps) == 0 {
		return []uint16{0, 0}, nil
	}
	var u []uint16
	for _, d := range deps {
		if d == "" || strings.ContainsRune(d, 0) {
			return nil, fmt.Errorf("dependency %q", d)
		}
		u = append(u, windows.StringToUTF16(d)...)
	}
	return append(u, 0), nil
}

func (winMachine) CreateGateService(exe string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	cfg := mgr.Config{DisplayName: "Jules Fernwartung", Description: "Hält den Zugang für die Fernwartung zu, bis sie ihn freigibt, und zeigt ihr jede Verbindung.",
		StartType: mgr.StartAutomatic, ServiceStartName: "LocalSystem", ErrorControl: mgr.ErrorNormal}
	s, err := m.OpenService(gate.ServiceName)
	if err == nil {
		c, err := s.Config()
		if err == nil {
			c.BinaryPathName = `"` + exe + `" gate run`
			c.StartType, c.ServiceStartName, c.DisplayName, c.Description = cfg.StartType, cfg.ServiceStartName, cfg.DisplayName, cfg.Description
			err = s.UpdateConfig(c)
		}
		if err != nil {
			s.Close()
			return err
		}
	} else if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		if s, err = m.CreateService(gate.ServiceName, exe, cfg, "gate", "run"); err != nil {
			return err
		}
	} else {
		return err
	}
	defer s.Close()
	restart := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: 5 * time.Second}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{restart, restart, restart}, 60); err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	// the gate stops itself with a non-zero exit when its pipe fails; the manager restarts it then too
	return s.SetRecoveryActionsOnNonCrashFailures(true)
}

func (winMachine) DeleteService(name string) error {
	err := withService(name, func(s *mgr.Service) error { return s.Delete() })
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) || errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return nil
	}
	return err
}

// --- the SSH shell -------------------------------------------------------------------------------------------------

func (winMachine) DefaultShell() (string, bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, openSSHKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer k.Close()
	v, _, err := k.GetStringValue("DefaultShell")
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (winMachine) SetDefaultShell(value string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, openSSHKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("DefaultShell", value)
}

func (winMachine) ClearDefaultShell() error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, openSSHKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue("DefaultShell"); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (winMachine) ShellPath() (string, error) {
	pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	p7 := filepath.Join(pf, "PowerShell", "7", "pwsh.exe")
	if fi, err := os.Lstat(p7); err == nil && fi.Mode().IsRegular() {
		return p7, nil
	}
	return winMachine{}.PowerShell()
}

func (winMachine) PowerShell() (string, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe"), nil
}

// --- the gate's files ----------------------------------------------------------------------------------------------

func (winMachine) InstalledExe() (string, error) {
	pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	p := filepath.Join(pf, "Jules Solutions", "jules-installer.exe")
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("the installed program %s: %v", p, err)
	}
	return p, nil
}

func (winMachine) PrepareGateDir() error {
	dir, err := gate.Dir()
	if err != nil {
		return err
	}
	for _, d := range []string{dir, filepath.Join(dir, baselineDir)} {
		if err := elevate.SecureDir(d, gateDirSDDL); err != nil {
			return err
		}
	}
	return elevate.CheckTree(dir, 2)
}

func gatePath(name string) (string, error) {
	clean := filepath.Clean(name)
	if name == "" || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") || strings.ContainsAny(name, ":/") {
		return "", fmt.Errorf("%q is not a file in the gate's folder", name)
	}
	dir, err := gate.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, clean), nil
}

func (winMachine) GateFile(name string) ([]byte, bool, error) {
	p, err := gatePath(name)
	if err != nil {
		return nil, false, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

func (winMachine) WriteGateFile(name string, b []byte) error {
	p, err := gatePath(name)
	if err != nil {
		return err
	}
	return writeAtomic(p, b, "")
}

func (winMachine) GateDirExists() (bool, error) {
	dir, err := gate.Dir()
	if err != nil {
		return false, err
	}
	return exists(dir)
}

func (winMachine) RemoveGateDir() error {
	dir, err := gate.Dir()
	if err != nil {
		return err
	}
	return removeAdminDir(filepath.Dir(dir), filepath.Base(dir))
}

func (winMachine) ClearRuns() error {
	data, err := elevate.DefaultDataDir()
	if err != nil {
		return err
	}
	return clearDir(filepath.Join(data, "runs"))
}

// clearDir removes what is in dir and leaves dir; a missing dir is empty.
func clearDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		errs = append(errs, root.RemoveAll(e.Name()))
	}
	return errors.Join(errs...)
}

// --- scheduled tasks -----------------------------------------------------------------------------------------------

// taskPath is a folder in Register-ScheduledTask's form: "\" or "\Name\".
func taskPath(folder string) (string, error) {
	if folder == `\` {
		return folder, nil
	}
	if !strings.HasPrefix(folder, `\`) || strings.ContainsAny(folder[1:], `\'"`) || len(folder) < 2 {
		return "", fmt.Errorf("%q is not a task folder setup uses", folder)
	}
	return folder + `\`, nil
}

func taskName(name string) error {
	if name == "" || strings.ContainsAny(name, `\/`) || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return fmt.Errorf("%q is not a task name setup uses", name)
	}
	return nil
}

func (winMachine) RegisterTask(folder, name, xml string) error {
	tp, err := taskPath(folder)
	if err != nil {
		return err
	}
	if err := taskName(name); err != nil {
		return err
	}
	_, err = ps(psEffect, fmt.Sprintf("Register-ScheduledTask -TaskPath %s -TaskName %s -Xml %s -Force -ErrorAction Stop | Out-Null", quote(tp), quote(name), quote(xml)))
	return err
}

// ownTaskFolder: a folder directly below the root, never the root itself.
func ownTaskFolder(folder string) (string, error) {
	if _, err := taskPath(folder); err != nil {
		return "", err
	}
	name := strings.TrimPrefix(folder, `\`)
	if name == "" || strings.Contains(name, `\`) {
		return "", fmt.Errorf("%q is not a task folder setup owns", folder)
	}
	return name, nil
}

// openTaskFolder opens the folder as $f, or leaves $f empty when Windows says that it is not there (0x80070002,
// 0x80070003). Any other error ends the script: a scheduler that cannot be read is not an empty one.
const openTaskFolder = `$ErrorActionPreference = 'Stop'
$s = New-Object -ComObject Schedule.Service; $s.Connect()
$f = $null
try { $f = $s.GetFolder(%s) } catch { if (@(-2147024894, -2147024893) -notcontains $_.Exception.HResult) { throw } }
`

// clearTaskFolder removes the folder with every task and folder in it. The names stay inside PowerShell, as values: a
// signed-in user can plant a task there under any name.
const clearTaskFolder = `function Clear-TaskFolder($d) {
  foreach ($t in @($d.GetTasks(1))) { $d.DeleteTask($t.Name, 0) }
  foreach ($c in @($d.GetFolders(0))) { Clear-TaskFolder $c; $d.DeleteFolder($c.Name, 0) }
}
if ($f) { Clear-TaskFolder $f; $s.GetFolder('\').DeleteFolder(%s, 0) }
`

func deleteTaskFolderScript(folder string) (string, error) {
	name, err := ownTaskFolder(folder)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(openTaskFolder, quote(folder)) + fmt.Sprintf(clearTaskFolder, quote(name)), nil
}

func (winMachine) DeleteTaskFolder(folder string) error {
	script, err := deleteTaskFolderScript(folder)
	if err != nil {
		return err
	}
	_, err = ps(psEffect, script)
	return err
}

// PrepareTaskFolder makes the folder anew with a DACL that lets only SYSTEM and the Administrators in. CreateFolder
// fails on a folder that exists, so one that someone else made in between is never taken for setup's.
func (winMachine) PrepareTaskFolder(folder string) error {
	script, err := deleteTaskFolderScript(folder)
	if err != nil {
		return err
	}
	name, err := ownTaskFolder(folder)
	if err != nil {
		return err
	}
	_, err = ps(psEffect, script+makeTaskFolderScript(name))
	return err
}

// makeTaskFolderScript makes a task folder that is not there, as $d, and reads its owner back.
func makeTaskFolderScript(name string) string {
	return fmt.Sprintf(`$d = $s.GetFolder('\').CreateFolder(%s, %s)
$owner = $d.GetSecurityDescriptor(1)
if ($owner -ne 'O:BA') { throw "the new task folder's owner reads back as $owner, not as the Administrators" }
`, quote(name), quote(taskFolderSDDL))
}

func (winMachine) Tasks(folder string) ([]string, bool, error) {
	if _, err := ownTaskFolder(folder); err != nil {
		return nil, false, err
	}
	out, err := ps(psRead, fmt.Sprintf(openTaskFolder, quote(folder))+`$n = @(); if ($f) { $n = @($f.GetTasks(1) | ForEach-Object { $_.Name }) }
[pscustomobject]@{ exists = [bool]$f; names = $n } | ConvertTo-Json -Compress`)
	if err != nil {
		return nil, false, err
	}
	var v struct {
		Exists bool            `json:"exists"`
		Names  json.RawMessage `json:"names"`
	}
	if err := json.Unmarshal([]byte(lastLine(out)), &v); err != nil {
		return nil, false, fmt.Errorf("the tasks in %s read as %q: %w", folder, out, err)
	}
	names, err := gate.ParseNames(v.Names)
	return names, v.Exists, err
}

func (winMachine) TaskExists(folder, name string) (bool, error) {
	tp, err := taskPath(folder)
	if err != nil {
		return false, err
	}
	if err := taskName(name); err != nil {
		return false, err
	}
	out, err := ps(psRead, fmt.Sprintf(`try { $null = Get-ScheduledTask -TaskPath %s -TaskName %s -ErrorAction Stop; 'True' } catch {
  if ($_.CategoryInfo.Category -ne 'ObjectNotFound') { throw }
  'False'
}`, quote(tp), quote(name)))
	if err != nil {
		return false, err
	}
	switch l := lastLine(out); l {
	case "True", "False":
		return l == "True", nil
	default:
		return false, fmt.Errorf("the task %s reads as %q", name, out)
	}
}

// --- the Start-menu entry ------------------------------------------------------------------------------------------

func shortcutPath() (string, error) {
	p, err := windows.KnownFolderPath(windows.FOLDERID_CommonPrograms, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(p, shortcutName), nil
}

func (winMachine) CreateShortcut(target, args string) error {
	p, err := shortcutPath()
	if err != nil {
		return err
	}
	return writeShortcut(p, target, args)
}

// writeShortcut writes the entry at p: target with args, its folder as the working folder, its icon, and the window
// state ShortcutShowCmd (WScript.Shell WindowStyle, stored as the link header's ShowCommand).
func writeShortcut(p, target, args string) error {
	_, err := ps(psEffect, fmt.Sprintf(`$l = (New-Object -ComObject WScript.Shell).CreateShortcut(%s)
$l.TargetPath = %s; $l.Arguments = %s; $l.WorkingDirectory = %s; $l.IconLocation = %s; $l.WindowStyle = %d
$l.Description = 'Jules Fernwartung: hereinlassen, sperren, Verlauf, entfernen'
$l.Save()`, quote(p), quote(target), quote(args), quote(filepath.Dir(target)), quote(target+",0"), ShortcutShowCmd))
	return err
}

func (winMachine) Shortcut() (ShortcutState, error) {
	p, err := shortcutPath()
	if err != nil {
		return ShortcutState{}, err
	}
	return readShortcut(p)
}

// readShortcut reads the entry at p back; Exists is false when there is none.
func readShortcut(p string) (ShortcutState, error) {
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return ShortcutState{}, nil
	} else if err != nil {
		return ShortcutState{}, err
	}
	out, err := ps(psRead, fmt.Sprintf(`$l = (New-Object -ComObject WScript.Shell).CreateShortcut(%s)
[pscustomobject]@{ target = $l.TargetPath; args = $l.Arguments; show = [int]$l.WindowStyle } | ConvertTo-Json -Compress`, quote(p)))
	if err != nil {
		return ShortcutState{Exists: true}, err
	}
	var v struct {
		Target, Args string
		Show         int
	}
	if err := json.Unmarshal([]byte(lastLine(out)), &v); err != nil {
		return ShortcutState{Exists: true}, fmt.Errorf("the Start-menu entry reads as %q: %w", out, err)
	}
	return ShortcutState{Exists: true, Target: v.Target, Args: v.Args, ShowCmd: v.Show}, nil
}

func (winMachine) RemoveShortcut() error {
	p, err := shortcutPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// --- the gate itself -----------------------------------------------------------------------------------------------

const pipeWait = 10 * time.Second

// SetEventChannel: wevtutil from System32, with a deadline.
func (winMachine) SetEventChannel(on bool) error {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), psRead)
	defer cancel()
	cmd, done, err := winenv.Command(ctx, filepath.Join(sys, "wevtutil.exe"), "sl", gate.OpenSSHChannel, fmt.Sprintf("/e:%t", on))
	if err != nil {
		return err
	}
	defer done()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = drainWait
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("wevtutil sl %s: %w: %s", gate.OpenSSHChannel, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (winMachine) EventChannel() (bool, error)                  { return gate.EventChannelEnabled() }
func (winMachine) Observe(exe string) (gate.Fingerprint, error) { return gate.ObserveAs(exe) }
func (winMachine) GateStatus() (gate.Response, error)           { return gate.Ask(gate.CmdStatus, pipeWait) }
func (winMachine) GateRemove() (gate.Response, error)           { return gate.Ask(gate.CmdRemove, pipeWait) }
func (winMachine) SupportProcesses() (int, error)               { return gate.SupportProcessCount() }
func (winMachine) EndSupportProcesses() error                   { return gate.EndSupportProcessesByName() }

// --- her files -----------------------------------------------------------------------------------------------------

func isReparse(fi os.FileInfo) bool {
	d, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// RemoveHerFiles works through a handle on the profile folder (os.Root): no link on the way, or put there while it
// runs, leads out of the profile, and nothing is asked of Windows by a path it would look up later.
func (winMachine) RemoveHerFiles(profile string) (HerFiles, error) {
	if !filepath.IsAbs(profile) {
		return HerFiles{}, fmt.Errorf("%q is not a profile folder", profile)
	}
	fi, err := os.Lstat(profile)
	if errors.Is(err, fs.ErrNotExist) {
		return HerFiles{}, nil
	}
	if err != nil {
		return HerFiles{}, err
	}
	if isReparse(fi) || !fi.IsDir() {
		return HerFiles{}, fmt.Errorf("the profile folder %s is a link or not a folder: nothing under it is touched", profile)
	}
	root, err := os.OpenRoot(profile)
	if err != nil {
		return HerFiles{}, err
	}
	defer root.Close()
	rel := filepath.Join(HerGateDirParts...)
	if _, err := root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
		return HerFiles{}, nil
	} else if err != nil {
		return HerFiles{}, fmt.Errorf("%s in %s: %w", rel, profile, err)
	}
	err = root.RemoveAll(rel)
	switch {
	case err == nil:
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION),
		errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_DIR_NOT_EMPTY):
		return HerFiles{Found: true, InUse: true}, nil
	default:
		return HerFiles{Found: true}, fmt.Errorf("%s in %s: %w", rel, profile, err)
	}
	if _, err := root.Lstat(rel); !errors.Is(err, fs.ErrNotExist) {
		return HerFiles{Found: true}, fmt.Errorf("%s in %s is still there (%v)", rel, profile, err)
	}
	return HerFiles{Found: true}, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}
