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
	"os"
	"os/exec"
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
	gateDirSDDL      = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	shortcutName     = "Jules Fernwartung.lnk"
)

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
	cmd := exec.CommandContext(ctx, exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand",
		EncodeCommand("$ProgressPreference = 'SilentlyContinue'\n"+script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = time.Second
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

// quote is a PowerShell single-quoted literal.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// --- the capability -------------------------------------------------------------------------------------------------

var capabilityName = regexp.MustCompile(`^OpenSSH\.Server~~~~[0-9.]+$`)

func (winMachine) Capability() (string, bool, error) {
	out, err := ps(psRead, `$c = Get-WindowsCapability -Online -Name 'OpenSSH.Server*' -ErrorAction Stop | Select-Object -First 1
if (-not $c) { 'none' } else { "$($c.Name)|$($c.State)" }`)
	if err != nil {
		return "", false, err
	}
	if out == "none" {
		return "", false, errors.New("this Windows offers no OpenSSH server capability (a managed update source?)")
	}
	name, state, _ := strings.Cut(lastLine(out), "|")
	if !capabilityName.MatchString(name) {
		return "", false, fmt.Errorf("the capability reads as %q", out)
	}
	return name, state == "Installed", nil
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

func (winMachine) SetRuleEnabled(name string, enabled bool) error {
	if _, err := gate.RuleReadScript(name); err != nil {
		return err
	}
	state := "False"
	if enabled {
		state = "True"
	}
	_, err := ps(psEffect, fmt.Sprintf("Set-NetFirewallRule -Name %s -Enabled %s -ErrorAction Stop", quote(name), state))
	return err
}

func (winMachine) CreateBlockRule() error {
	s, err := gate.BlockRuleScript(BlockRemote, true)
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

// randomPassword is 48 characters from 32 random bytes, plus one of each class Windows' complexity rule asks for. It
// lives in memory only and is overwritten after use.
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

func sshPath(name string) (string, error) {
	switch name {
	case SshdConfigFile, SupportKeysFile, AdminKeysFile:
	default:
		return "", fmt.Errorf("%q is not a file setup writes in %%ProgramData%%\\ssh", name)
	}
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(pd, "ssh", name), nil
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
// never exists at p with another DACL.
func writeAtomic(p string, b []byte, sddl string) error {
	tmp := p + ".jules-new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if sddl != "" {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err == nil {
			var owner *windows.SID
			var dacl *windows.ACL
			if owner, _, err = sd.Owner(); err == nil {
				if dacl, _, err = sd.DACL(); err == nil {
					err = windows.SetNamedSecurityInfo(tmp, windows.SE_FILE_OBJECT,
						windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
						owner, nil, dacl, nil)
				}
			}
		}
		if err != nil {
			os.Remove(tmp)
			return fmt.Errorf("the DACL of %s: %w", p, err)
		}
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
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
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return FileACL{}, err
	}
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
	_, err = os.Stat(filepath.Join(filepath.Dir(p), "ssh_host_ed25519_key"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (winMachine) AdminGroupName() (string, error) {
	name, err := administratorsName()
	return strings.ToLower(name), err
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
	ctx, cancel := context.WithTimeout(context.Background(), sshdRun)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("sshd %s: no answer within %s", strings.Join(args, " "), sshdRun)
	}
	if err != nil {
		return string(out), fmt.Errorf("sshd %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (winMachine) SshdTest() error {
	_, err := runSshd("-t")
	return err
}

var sshUserName = regexp.MustCompile(`^[A-Za-z0-9._\\\-]+$`)

func (winMachine) SshdEffective(user string) (Effective, error) {
	if !sshUserName.MatchString(user) {
		return nil, fmt.Errorf("%q is not a user name sshd -T can take", user)
	}
	out, err := runSshd("-T", "-C", "user="+user+",host=localhost,addr=127.0.0.1")
	if err != nil {
		return nil, err
	}
	return ParseEffective(out), nil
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
	// mgr's UpdateConfig passes an empty list as NULL, which keeps the old one; ChangeServiceConfig needs an empty
	// string block to clear the dependencies, so the call is made here with an explicit block.
	block := []uint16{0, 0}
	if len(deps) > 0 {
		var u []uint16
		for _, d := range deps {
			if d == "" || strings.ContainsRune(d, 0) {
				return fmt.Errorf("dependency %q", d)
			}
			u = append(u, windows.StringToUTF16(d)...)
		}
		block = append(u, 0)
	}
	return withService(gate.SshdService, func(s *mgr.Service) error {
		return windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, t, windows.SERVICE_NO_CHANGE,
			nil, nil, nil, &block[0], nil, nil, nil)
	})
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

func (winMachine) RenameGateFile(from, to string) error {
	a, err := gatePath(from)
	if err != nil {
		return err
	}
	b, err := gatePath(to)
	if err != nil {
		return err
	}
	return os.Rename(a, b)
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
	if name == "" || strings.ContainsAny(name, `\/'"`) {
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

func (winMachine) Tasks(folder string) ([]string, error) {
	tp, err := taskPath(folder)
	if err != nil {
		return nil, err
	}
	out, err := ps(psRead, fmt.Sprintf("ConvertTo-Json -Compress -InputObject @(Get-ScheduledTask -TaskPath %s -ErrorAction SilentlyContinue | ForEach-Object { $_.TaskName })", quote(tp)))
	if err != nil {
		return nil, err
	}
	return gate.ParseRuleRemote([]byte(lastLine(out)))
}

func (winMachine) DeleteTask(folder, name string) error {
	tp, err := taskPath(folder)
	if err != nil {
		return err
	}
	if err := taskName(name); err != nil {
		return err
	}
	_, err = ps(psEffect, fmt.Sprintf("Unregister-ScheduledTask -TaskPath %s -TaskName %s -Confirm:$false -ErrorAction Stop", quote(tp), quote(name)))
	return err
}

func (winMachine) DeleteTaskFolder(folder string) error {
	if _, err := taskPath(folder); err != nil || folder == `\` {
		return fmt.Errorf("%q is not a task folder setup may delete", folder)
	}
	_, err := ps(psEffect, fmt.Sprintf(`$s = New-Object -ComObject Schedule.Service; $s.Connect()
$f = $null; try { $f = $s.GetFolder(%s) } catch { }
if ($f) { $s.GetFolder('\').DeleteFolder(%s, 0) }`, quote(folder), quote(strings.TrimPrefix(folder, `\`))))
	return err
}

func (winMachine) TaskExists(folder, name string) (bool, error) {
	tp, err := taskPath(folder)
	if err != nil {
		return false, err
	}
	if err := taskName(name); err != nil {
		return false, err
	}
	out, err := ps(psRead, fmt.Sprintf("[bool](Get-ScheduledTask -TaskPath %s -TaskName %s -ErrorAction SilentlyContinue)", quote(tp), quote(name)))
	if err != nil {
		return false, err
	}
	return lastLine(out) == "True", nil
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

// EnableEventChannel: wevtutil from System32, with a deadline.
func (winMachine) EnableEventChannel() error {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), psRead)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(sys, "wevtutil.exe"), "sl", gate.OpenSSHChannel, "/e:true")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("wevtutil sl %s: %w: %s", gate.OpenSSHChannel, err, strings.TrimSpace(string(out)))
	}
	return nil
}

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

func (winMachine) HerGateDir(profile string) (string, bool, error) {
	if !filepath.IsAbs(profile) {
		return "", false, fmt.Errorf("%q is not a profile folder", profile)
	}
	p := filepath.Clean(profile)
	for i, part := range HerGateDirParts {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.Join(append([]string{filepath.Clean(profile)}, HerGateDirParts...)...), false, nil
		}
		if err != nil {
			return "", false, err
		}
		if i == len(HerGateDirParts)-1 {
			break // the gate folder itself may be a link: RemoveTree removes the link, never what it points to
		}
		if isReparse(fi) || !fi.IsDir() {
			return "", false, fmt.Errorf("%s is a link or not a folder: nothing under it is touched", p)
		}
	}
	return p, true, nil
}

func (winMachine) RemoveTree(dir string) ([]string, error) {
	suffix := strings.ToLower(`\` + filepath.Join(HerGateDirParts...))
	if !filepath.IsAbs(dir) || !strings.HasSuffix(strings.ToLower(filepath.Clean(dir)), suffix) {
		return nil, fmt.Errorf("%q is not a folder the gate's parts write to", dir)
	}
	var pending []string
	return pending, removeEntry(dir, &pending)
}

// removeEntry removes p, and first what is in it unless p is a link; what is in use is marked for deletion at the
// next boot and appended to pending.
func removeEntry(p string, pending *[]string) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.IsDir() && !isReparse(fi) {
		entries, err := os.ReadDir(p)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := removeEntry(filepath.Join(p, e.Name()), pending); err != nil {
				return err
			}
		}
	}
	err = os.Remove(p)
	if err != nil && errors.Is(err, windows.ERROR_ACCESS_DENIED) && fi.Mode().Perm()&0o200 == 0 {
		if os.Chmod(p, 0o600) == nil { // a read-only file
			err = os.Remove(p)
		}
	}
	switch {
	case err == nil || errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION),
		errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_DIR_NOT_EMPTY):
		name, perr := windows.UTF16PtrFromString(p)
		if perr != nil {
			return perr
		}
		if merr := windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); merr != nil {
			return fmt.Errorf("%s is in use (%v) and could not be marked for deletion at the next boot: %w", p, err, merr)
		}
		*pending = append(*pending, p)
		return nil
	default:
		return err
	}
}

func (winMachine) DeletesAtBoot() ([]string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	v, _, err := k.GetStringsValue("PendingFileRenameOperations")
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for i := 0; i+1 < len(v); i += 2 { // pairs of source and target; an empty target is a deletion
		if v[i+1] == "" {
			out = append(out, strings.TrimPrefix(v[i], `\??\`))
		}
	}
	return out, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}
