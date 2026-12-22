package support

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

const (
	herSID  = "S-1-5-21-1111111111-2222222222-3333333333-1001"
	herName = "anna"
)

// stockSshdConfig is the head of Windows' sshd_config_default (Win32-OpenSSH 9.5): global lines, a Subsystem line,
// and the administrators' Match block at the end.
const stockSshdConfig = "# This is the sshd server system-wide configuration file.\r\n" +
	"#Port 22\r\n" +
	"AuthorizedKeysFile\t.ssh/authorized_keys\r\n" +
	"#PasswordAuthentication yes\r\n" +
	"Subsystem\tsftp\tsftp-server.exe\r\n" +
	"\r\n" +
	"Match Group administrators\r\n" +
	"       AuthorizedKeysFile __PROGRAMDATA__/ssh/administrators_authorized_keys\r\n"

// testKeyBlob is a freshly generated ed25519 public key in the authorized_keys blob form: never Jules's key.
func testKeyBlob(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, part := range [][]byte{[]byte("ssh-ed25519"), pub} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(part)))
		b = append(b, part...)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// fake is the machine in memory. Every method records its call ("Method arg"); fail makes a call return an error, lie
// makes an effect return nil without changing anything, so the read-back must notice. cutAt turns the power off
// before the n-th call, failAt makes the n-th call fail once.
type fake struct {
	t      *testing.T
	calls  []string
	fail   map[string]error
	lie    map[string]bool
	cutAt  int
	failAt int

	capName      string
	capState     string // Windows' own words; notInstalled when OpenSSH is not there
	removedState string // the state after an uninstall: notInstalled, or CapUninstallPending
	rules        map[string]RuleState
	firewallOff  []string
	otherRules   []string          // display names of other rules that allow port 22
	users        map[string]string // name -> SID
	nextRID      int
	admins       map[string]bool
	hidden       map[string]bool
	profiles     map[string]bool
	profileInUse bool
	sshDir       bool
	sshDirErr    error // why %ProgramData%\ssh cannot be trusted
	sshFiles     map[string][]byte
	acls         map[string]FileACL
	sshdTestErr  error
	effective    func(user, addr string, e Effective) // changes what sshd -T answers
	services     map[string]ServiceState
	shell        *string
	gateDir      bool
	gateFiles    map[string][]byte
	runs         []string                     // the results of earlier elevated runs
	tasks        map[string]map[string]string // folder -> name -> xml
	loose        map[string]bool              // task folders an ordinary user made
	shortcut     *ShortcutState
	procs        int
	exe          string
	sshdAt       string // the program of her own sshd, "" for Windows' own place
	channelOff   bool   // OpenSSH/Operational disabled
	key          string // the support key blob setup runs with, generated once per fake
	asked        int    // how often the running gate was asked since its start: its watch is healthy from the second time
	granted      bool   // the running gate has opened
	keygens      int    // how often ssh-keygen ran: each run has temporary names of its own

	herFiles map[string][]string // profile -> files in her gate folder
	herInUse map[string]bool     // profiles whose window is open
	herLink  map[string]bool     // profiles with a link on the way
}

const (
	notInstalled = "NotPresent"
	hostKeyFile1 = HostKeyFile
)

func newFake(t *testing.T) *fake {
	return &fake{
		t: t, fail: map[string]error{}, lie: map[string]bool{},
		capName: "OpenSSH.Server~~~~0.0.1.0", capState: notInstalled, removedState: notInstalled,
		rules: map[string]RuleState{}, users: map[string]string{herName: herSID},
		nextRID: 1002, admins: map[string]bool{herSID: true}, hidden: map[string]bool{}, profiles: map[string]bool{herSID: true},
		sshFiles: map[string][]byte{}, acls: map[string]FileACL{}, services: map[string]ServiceState{},
		gateFiles: map[string][]byte{}, tasks: map[string]map[string]string{}, loose: map[string]bool{}, exe: `C:\Program Files\Jules Solutions\jules-installer.exe`,
		key: testKeyBlob(t), herFiles: map[string][]string{}, herInUse: map[string]bool{}, herLink: map[string]bool{},
	}
}

// ownOpenSSH is a PC that had OpenSSH before: installed, stopped, with its own settings, keys, shell and rule.
func ownOpenSSH(t *testing.T) *fake {
	f := newFake(t)
	f.capState = CapInstalled
	f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "manual", Deps: []string{"Tcpip"}}
	f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: true}
	f.sshDir = true
	f.sshFiles[SshdConfigFile] = []byte(strings.Replace(stockSshdConfig, "Subsystem", "AllowUsers anna\r\nSubsystem", 1))
	f.sshFiles[hostKeyFile1] = []byte("her host key")
	f.sshFiles[AdminKeysFile] = []byte("ssh-ed25519 AAAA her-own\r\n")
	f.sshFiles["logs"], f.sshFiles["sshd.pid"] = nil, nil
	shell := `C:\Windows\System32\cmd.exe`
	f.shell = &shell
	f.channelOff = true
	return f
}

// unusedOpenSSH is a PC whose OpenSSH was installed and never started: no folder, no settings, no keys.
func unusedOpenSSH(t *testing.T) *fake {
	f := newFake(t)
	f.capState = CapInstalled
	f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "manual", Deps: []string{"Tcpip"}}
	f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: true}
	return f
}

// state is everything on the machine that setup or the removal may change, as one text.
func (f *fake) state() string {
	shell := "unset"
	if f.shell != nil {
		shell = *f.shell
	}
	files := map[string]string{}
	for n, b := range f.sshFiles {
		files[n] = string(b)
	}
	gateFiles := map[string]string{}
	for n, b := range f.gateFiles {
		gateFiles[n] = string(b)
	}
	return fmt.Sprintf("capability %s\nrules %+v\nusers %v\nadmins %v\nhidden %v\nprofiles %v\nssh %v %q\nservices %+v\nshell %s\ngate %v %q\ntasks %v\nshortcut %v\nprocesses %d\nchannel off %v\nher files %v",
		f.capState, f.rules, f.users, f.admins, f.hidden, f.profiles, f.sshDir, files, f.services, shell, f.gateDir, gateFiles, f.tasks,
		f.shortcut, f.procs, f.channelOff, f.herFiles)
}

// powerCut is the panic of a machine that goes off in the middle of a call.
type powerCut struct{}

// cut runs do until the power goes off, then starts the PC again; it reports whether the power went off.
func (f *fake) cut(do func()) (off bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(powerCut); !ok {
				panic(r)
			}
			off = true
			f.reboot()
		}
	}()
	do()
	return false
}

// reboot: nothing runs, then the automatic services start.
func (f *fake) reboot() {
	f.cutAt, f.failAt, f.calls = 0, 0, nil
	f.procs, f.profileInUse = 0, false
	for _, name := range []string{gate.ServiceName, gate.SshdService} {
		s := f.services[name]
		if !s.Exists {
			continue
		}
		s.Running = false
		f.services[name] = s
		if s.StartType == "automatic" {
			f.start(name)
		}
	}
	f.calls = nil
}

// hit records a call and returns its injected failure.
func (f *fake) hit(call string) error {
	f.calls = append(f.calls, call)
	switch len(f.calls) {
	case f.cutAt:
		panic(powerCut{})
	case f.failAt:
		return fmt.Errorf("call %d (%s) fails", f.failAt, call)
	}
	if err, ok := f.fail[call]; ok {
		return err
	}
	return nil
}

func (f *fake) lies(call string) bool { return f.lie[call] }

// index is the position of the first call with this prefix, or -1.
func (f *fake) index(prefix string) int {
	for i, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func (f *fake) called(prefix string) bool { return f.index(prefix) >= 0 }

func (f *fake) Capability() (string, string, error) {
	if err := f.hit("Capability"); err != nil {
		return "", "", err
	}
	return f.capName, f.capState, nil
}

func (f *fake) AddCapability(name string) error {
	if err := f.hit("AddCapability " + name); err != nil || f.lies("AddCapability") {
		return err
	}
	f.capState = CapInstalled
	f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "manual"}
	f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: true, Shape: "Inbound Allow TCP 22 profile=Any"} // as Windows makes it
	return nil
}

func (f *fake) RemoveCapability(name string) error {
	if err := f.hit("RemoveCapability " + name); err != nil || f.lies("RemoveCapability") {
		return err
	}
	f.capState = f.removedState
	delete(f.services, gate.SshdService)
	delete(f.rules, OpenSSHRule)
	return nil
}

func (f *fake) Rule(name string) (RuleState, error) {
	if err := f.hit("Rule " + name); err != nil {
		return RuleState{}, err
	}
	return f.rules[name], nil
}

func (f *fake) SetRuleEnabled(name string, on bool) error {
	if err := f.hit(fmt.Sprintf("SetRuleEnabled %s %v", name, on)); err != nil || f.lies("SetRuleEnabled "+name) {
		return err
	}
	r := f.rules[name]
	if !r.Exists {
		return fmt.Errorf("no rule %s", name)
	}
	r.Enabled = on
	f.rules[name] = r
	return nil
}

// CreateBlockRule: the rule reads back in Windows' spelling of the ranges, not in the one it was made with.
func (f *fake) CreateBlockRule() error {
	if err := f.hit("CreateBlockRule"); err != nil || f.lies("CreateBlockRule") {
		return err
	}
	f.rules[gate.BlockRuleName] = RuleState{Exists: true, Enabled: true, Shape: gate.BlockRuleShape,
		Remote: []string{"100.64.0.0/255.192.0.0", "fd7a:115c:a1e0::/48"}}
	delete(f.rules, gate.BlockRuleStandInName)
	return nil
}

func (f *fake) RemoveRule(name string) error {
	if err := f.hit("RemoveRule " + name); err != nil || f.lies("RemoveRule "+name) {
		return err
	}
	delete(f.rules, name)
	return nil
}

func (f *fake) FirewallOff() ([]string, error)      { return f.firewallOff, f.hit("FirewallOff") }
func (f *fake) OtherPort22Rules() ([]string, error) { return f.otherRules, f.hit("OtherPort22Rules") }

func (f *fake) User(name string) (string, bool, error) {
	if err := f.hit("User " + name); err != nil {
		return "", false, err
	}
	sid, ok := f.users[name]
	return sid, ok, nil
}

func (f *fake) CreateSupportUser() (string, error) {
	if err := f.hit("CreateSupportUser"); err != nil {
		return "", err
	}
	if sid, ok := f.users[SupportUser]; ok {
		return sid, nil
	}
	sid := fmt.Sprintf("S-1-5-21-1111111111-2222222222-3333333333-%d", f.nextRID)
	f.nextRID++
	if f.lies("CreateSupportUser") {
		return sid, nil
	}
	f.users[SupportUser] = sid
	f.profiles[sid] = true // a profile appears with the first logon; the test machine has had one
	return sid, nil
}

func (f *fake) DeleteUser(name string) error {
	if err := f.hit("DeleteUser " + name); err != nil || f.lies("DeleteUser") {
		return err
	}
	if sid, ok := f.users[name]; ok {
		delete(f.admins, sid)
	}
	delete(f.users, name)
	return nil
}

func (f *fake) AddAdministrator(name string) error {
	if err := f.hit("AddAdministrator " + name); err != nil || f.lies("AddAdministrator") {
		return err
	}
	f.admins[f.users[name]] = true
	return nil
}

func (f *fake) IsAdministrator(sid string) (bool, error) {
	return f.admins[sid], f.hit("IsAdministrator " + sid)
}

func (f *fake) SetHidden(name string, hidden bool) error {
	if err := f.hit(fmt.Sprintf("SetHidden %s %v", name, hidden)); err != nil || f.lies("SetHidden") {
		return err
	}
	if hidden {
		f.hidden[name] = true
	} else {
		delete(f.hidden, name)
	}
	return nil
}

func (f *fake) Hidden(name string) (bool, error) { return f.hidden[name], f.hit("Hidden " + name) }

func (f *fake) AccountName(sid string) (string, error) {
	if err := f.hit("AccountName " + sid); err != nil {
		return "", err
	}
	for n, s := range f.users {
		if s == sid {
			return n, nil
		}
	}
	return "", errors.New("no such SID")
}

func (f *fake) DeleteProfile(sid string) error {
	if err := f.hit("DeleteProfile " + sid); err != nil {
		return err
	}
	if f.profileInUse {
		return fmt.Errorf("%w (0x80070020)", ErrProfileInUse)
	}
	if !f.lies("DeleteProfile") {
		delete(f.profiles, sid)
	}
	return nil
}

func (f *fake) ProfileExists(sid string) (bool, error) {
	return f.profiles[sid], f.hit("ProfileExists " + sid)
}

func (f *fake) SSHFile(name string) ([]byte, bool, error) {
	if err := f.hit("SSHFile " + name); err != nil {
		return nil, false, err
	}
	b, ok := f.sshFiles[name]
	return b, ok, nil
}

func (f *fake) WriteSSHFile(name string, b []byte, adminOnly bool) error {
	if f.sshDir {
		f.sshFiles[name+newSuffix] = b[:len(b)/2] // there until it is renamed: a power cut leaves it
	}
	err := f.hit("WriteSSHFile " + name)
	delete(f.sshFiles, name+newSuffix)
	if err != nil || f.lies("WriteSSHFile "+name) {
		return err
	}
	if !f.sshDir {
		return errors.New("no folder %ProgramData%\\ssh")
	}
	f.sshFiles[name] = append([]byte(nil), b...)
	if adminOnly && !f.lies("ACL") {
		f.acls[name] = FileACL{Owner: gate.AdministratorsSID, Protected: true, Grantees: []string{gate.LocalSystemSID, gate.AdministratorsSID}}
	} else {
		f.acls[name] = FileACL{Owner: gate.AdministratorsSID, Grantees: []string{gate.LocalSystemSID, gate.AdministratorsSID, "S-1-5-11"}}
	}
	return nil
}

func (f *fake) RemoveSSHFile(name string) error {
	if err := f.hit("RemoveSSHFile " + name); err != nil || f.lies("RemoveSSHFile "+name) {
		return err
	}
	delete(f.sshFiles, name)
	return nil
}

func (f *fake) SSHFileACL(name string) (FileACL, error) {
	if err := f.hit("SSHFileACL " + name); err != nil {
		return FileACL{}, err
	}
	if _, ok := f.sshFiles[name]; !ok {
		return FileACL{}, errors.New("no such file")
	}
	return f.acls[name], nil
}

func (f *fake) SSHDir() ([]string, bool, error) {
	if err := f.hit("SSHDir"); err != nil {
		return nil, false, err
	}
	return sortedKeys(f.sshFiles), f.sshDir, nil
}

func (f *fake) SshdProgram() (string, bool, error) {
	if err := f.hit("SshdProgram"); err != nil {
		return "", false, err
	}
	if f.sshdAt != "" {
		return f.sshdAt, false, nil
	}
	return `C:\Windows\System32\OpenSSH\sshd.exe`, true, nil
}

func (f *fake) CheckSSHDir() error {
	if err := f.hit("CheckSSHDir"); err != nil {
		return err
	}
	return f.sshDirErr
}

func (f *fake) PrepareSSHDir() error {
	if err := f.hit("PrepareSSHDir"); err != nil {
		return err
	}
	if f.sshDirErr != nil {
		return f.sshDirErr
	}
	f.sshDir = true
	return nil
}

func (f *fake) RemoveFromSSHDir(name string) error {
	if err := f.hit("RemoveFromSSHDir " + name); err != nil || f.lies("RemoveFromSSHDir") {
		return err
	}
	delete(f.sshFiles, name)
	return nil
}

func (f *fake) RemoveSSHDir() error {
	if err := f.hit("RemoveSSHDir"); err != nil || f.lies("RemoveSSHDir") {
		return err
	}
	f.sshDir, f.sshFiles = false, map[string][]byte{}
	return nil
}

func (f *fake) StockSshdConfig() ([]byte, error) {
	if err := f.hit("StockSshdConfig"); err != nil {
		return nil, err
	}
	if f.capState != CapInstalled {
		return nil, errors.New("no sshd_config_default: OpenSSH is not installed")
	}
	return []byte(stockSshdConfig), nil
}

func (f *fake) HostKeysExist() (bool, error) {
	_, ok := f.sshFiles[hostKeyFile1]
	return ok, f.hit("HostKeysExist")
}

func (f *fake) MakeHostKeys() error {
	f.keygens++
	writing := fmt.Sprintf("%s.Ab%08d", hostKeyFile1, f.keygens) // as WriteSSHFile: a power cut leaves it
	f.sshFiles[writing] = nil
	err := f.hit("MakeHostKeys")
	delete(f.sshFiles, writing)
	if err != nil || f.lies("MakeHostKeys") {
		return err
	}
	f.sshFiles[hostKeyFile1] = []byte("a host key")
	return nil
}

func (f *fake) AdminGroupName() (string, error) { return "administratoren", f.hit("AdminGroupName") }

func (f *fake) SshdTest() error {
	if err := f.hit("SshdTest"); err != nil {
		return err
	}
	return f.sshdTestErr
}

// SshdEffective answers what sshd -T would for the config on the fake disk: the head's values for everyone, the
// support key file for jules-support; the stock values without the head.
func (f *fake) SshdEffective(user, addr string) (Effective, error) {
	f.tasks[SetupTaskFolder] = map[string]string{"sshd": "<Task/>"} // there while sshd is asked: a power cut leaves it
	err := f.hit("SshdEffective " + user + " " + addr)
	delete(f.tasks, SetupTaskFolder)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(f.sshFiles[SshdConfigFile]), HeadBegin) {
		return ParseEffective("port 22\npasswordauthentication yes\npubkeyauthentication yes\nauthorizedkeysfile .ssh/authorized_keys\n"), nil
	}
	akf := "__PROGRAMDATA__/ssh/" + AdminKeysFile
	if user == SupportUser {
		akf = "__PROGRAMDATA__/ssh/" + SupportKeysFile
	}
	e := ParseEffective("port 22\nlistenaddress [::]:22\nlistenaddress 0.0.0.0:22\nallowgroups administrators\nallowgroups openssh users\nallowusers " + SupportUser + "\npubkeyauthentication yes\npasswordauthentication no\n" +
		"kbdinteractiveauthentication no\ndisableforwarding yes\ntrustedusercakeys none\nauthorizedkeyscommand none\nauthorizedkeysfile " + akf + "\n")
	if f.effective != nil {
		f.effective(user, addr, e)
	}
	return e, nil
}

func (f *fake) Service(name string) (ServiceState, error) {
	if err := f.hit("Service " + name); err != nil {
		return ServiceState{}, err
	}
	return f.services[name], nil
}

func (f *fake) StartService(name string) error {
	if err := f.hit("StartService " + name); err != nil || f.lies("StartService "+name) {
		return err
	}
	return f.start(name)
}

func (f *fake) start(name string) error {
	s := f.services[name]
	if !s.Exists {
		return fmt.Errorf("no service %s", name)
	}
	if s.StartType == "disabled" {
		return fmt.Errorf("%s is disabled (1058)", name)
	}
	switch name {
	case gate.ServiceName:
		if _, ok := f.gateFiles[GateConfigFile]; !ok {
			return errors.New("the gate refuses to start without its config")
		}
		if r := f.rules[gate.BlockRuleName]; r.Exists {
			r.Enabled = true // the gate boots zu
			f.rules[gate.BlockRuleName] = r
		}
		f.asked, f.granted = 0, false
		f.gateFiles["gate.log"] = []byte("started")
	case gate.SshdService:
		for _, d := range s.Deps {
			if d != "Tcpip" && !f.services[d].Exists {
				return fmt.Errorf("dependency %s missing (1075)", d)
			}
		}
		for _, n := range []string{"logs", "sshd.pid"} { // read on Windows Server 2025
			if _, ok := f.sshFiles[n]; !ok {
				f.sshFiles[n] = nil
			}
		}
	}
	s.Running = true
	f.services[name] = s
	return nil
}

func (f *fake) StopService(name string) error {
	if err := f.hit("StopService " + name); err != nil || f.lies("StopService "+name) {
		return err
	}
	s := f.services[name]
	s.Running = false
	f.services[name] = s
	return nil
}

func (f *fake) SetSshdStart(startType string, deps []string) error {
	if err := f.hit("SetSshdStart " + startType + " " + strings.Join(deps, ",")); err != nil || f.lies("SetSshdStart "+startType) {
		return err
	}
	s := f.services[gate.SshdService]
	if !s.Exists {
		return errors.New("no service sshd")
	}
	s.StartType, s.Deps = startType, append([]string(nil), deps...)
	f.services[gate.SshdService] = s
	return nil
}

func (f *fake) CreateGateService(exe string) error {
	if err := f.hit("CreateGateService " + exe); err != nil || f.lies("CreateGateService") {
		return err
	}
	s := f.services[gate.ServiceName]
	s.Exists, s.StartType = true, "automatic"
	f.services[gate.ServiceName] = s
	return nil
}

func (f *fake) DeleteService(name string) error {
	if err := f.hit("DeleteService " + name); err != nil || f.lies("DeleteService") {
		return err
	}
	delete(f.services, name)
	return nil
}

func (f *fake) DefaultShell() (string, bool, error) {
	if err := f.hit("DefaultShell"); err != nil || f.shell == nil {
		return "", false, err
	}
	return *f.shell, true, nil
}

func (f *fake) SetDefaultShell(v string) error {
	if err := f.hit("SetDefaultShell " + v); err != nil || f.lies("SetDefaultShell") {
		return err
	}
	f.shell = &v
	return nil
}

func (f *fake) ClearDefaultShell() error {
	if err := f.hit("ClearDefaultShell"); err != nil || f.lies("ClearDefaultShell") {
		return err
	}
	f.shell = nil
	return nil
}

func (f *fake) ShellPath() (string, error) {
	return `C:\Program Files\PowerShell\7\pwsh.exe`, f.hit("ShellPath")
}

func (f *fake) PowerShell() (string, error) {
	return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, f.hit("PowerShell")
}

func (f *fake) InstalledExe() (string, error) { return f.exe, f.hit("InstalledExe") }

func (f *fake) PrepareGateDir() error {
	if err := f.hit("PrepareGateDir"); err != nil {
		return err
	}
	f.gateDir = true
	return nil
}

func (f *fake) GateFile(name string) ([]byte, bool, error) {
	if err := f.hit("GateFile " + name); err != nil {
		return nil, false, err
	}
	b, ok := f.gateFiles[name]
	return b, ok, nil
}

func (f *fake) WriteGateFile(name string, b []byte) error {
	if err := f.hit("WriteGateFile " + name); err != nil || f.lies("WriteGateFile "+name) {
		return err
	}
	f.gateFiles[name] = append([]byte(nil), b...)
	return nil
}

func (f *fake) GateDirExists() (bool, error) { return f.gateDir, f.hit("GateDirExists") }

func (f *fake) RemoveGateDir() error {
	if err := f.hit("RemoveGateDir"); err != nil || f.lies("RemoveGateDir") {
		return err
	}
	f.gateDir, f.gateFiles = false, map[string][]byte{}
	return nil
}

func (f *fake) ClearRuns() error {
	if err := f.hit("ClearRuns"); err != nil {
		return err
	}
	f.runs = nil
	return nil
}

func (f *fake) PrepareTaskFolder(folder string) error {
	if err := f.hit("PrepareTaskFolder " + folder); err != nil || f.lies("PrepareTaskFolder") {
		return err
	}
	f.tasks[folder] = map[string]string{}
	delete(f.loose, folder)
	return nil
}

func (f *fake) RegisterTask(folder, name, xml string) error {
	if err := f.hit("RegisterTask " + folder + `\` + name); err != nil || f.lies("RegisterTask "+name) {
		return err
	}
	if f.tasks[folder] == nil {
		f.tasks[folder] = map[string]string{}
	}
	f.tasks[folder][name] = xml
	return nil
}

func (f *fake) Tasks(folder string) ([]string, bool, error) {
	if err := f.hit("Tasks " + folder); err != nil {
		return nil, false, err
	}
	ts, ok := f.tasks[folder]
	return sortedKeys(ts), ok, nil
}

func (f *fake) DeleteTaskFolder(folder string) error {
	if err := f.hit("DeleteTaskFolder " + folder); err != nil || f.lies("DeleteTaskFolder") {
		return err
	}
	delete(f.tasks, folder)
	return nil
}

func (f *fake) TaskExists(folder, name string) (bool, error) {
	_, ok := f.tasks[folder][name]
	return ok, f.hit("TaskExists " + folder + `\` + name)
}

func (f *fake) CreateShortcut(target, args string) error {
	if err := f.hit("CreateShortcut"); err != nil || f.lies("CreateShortcut") {
		return err
	}
	show := ShortcutShowCmd
	if f.lies("ShowCmd") {
		show = 1 // an entry that opens a normal window
	}
	f.shortcut = &ShortcutState{Exists: true, Target: target, Args: args, ShowCmd: show}
	return nil
}

func (f *fake) Shortcut() (ShortcutState, error) {
	if err := f.hit("Shortcut"); err != nil || f.shortcut == nil {
		return ShortcutState{}, err
	}
	return *f.shortcut, nil
}

func (f *fake) RemoveShortcut() error {
	if err := f.hit("RemoveShortcut"); err != nil || f.lies("RemoveShortcut") {
		return err
	}
	f.shortcut = nil
	return nil
}

// Observe renders the fingerprint from the fake's state, so the baseline follows what setup did.
func (f *fake) Observe(exe string) (gate.Fingerprint, error) {
	if err := f.hit("Observe " + exe); err != nil {
		return gate.Fingerprint{}, err
	}
	sshd := f.services[gate.SshdService]
	block := f.rules[gate.BlockRuleName]
	var admins []string
	for sid := range f.admins {
		admins = append(admins, sid)
	}
	return gate.Fingerprint{
		SshdStartType: sshd.StartType, SshdDependsOnGate: containsFold(sshd.Deps, gate.ServiceName),
		SshdConfigSHA256: sha(f.sshFiles[SshdConfigFile]), SupportKeysSHA256: sha(f.sshFiles[SupportKeysFile]),
		AdminMembers: admins, BlockEnabled: block.Enabled, RuleShape: block.Shape, RuleRemote: BlockRemote, OtherPort22Rules: f.otherRules,
		EventChannelEnabled: !f.channelOff, GuardTaskSHA256: sha([]byte(f.tasks[TaskFolder][GuardTaskName])), GateBinarySHA256: sha([]byte(exe)),
	}.Normalized(), nil
}

func (f *fake) EventChannel() (bool, error) { return !f.channelOff, f.hit("EventChannel") }

func (f *fake) SetEventChannel(on bool) error {
	if err := f.hit(fmt.Sprintf("SetEventChannel %v", on)); err != nil || f.lies("SetEventChannel") {
		return err
	}
	f.channelOff = !on
	return nil
}

// GateStatus answers as the gate does: zu until its watch is healthy, which it is from the second question on, and
// then as its record says. A grant in the record opens the access.
func (f *fake) GateStatus() (gate.Response, error) {
	if err := f.hit("GateStatus"); err != nil {
		return gate.Response{}, err
	}
	if !f.services[gate.ServiceName].Running {
		return gate.Response{}, errors.New("the pipe is not there")
	}
	f.asked++
	var rec gate.Record
	if err := json.Unmarshal(f.gateFiles[GateStateFile], &rec); err != nil {
		f.t.Errorf("the gate's record: %v", err)
	}
	healthy := f.asked > 1
	if healthy && rec.Grant && !f.granted {
		f.open()
	}
	state := gate.Offen
	if f.rules[gate.BlockRuleName].Enabled && !f.services[gate.SshdService].Running {
		state = gate.Zu
	}
	return gate.Response{V: 1, OK: true, State: state, Granted: rec.Grant, Healthy: healthy}, nil
}

// open is her «Jules hereinlassen» with Jules connected.
func (f *fake) open() {
	r := f.rules[gate.BlockRuleName]
	r.Enabled = false
	f.rules[gate.BlockRuleName] = r
	if err := f.start(gate.SshdService); err != nil {
		f.t.Errorf("the gate opens: %v", err)
	}
	f.granted = true
	var rec gate.Record
	if err := json.Unmarshal(f.gateFiles[GateStateFile], &rec); err != nil {
		f.t.Errorf("the gate's record: %v", err)
	}
	rec.Grant = true
	b, _ := json.Marshal(rec)
	f.gateFiles[GateStateFile] = b
}

func (f *fake) GateRemove() (gate.Response, error) {
	if err := f.hit("GateRemove"); err != nil {
		return gate.Response{}, err
	}
	if !f.services[gate.ServiceName].Running {
		return gate.Response{}, errors.New("the pipe is not there")
	}
	if r := f.rules[gate.BlockRuleName]; r.Exists && !f.lies("GateRemove") {
		r.Enabled = true
		f.rules[gate.BlockRuleName] = r
	}
	return gate.Response{V: 1, OK: true, State: gate.Zu}, nil
}

func (f *fake) SupportProcesses() (int, error) { return f.procs, f.hit("SupportProcesses") }

func (f *fake) EndSupportProcesses() error {
	if err := f.hit("EndSupportProcesses"); err != nil || f.lies("EndSupportProcesses") {
		return err
	}
	f.procs = 0
	return nil
}

func (f *fake) RemoveHerFiles(profile string) (HerFiles, error) {
	if err := f.hit("RemoveHerFiles " + profile); err != nil {
		return HerFiles{}, err
	}
	if f.herLink[profile] {
		return HerFiles{}, fmt.Errorf("%s: a link on the way", profile)
	}
	if _, ok := f.herFiles[profile]; !ok {
		return HerFiles{}, nil
	}
	if f.herInUse[profile] {
		return HerFiles{Found: true, InUse: true}, nil
	}
	delete(f.herFiles, profile)
	return HerFiles{Found: true}, nil
}

// lines collects what a task emits.
type lines []engine.Line

func (l *lines) emit(x engine.Line) { *l = append(*l, x) }

func herContext() elevate.Context {
	return elevate.Context{UserSID: herSID, ProfileDir: `C:\Users\anna`, UsersRoot: `C:\Users`, Profiles: []string{`C:\Users\anna`}}
}

func setupArgs() map[string]string {
	return map[string]string{ArgMode: string(gate.ModeAufAnfrage), ArgPC: PCPrivate}
}

var _ Machine = (*fake)(nil)

// testClock is a clock that moves only when the code under test sleeps, so a wait loop ends at once.
func testClock() (func() time.Time, func(time.Duration)) {
	t := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	return func() time.Time { return t }, func(d time.Duration) { t = t.Add(d) }
}

// decodedCommand is the script of a task's "-EncodedCommand <base64>" argument.
func decodedCommand(t *testing.T, xml string) string {
	t.Helper()
	i := strings.Index(xml, "-EncodedCommand ")
	j := strings.Index(xml, "</Arguments>")
	if i < 0 || j < i {
		t.Fatalf("no encoded command in\n%s", xml)
	}
	raw, err := base64.StdEncoding.DecodeString(xml[i+len("-EncodedCommand ") : j])
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, len(raw)/2)
	for k := range u {
		u[k] = uint16(raw[2*k]) | uint16(raw[2*k+1])<<8
	}
	return string(utf16.Decode(u))
}
