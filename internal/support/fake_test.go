package support

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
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

// fake is the machine in memory. Every method records its call ("Method arg"); fail makes a call return an error,
// lie makes an effect return nil without changing anything, so the read-back must notice.
type fake struct {
	t     *testing.T
	calls []string
	fail  map[string]error
	lie   map[string]bool

	capName      string
	capInstalled bool
	rules        map[string]RuleState
	users        map[string]string // name -> SID
	nextRID      int
	admins       map[string]bool
	hidden       map[string]bool
	profiles     map[string]bool
	profileInUse bool
	sshFiles     map[string][]byte
	acls         map[string]FileACL
	hostKeys     bool
	sshdTestErr  error
	services     map[string]ServiceState
	shell        *string
	gateFiles    map[string][]byte
	tasks        map[string]map[string]string // folder -> name -> xml
	shortcut     *ShortcutState
	procs        int
	exe          string
	channelOff   bool   // OpenSSH/Operational disabled
	key          string // the support key blob setup runs with, generated once per fake
	// her gate folders: profile -> files under it (relative); files in use; links on the way; deletions at boot
	herFiles    map[string][]string
	herInUse    map[string]bool
	herLink     map[string]bool
	bootDeletes []string
}

func newFake(t *testing.T) *fake {
	return &fake{
		t: t, fail: map[string]error{}, lie: map[string]bool{},
		capName: "OpenSSH.Server~~~~0.0.1.0", rules: map[string]RuleState{}, users: map[string]string{herName: herSID},
		nextRID: 1002, admins: map[string]bool{herSID: true}, hidden: map[string]bool{}, profiles: map[string]bool{herSID: true},
		sshFiles: map[string][]byte{}, acls: map[string]FileACL{}, services: map[string]ServiceState{},
		gateFiles: map[string][]byte{}, tasks: map[string]map[string]string{}, exe: `C:\Program Files\Jules Solutions\jules-installer.exe`,
		key: testKeyBlob(t), herFiles: map[string][]string{}, herInUse: map[string]bool{}, herLink: map[string]bool{},
	}
}

// hit records a call and returns its injected failure.
func (f *fake) hit(call string) error {
	f.calls = append(f.calls, call)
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

func (f *fake) Capability() (string, bool, error) {
	return f.capName, f.capInstalled, f.hit("Capability")
}

func (f *fake) AddCapability(name string) error {
	if err := f.hit("AddCapability " + name); err != nil || f.lies("AddCapability") {
		return err
	}
	f.capInstalled = true
	f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "manual"}
	f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: true, Shape: "Inbound Allow TCP 22 profile=Any"} // as Windows makes it
	return nil
}

func (f *fake) RemoveCapability(name string) error {
	if err := f.hit("RemoveCapability " + name); err != nil || f.lies("RemoveCapability") {
		return err
	}
	f.capInstalled = false
	delete(f.services, gate.SshdService)
	delete(f.rules, OpenSSHRule)
	return nil
}

func (f *fake) Rule(name string) (RuleState, error) {
	return f.rules[name], f.hit("Rule " + name)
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

func (f *fake) CreateBlockRule() error {
	if err := f.hit("CreateBlockRule"); err != nil || f.lies("CreateBlockRule") {
		return err
	}
	f.rules[gate.BlockRuleName] = RuleState{Exists: true, Enabled: true, Shape: gate.BlockRuleShape, Remote: append([]string(nil), BlockRemote...)}
	return nil
}

func (f *fake) RemoveRule(name string) error {
	if err := f.hit("RemoveRule " + name); err != nil || f.lies("RemoveRule "+name) {
		return err
	}
	delete(f.rules, name)
	return nil
}

func (f *fake) User(name string) (string, bool, error) {
	sid, ok := f.users[name]
	return sid, ok, f.hit("User " + name)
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
	for n, s := range f.users {
		if s == sid {
			return n, f.hit("AccountName " + sid)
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
	b, ok := f.sshFiles[name]
	return b, ok, f.hit("SSHFile " + name)
}

func (f *fake) WriteSSHFile(name string, b []byte, adminOnly bool) error {
	if err := f.hit("WriteSSHFile " + name); err != nil || f.lies("WriteSSHFile "+name) {
		return err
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
	if _, ok := f.sshFiles[name]; !ok {
		return FileACL{}, errors.New("no such file")
	}
	return f.acls[name], f.hit("SSHFileACL " + name)
}

func (f *fake) HostKeysExist() (bool, error) { return f.hostKeys, f.hit("HostKeysExist") }

func (f *fake) AdminGroupName() (string, error) { return "administratoren", f.hit("AdminGroupName") }

func (f *fake) SshdTest() error {
	if err := f.hit("SshdTest"); err != nil {
		return err
	}
	return f.sshdTestErr
}

// SshdEffective answers what sshd -T would for the config on the fake disk: the head's values for everyone, the
// support key file for jules-support; the stock values without the head.
func (f *fake) SshdEffective(user string) (Effective, error) {
	if err := f.hit("SshdEffective " + user); err != nil {
		return nil, err
	}
	cfg := string(f.sshFiles[SshdConfigFile])
	if !strings.Contains(cfg, HeadBegin) {
		return ParseEffective("passwordauthentication yes\npubkeyauthentication yes\nauthorizedkeysfile .ssh/authorized_keys\n"), nil
	}
	akf := "__PROGRAMDATA__/ssh/" + AdminKeysFile
	if user == SupportUser {
		akf = "__PROGRAMDATA__/ssh/" + SupportKeysFile
	}
	return ParseEffective("allowusers " + SupportUser + "\npubkeyauthentication yes\npasswordauthentication no\n" +
		"kbdinteractiveauthentication no\ndisableforwarding yes\nauthorizedkeysfile " + akf + "\n"), nil
}

func (f *fake) Service(name string) (ServiceState, error) {
	return f.services[name], f.hit("Service " + name)
}

func (f *fake) StartService(name string) error {
	if err := f.hit("StartService " + name); err != nil || f.lies("StartService "+name) {
		return err
	}
	s := f.services[name]
	if !s.Exists {
		return fmt.Errorf("no service %s", name)
	}
	if name == gate.ServiceName {
		if _, ok := f.gateFiles[GateConfigFile]; !ok {
			return errors.New("the gate refuses to start without its config")
		}
		if r := f.rules[gate.BlockRuleName]; r.Exists {
			r.Enabled = true // the gate boots zu
			f.rules[gate.BlockRuleName] = r
		}
	}
	if name == gate.SshdService {
		for _, d := range s.Deps {
			if !f.services[d].Exists {
				return fmt.Errorf("dependency %s missing (1075)", d)
			}
		}
		f.hostKeys = true
		if _, ok := f.sshFiles[SshdConfigFile]; !ok {
			f.sshFiles[SshdConfigFile] = []byte(stockSshdConfig)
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
	if err := f.hit("SetSshdStart " + startType + " " + strings.Join(deps, ",")); err != nil || f.lies("SetSshdStart") {
		return err
	}
	s := f.services[gate.SshdService]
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
	if f.shell == nil {
		return "", false, f.hit("DefaultShell")
	}
	return *f.shell, true, f.hit("DefaultShell")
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

func (f *fake) PrepareGateDir() error { return f.hit("PrepareGateDir") }

func (f *fake) GateFile(name string) ([]byte, bool, error) {
	b, ok := f.gateFiles[name]
	return b, ok, f.hit("GateFile " + name)
}

func (f *fake) WriteGateFile(name string, b []byte) error {
	if err := f.hit("WriteGateFile " + name); err != nil || f.lies("WriteGateFile "+name) {
		return err
	}
	f.gateFiles[name] = append([]byte(nil), b...)
	return nil
}

func (f *fake) RenameGateFile(from, to string) error {
	if err := f.hit("RenameGateFile " + from); err != nil {
		return err
	}
	f.gateFiles[to] = f.gateFiles[from]
	delete(f.gateFiles, from)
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

func (f *fake) Tasks(folder string) ([]string, error) {
	var out []string
	for n := range f.tasks[folder] {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, f.hit("Tasks " + folder)
}

func (f *fake) DeleteTask(folder, name string) error {
	if err := f.hit("DeleteTask " + folder + `\` + name); err != nil || f.lies("DeleteTask") {
		return err
	}
	delete(f.tasks[folder], name)
	return nil
}

func (f *fake) DeleteTaskFolder(folder string) error {
	if err := f.hit("DeleteTaskFolder " + folder); err != nil {
		return err
	}
	if len(f.tasks[folder]) > 0 {
		return errors.New("the folder is not empty")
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
	if f.shortcut == nil {
		return ShortcutState{}, f.hit("Shortcut")
	}
	return *f.shortcut, f.hit("Shortcut")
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
		AdminMembers: admins, BlockEnabled: block.Enabled, RuleShape: block.Shape, RuleRemote: block.Remote,
		EventChannelEnabled: !f.channelOff, GuardTaskSHA256: sha([]byte(f.tasks[TaskFolder][GuardTaskName])), GateBinarySHA256: sha([]byte(exe)),
	}.Normalized(), nil
}

func (f *fake) EnableEventChannel() error {
	if err := f.hit("EnableEventChannel"); err != nil || f.lies("EnableEventChannel") {
		return err
	}
	f.channelOff = false
	return nil
}

func (f *fake) GateStatus() (gate.Response, error) {
	if err := f.hit("GateStatus"); err != nil {
		return gate.Response{}, err
	}
	if !f.services[gate.ServiceName].Running {
		return gate.Response{}, errors.New("the pipe is not there")
	}
	state := gate.Offen
	if f.rules[gate.BlockRuleName].Enabled && !f.services[gate.SshdService].Running {
		state = gate.Zu
	}
	return gate.Response{V: 1, OK: true, State: state}, nil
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
		s := f.services[gate.SshdService]
		s.Running = false
		f.services[gate.SshdService] = s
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

func herDir(profile string) string { return profile + `\` + strings.Join(HerGateDirParts, `\`) }

func (f *fake) HerGateDir(profile string) (string, bool, error) {
	if err := f.hit("HerGateDir " + profile); err != nil {
		return "", false, err
	}
	if f.herLink[profile] {
		return "", false, fmt.Errorf("%s: a link on the way", profile)
	}
	_, ok := f.herFiles[profile]
	return herDir(profile), ok, nil
}

func (f *fake) RemoveTree(dir string) ([]string, error) {
	if err := f.hit("RemoveTree " + dir); err != nil || f.lies("RemoveTree") {
		return nil, err
	}
	for profile, files := range f.herFiles {
		if herDir(profile) != dir {
			continue
		}
		var left, pending []string
		for _, rel := range files {
			p := dir + `\` + rel
			if f.herInUse[p] {
				left = append(left, rel)
				pending = append(pending, p)
				if !f.lies("DeleteAtBoot") {
					f.bootDeletes = append(f.bootDeletes, p)
				}
			}
		}
		if len(left) == 0 {
			delete(f.herFiles, profile)
		} else {
			f.herFiles[profile] = left
			pending = append(pending, dir)
			if !f.lies("DeleteAtBoot") {
				f.bootDeletes = append(f.bootDeletes, dir)
			}
		}
		return pending, nil
	}
	return nil, nil
}

func (f *fake) DeletesAtBoot() ([]string, error) {
	return append([]string(nil), f.bootDeletes...), f.hit("DeletesAtBoot")
}
