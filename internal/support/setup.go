package support

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// SetupStep is the plan's step id of the support setup (args: mode, pc). RemoveStep is the removal's ("Fernwartung
// entfernen", her click, one admin prompt), which every change line of the setup names as its undo; it takes no
// arguments: what it removes comes from setup's record and the fixed names, never from the plan.
const (
	SetupStep  = "support"
	RemoveStep = "support-entfernen"
)

// Plan arguments of the setup.
const (
	ArgMode = "mode" // the mode she chose on page 4
	ArgPC   = "pc"   // PCPrivate: jules-support is hidden from the sign-in screen; PCManaged: it stays visible
	// ArgAddress is her form of address (du or sie) for the gate's window and helper. It is optional: the user phase
	// leaves it out when her profile has none, and the gate's config then names none (the gate's texts use Sie).
	ArgAddress = "address"
)

// PCPrivate and PCManaged are the values of ArgPC (support-gate.md, setup 2; support study section 3).
const (
	PCPrivate = "privat"
	PCManaged = "verwaltet"
)

// Offered are the modes this build offers. "ständig" needs the modes her profile offers, which the elevated phase may
// take only from the profile bundle it copied to its admin folder and checked against the download's sha256
// (support-gate.md, setup 7). That copy does not exist yet (named follow-up), and a plan can never add a mode, so
// only "auf Anfrage", the default, is offered.
var Offered = []gate.Mode{gate.ModeAufAnfrage}

// gateReadyWait bounds the wait for the started gate to answer "zu".
const gateReadyWait = 30 * time.Second

// Setup is support-gate.md "Machine setup" 1 to 7, as a MachineTask of the elevated phase. Every change is read back,
// and setup's record lists what it found and created, so the removal undoes exactly that, also after a setup that
// stopped half way.
type Setup struct {
	M     Machine          // nil: the Windows machine
	Key   string           // tests only: the support key blob; empty: the one compiled in (PublicKeyED25519)
	Now   func() time.Time // nil: time.Now
	Sleep func(time.Duration)
}

func (Setup) Step() string { return SetupStep }

// Validate is the allow-list of the setup's arguments; it reads nothing from the machine.
func (Setup) Validate(args map[string]string, c elevate.Context) error {
	for _, k := range sortedKeys(args) {
		if k != ArgMode && k != ArgPC && k != ArgAddress {
			return &elevate.Refusal{Arg: k, Reason: "not an argument of the support setup"}
		}
	}
	m, ok := args[ArgMode]
	if !ok {
		return &elevate.Refusal{Arg: ArgMode, Reason: "missing"}
	}
	if !slices.Contains(Offered, gate.Mode(m)) {
		return &elevate.Refusal{Arg: ArgMode, Reason: fmt.Sprintf("%q is not a mode this build offers (%s)", m, joinModes(Offered))}
	}
	switch args[ArgPC] {
	case PCPrivate, PCManaged:
	case "":
		return &elevate.Refusal{Arg: ArgPC, Reason: "missing"}
	default:
		return &elevate.Refusal{Arg: ArgPC, Reason: fmt.Sprintf("%q is not %s or %s", args[ArgPC], PCPrivate, PCManaged)}
	}
	if _, err := argAddress(args); err != nil {
		return &elevate.Refusal{Arg: ArgAddress, Reason: err.Error()}
	}
	if !accountSID.MatchString(c.UserSID) {
		return &elevate.Refusal{Reason: fmt.Sprintf("her SID %q is not an account SID", c.UserSID)}
	}
	return nil
}

// argAddress is her form of address from the plan, "" when the plan names none. The gate refuses its whole config for
// a value that is neither du nor sie, so such a value is refused here, before anything changes.
func argAddress(args map[string]string) (i18n.Address, error) {
	v, ok := args[ArgAddress]
	if !ok {
		return "", nil
	}
	return i18n.ParseAddress(v)
}

func joinModes(ms []gate.Mode) string {
	s := make([]string, len(ms))
	for i, m := range ms {
		s[i] = string(m)
	}
	return strings.Join(s, ", ")
}

// Prepare stops sshd and the gate service before the elevated phase copies the program into %ProgramFiles%: the gate
// runs from that copy. sshd goes first, so access is closed while the gate is down; sshd depends on the gate and could
// not be left running without it anyway.
func (s Setup) Prepare(_ context.Context, _ map[string]string, _ elevate.Context) error {
	if _, err := KeyLine(s.key()); err != nil {
		return err // no support key in this build: nothing is stopped, and Run is not called
	}
	m := s.machine()
	if m == nil {
		return ErrNoMachine
	}
	for _, name := range []string{gate.SshdService, gate.ServiceName} {
		st, err := m.Service(name)
		if err != nil {
			return err
		}
		if st.Exists && st.Running {
			if err := m.StopService(name); err != nil {
				return fmt.Errorf("stop %s: %w", name, err)
			}
		}
	}
	return nil
}

// key is the support key blob: the test key, else the one compiled in.
func (s Setup) key() string {
	if s.Key != "" {
		return s.Key
	}
	return PublicKeyED25519
}

func (s Setup) machine() Machine {
	if s.M != nil {
		return s.M
	}
	return systemMachine()
}

// setupRun is one run of the setup: the machine, the record so far, and what it was asked for.
type setupRun struct {
	m       Machine
	rec     Record
	c       elevate.Context
	mode    gate.Mode
	address i18n.Address // "": the plan names none
	private bool
	keyLine string
	now     func() time.Time
	sleep   func(time.Duration)
	exe     string
}

// setupStep is one step of the setup: changed reports whether it changed the machine (a change line) or found it
// as wanted (a check line).
type setupStep struct {
	id string
	do func(*setupRun) (changed bool, err error)
}

// SetupSteps is the order. The block rule is created enabled and the capability's own rule disabled before sshd ever
// starts (hostkeys), so port 22 is never open while sshd runs with the stock settings; sshd depends on the gate only
// once the gate service exists; the fingerprint is read last, when everything it covers is in place.
var SetupSteps = []setupStep{
	{"ordner", (*setupRun).folder},
	{"openssh", (*setupRun).openssh},
	{"sperrregel", (*setupRun).blockRule},
	{"konto", (*setupRun).account},
	{"hostkeys", (*setupRun).hostKeys},
	{"sshd_config", (*setupRun).sshdConfig},
	{"schluessel", (*setupRun).keyFile},
	{"wirksam", (*setupRun).effective},
	{"shell", (*setupRun).shell},
	{"dienst", (*setupRun).service},
	{"waechter", (*setupRun).guardTask},
	{"startmenue", (*setupRun).shortcut},
	{"sshd_dienst", (*setupRun).sshdService},
	{"tor", (*setupRun).gate},
}

// Run sets up support. Without the compiled-in key it changes nothing. A step that fails stops the run: the record
// keeps what was done, and the removal undoes it.
func (s Setup) Run(_ context.Context, args map[string]string, c elevate.Context, emit func(engine.Line)) error {
	keyLine, err := KeyLine(s.key())
	if err != nil {
		return err
	}
	if err := s.Validate(args, c); err != nil {
		return err
	}
	address, err := argAddress(args)
	if err != nil {
		return err
	}
	if s.machine() == nil {
		return ErrNoMachine
	}
	r := &setupRun{m: s.machine(), c: c, mode: gate.Mode(args[ArgMode]), address: address, private: args[ArgPC] == PCPrivate,
		keyLine: keyLine, now: s.Now, sleep: s.Sleep}
	if r.now == nil {
		r.now = time.Now
	}
	if r.sleep == nil {
		r.sleep = time.Sleep
	}
	for _, st := range SetupSteps {
		changed, err := st.do(r)
		if r.rec.V != 0 {
			if serr := saveRecord(r.m, r.rec); serr != nil && err == nil {
				err = fmt.Errorf("record: %w", serr)
			}
		}
		if err != nil {
			return fmt.Errorf("support setup, step %s: %w", st.id, err)
		}
		l := engine.Line{V: 1, Step: SetupStep, Kind: "check", ID: "support-" + st.id, TextKey: "engine.support." + st.id + ".vorhanden"}
		if changed {
			l.Kind, l.TextKey, l.Undo = "change", "engine.support."+st.id+".eingerichtet", RemoveStep
		}
		emit(l)
	}
	return nil
}

// folder: %ProgramData%\Jules Solutions\gate, and setup's record in it (the record of an earlier setup is continued).
func (r *setupRun) folder() (bool, error) {
	if err := r.m.PrepareGateDir(); err != nil {
		return false, err
	}
	rec, ok, err := loadRecord(r.m)
	if err != nil {
		return false, err
	}
	if ok {
		r.rec = rec
		return false, nil
	}
	r.rec = Record{V: recordVersion, Started: r.now().UTC()}
	if err := saveRecord(r.m, r.rec); err != nil {
		return false, err
	}
	if _, exists, err := r.m.GateFile(RecordFile); err != nil || !exists {
		return false, fmt.Errorf("the record does not read back: %v", err)
	}
	return true, nil
}

// openssh: the capability (setup 1), with OpenSSH-Server-In-TCP read before the install and disabled after it.
func (r *setupRun) openssh() (bool, error) {
	changed := false
	if r.rec.OpenSSHRuleBefore == "" {
		st, err := r.m.Rule(OpenSSHRule)
		if err != nil {
			return false, err
		}
		r.rec.OpenSSHRuleBefore = ruleAbsent
		if st.Exists {
			r.rec.OpenSSHRuleBefore = ruleDisabled
			if st.Enabled {
				r.rec.OpenSSHRuleBefore = ruleEnabled
			}
		}
		if err := saveRecord(r.m, r.rec); err != nil {
			return false, err
		}
	}
	name, installed, err := r.m.Capability()
	if err != nil {
		return false, err
	}
	if r.rec.SshdBefore == nil {
		before, err := r.m.Service(gate.SshdService)
		if err != nil {
			return false, err
		}
		r.rec.SshdBefore = &before
	}
	r.rec.CapabilityName = name
	if !installed {
		if err := r.m.AddCapability(name); err != nil {
			return false, fmt.Errorf("install %s: %w", name, err)
		}
		r.rec.CapabilityAdded = true
		changed = true
	}
	st, err := r.m.Rule(OpenSSHRule)
	if err != nil {
		return changed, err
	}
	if st.Exists && st.Enabled {
		if err := r.m.SetRuleEnabled(OpenSSHRule, false); err != nil {
			return changed, err
		}
		changed = true
	}
	// read back
	if _, installed, err := r.m.Capability(); err != nil || !installed {
		return changed, fmt.Errorf("the capability %s is not installed after the install (%v)", name, err)
	}
	if svc, err := r.m.Service(gate.SshdService); err != nil || !svc.Exists {
		return changed, fmt.Errorf("no service sshd after the install (%v)", err)
	}
	if st, err := r.m.Rule(OpenSSHRule); err != nil || st.Enabled {
		return changed, fmt.Errorf("%s is still enabled (%v)", OpenSSHRule, err)
	}
	return changed, nil
}

// blockRule: the block rule (setup 6), enabled from the start, in the shape the gate fingerprints.
func (r *setupRun) blockRule() (bool, error) {
	st, err := r.m.Rule(gate.BlockRuleName)
	if err != nil {
		return false, err
	}
	changed := false
	switch {
	case !st.Exists || st.Shape != gate.BlockRuleShape || !sameSet(st.Remote, BlockRemote):
		if st.Exists {
			if err := r.m.RemoveRule(gate.BlockRuleName); err != nil {
				return false, err
			}
		}
		if err := r.m.CreateBlockRule(); err != nil {
			return false, err
		}
		r.rec.BlockRuleCreated = true
		changed = true
	case !st.Enabled:
		if err := r.m.SetRuleEnabled(gate.BlockRuleName, true); err != nil {
			return false, err
		}
		changed = true
	}
	st, err = r.m.Rule(gate.BlockRuleName)
	switch {
	case err != nil:
		return changed, err
	case !st.Exists || !st.Enabled:
		return changed, fmt.Errorf("the block rule %s is not there and enabled after setup", gate.BlockRuleName)
	case st.Shape != gate.BlockRuleShape:
		return changed, fmt.Errorf("the block rule's shape is %q, want %q", st.Shape, gate.BlockRuleShape)
	case !sameSet(st.Remote, BlockRemote):
		return changed, fmt.Errorf("the block rule's remote addresses are %v, want %v", st.Remote, BlockRemote)
	}
	return changed, nil
}

// account: jules-support (setup 2), an administrator with a random password kept nowhere, hidden on a private PC.
func (r *setupRun) account() (bool, error) {
	sid, exists, err := r.m.User(SupportUser)
	if err != nil {
		return false, err
	}
	if exists && !(r.rec.AccountCreated && r.rec.SupportSID == sid) {
		return false, fmt.Errorf("an account %s (%s) exists that this setup did not create: nothing is done with it", SupportUser, sid)
	}
	changed := !exists
	if sid, err = r.m.CreateSupportUser(); err != nil {
		return false, err
	}
	if !accountSID.MatchString(sid) || sid == r.c.UserSID {
		return true, fmt.Errorf("the new account's SID %q is not a fresh account SID", sid)
	}
	r.rec.AccountCreated, r.rec.SupportSID = true, sid
	if admin, err := r.m.IsAdministrator(sid); err != nil {
		return true, err
	} else if !admin {
		if err := r.m.AddAdministrator(SupportUser); err != nil {
			return true, err
		}
		changed = true
	}
	if hidden, err := r.m.Hidden(SupportUser); err != nil {
		return changed, err
	} else if hidden != r.private {
		if err := r.m.SetHidden(SupportUser, r.private); err != nil {
			return changed, err
		}
		changed = true
	}
	r.rec.Hidden = r.private
	// read back
	if got, ok, err := r.m.User(SupportUser); err != nil || !ok || got != sid {
		return changed, fmt.Errorf("%s does not read back as %s (%s, %v, %v)", SupportUser, sid, got, ok, err)
	}
	if admin, err := r.m.IsAdministrator(sid); err != nil || !admin {
		return changed, fmt.Errorf("%s is not in the Administrators after setup (%v)", SupportUser, err)
	}
	if hidden, err := r.m.Hidden(SupportUser); err != nil || hidden != r.private {
		return changed, fmt.Errorf("%s hidden from the sign-in screen: %v, want %v (%v)", SupportUser, hidden, r.private, err)
	}
	return changed, nil
}

// hostKeys: sshd started once to make its host keys and its stock sshd_config, then stopped (setup 5). The block
// rule is on and OpenSSH-Server-In-TCP off, so the stock server is never reachable.
func (r *setupRun) hostKeys() (bool, error) {
	ok, err := r.m.HostKeysExist()
	if err != nil {
		return false, err
	}
	if ok {
		if _, exists, err := r.m.SSHFile(SshdConfigFile); err != nil || !exists {
			return false, fmt.Errorf("host keys exist but no sshd_config (%v)", err)
		}
		return false, r.sshdStopped()
	}
	if err := r.m.StartService(gate.SshdService); err != nil {
		return false, fmt.Errorf("start sshd for its host keys: %w", err)
	}
	if err := r.m.StopService(gate.SshdService); err != nil {
		return true, fmt.Errorf("stop sshd after its host keys: %w", err)
	}
	if ok, err := r.m.HostKeysExist(); err != nil || !ok {
		return true, fmt.Errorf("no host keys after the first start of sshd (%v)", err)
	}
	if _, exists, err := r.m.SSHFile(SshdConfigFile); err != nil || !exists {
		return true, fmt.Errorf("no sshd_config after the first start of sshd (%v)", err)
	}
	return true, r.sshdStopped()
}

func (r *setupRun) sshdStopped() error {
	st, err := r.m.Service(gate.SshdService)
	if err != nil {
		return err
	}
	if st.Running {
		return errors.New("sshd is running")
	}
	return nil
}

// sshdConfig: the head (setup 3), always made from the original, which the first setup saved with its sha256.
func (r *setupRun) sshdConfig() (bool, error) {
	var orig []byte
	if r.rec.SshdConfigOrigSHA == "" {
		cur, exists, err := r.m.SSHFile(SshdConfigFile)
		if err != nil || !exists {
			return false, fmt.Errorf("no sshd_config to back up (%v)", err)
		}
		if strings.Contains(string(cur), HeadBegin) || strings.Contains(string(cur), MatchBegin) {
			return false, errors.New("sshd_config holds a Jules Fernwartung head, but setup has no original of it: nothing is changed")
		}
		if err := r.m.WriteGateFile(BaselineOrig, cur); err != nil {
			return false, err
		}
		r.rec.SshdConfigOrigSHA = sha(cur)
		if err := saveRecord(r.m, r.rec); err != nil {
			return false, err
		}
		orig = cur
	} else {
		b, exists, err := r.m.GateFile(BaselineOrig)
		if err != nil || !exists || sha(b) != r.rec.SshdConfigOrigSHA {
			return false, fmt.Errorf("setup's copy of the original sshd_config is missing or changed (%v)", err)
		}
		orig = b
	}
	if b, exists, err := r.m.GateFile(BaselineOrig); err != nil || !exists || sha(b) != r.rec.SshdConfigOrigSHA {
		return false, fmt.Errorf("the original sshd_config does not read back from %s (%v)", BaselineOrig, err)
	}
	group, err := r.m.AdminGroupName()
	if err != nil {
		return false, err
	}
	want, err := ApplyHead(orig, group)
	if err != nil {
		return false, err
	}
	cur, _, err := r.m.SSHFile(SshdConfigFile)
	if err != nil {
		return false, err
	}
	changed := sha(cur) != sha(want)
	if changed {
		if err := r.m.WriteSSHFile(SshdConfigFile, want, false); err != nil {
			return true, err
		}
	}
	if err := r.m.SshdTest(); err != nil {
		if werr := r.m.WriteSSHFile(SshdConfigFile, orig, false); werr != nil {
			return true, fmt.Errorf("sshd -t refuses the head (%v), and the original could not be put back: %w", err, werr)
		}
		return true, fmt.Errorf("sshd -t refuses the head, the original is back: %w", err)
	}
	if b, _, err := r.m.SSHFile(SshdConfigFile); err != nil || sha(b) != sha(want) {
		return changed, fmt.Errorf("sshd_config does not read back as written (%v)", err)
	}
	r.rec.SshdConfigSHA = sha(want)
	return changed, r.m.WriteGateFile(BaselineConfig, want)
}

// keyFile: Jules's key in jules_support_authorized_keys (setup 3), owner Administrators, SYSTEM plus Administrators.
func (r *setupRun) keyFile() (bool, error) {
	want := []byte(r.keyLine + "\r\n")
	cur, _, err := r.m.SSHFile(SupportKeysFile)
	if err != nil {
		return false, err
	}
	acl, aclErr := r.m.SSHFileACL(SupportKeysFile)
	changed := sha(cur) != sha(want) || aclErr != nil || checkAdminACL(acl) != nil
	if changed {
		if err := r.m.WriteSSHFile(SupportKeysFile, want, true); err != nil {
			return true, err
		}
	}
	if b, _, err := r.m.SSHFile(SupportKeysFile); err != nil || sha(b) != sha(want) {
		return changed, fmt.Errorf("%s does not read back as written (%v)", SupportKeysFile, err)
	}
	acl, err = r.m.SSHFileACL(SupportKeysFile)
	if err != nil {
		return changed, err
	}
	if err := checkAdminACL(acl); err != nil {
		return changed, fmt.Errorf("%s: %w", SupportKeysFile, err)
	}
	r.rec.SupportKeysSHA = sha(want)
	if err := r.m.WriteGateFile(BaselineSupport, want); err != nil {
		return changed, err
	}
	if admin, exists, err := r.m.SSHFile(AdminKeysFile); err != nil {
		return changed, err
	} else if exists {
		if err := r.m.WriteGateFile(BaselineAdmin, admin); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

// checkAdminACL: owned by the Administrators or SYSTEM, a protected DACL naming only them.
func checkAdminACL(a FileACL) error {
	trusted := func(s string) bool { return s == gate.AdministratorsSID || s == gate.LocalSystemSID }
	if !trusted(a.Owner) {
		return fmt.Errorf("owned by %s, not the Administrators or SYSTEM", a.Owner)
	}
	if !a.Protected {
		return errors.New("the DACL inherits from its folder")
	}
	if len(a.Grantees) == 0 {
		return errors.New("the DACL grants nobody")
	}
	for _, g := range a.Grantees {
		if !trusted(g) {
			return fmt.Errorf("the DACL grants %s", g)
		}
	}
	return nil
}

// effective is the read-back the task's definition of done names: sshd -T for jules-support shows the ProgramData
// key file, disableforwarding yes and only jules-support allowed; for her account AllowUsers refuses her.
func (r *setupRun) effective() (bool, error) {
	e, err := r.m.SshdEffective(SupportUser)
	if err != nil {
		return false, err
	}
	if err := CheckSupportEffective(e); err != nil {
		return false, err
	}
	her, err := r.m.AccountName(r.c.UserSID)
	if err != nil {
		return false, err
	}
	e, err = r.m.SshdEffective(her)
	if err != nil {
		return false, err
	}
	return false, CheckOwnerRefused(e, her)
}

// shell: the SSH shell machine-wide (setup 4), the value before recorded.
func (r *setupRun) shell() (bool, error) {
	if !r.rec.ShellRecorded {
		v, set, err := r.m.DefaultShell()
		if err != nil {
			return false, err
		}
		if set {
			r.rec.ShellBefore = &v
		}
		r.rec.ShellRecorded = true
	}
	want, err := r.m.ShellPath()
	if err != nil {
		return false, err
	}
	cur, set, err := r.m.DefaultShell()
	if err != nil {
		return false, err
	}
	changed := !set || cur != want
	if changed {
		if err := r.m.SetDefaultShell(want); err != nil {
			return true, err
		}
		r.rec.ShellTouched = true
	}
	if got, set, err := r.m.DefaultShell(); err != nil || !set || got != want {
		return changed, fmt.Errorf("DefaultShell reads back as %q, want %q (%v)", got, want, err)
	}
	return changed, nil
}

// service: the gate service (setup 7), not started before its config is written.
func (r *setupRun) service() (bool, error) {
	exe, err := r.m.InstalledExe()
	if err != nil {
		return false, err
	}
	r.exe = exe
	before, err := r.m.Service(gate.ServiceName)
	if err != nil {
		return false, err
	}
	if !before.Exists {
		r.rec.ServiceCreated = true
		if err := saveRecord(r.m, r.rec); err != nil {
			return false, err
		}
	}
	if err := r.m.CreateGateService(exe); err != nil {
		return !before.Exists, err
	}
	st, err := r.m.Service(gate.ServiceName)
	if err != nil {
		return !before.Exists, err
	}
	if !st.Exists || st.StartType != "automatic" {
		return !before.Exists, fmt.Errorf("the gate service does not read back as automatic (%+v)", st)
	}
	return !before.Exists, nil
}

// guardTask: the guard (setup 7) in the gate's task folder.
func (r *setupRun) guardTask() (bool, error) {
	xml, err := GuardTaskXML(r.exe)
	if err != nil {
		return false, err
	}
	existed, err := r.m.TaskExists(TaskFolder, GuardTaskName)
	if err != nil {
		return false, err
	}
	r.rec.addTask(GuardTaskName)
	if err := saveRecord(r.m, r.rec); err != nil {
		return false, err
	}
	if err := r.m.RegisterTask(TaskFolder, GuardTaskName, xml); err != nil {
		return true, err
	}
	if ok, err := r.m.TaskExists(TaskFolder, GuardTaskName); err != nil || !ok {
		return true, fmt.Errorf("the guard task does not read back (%v)", err)
	}
	return !existed, nil
}

// shortcut: her Start-menu entry «Jules Fernwartung», which opens her window ("gate window", t31).
func (r *setupRun) shortcut() (bool, error) {
	st, err := r.m.Shortcut()
	if err != nil {
		return false, err
	}
	ok := func(s ShortcutState) bool {
		return s.Exists && strings.EqualFold(s.Target, r.exe) && s.Args == shortcutArgs && s.ShowCmd == ShortcutShowCmd
	}
	changed := !ok(st)
	if changed {
		if err := r.m.CreateShortcut(r.exe, shortcutArgs); err != nil {
			return true, err
		}
		if !st.Exists {
			r.rec.ShortcutCreated = true
		}
	}
	if st, err := r.m.Shortcut(); err != nil || !ok(st) {
		return changed, fmt.Errorf("the Start-menu entry reads back as %+v, want %s %s started in window state %d (%v)", st, r.exe, shortcutArgs, ShortcutShowCmd, err)
	}
	return changed, nil
}

// sshdService: sshd start type Manual, depending on the gate (setup 5): starting sshd starts the gate first, and sshd
// cannot start while the gate cannot.
func (r *setupRun) sshdService() (bool, error) {
	st, err := r.m.Service(gate.SshdService)
	if err != nil {
		return false, err
	}
	deps := []string{gate.ServiceName}
	for _, d := range st.Deps {
		if !strings.EqualFold(d, gate.ServiceName) {
			deps = append(deps, d)
		}
	}
	changed := st.StartType != "manual" || !containsFold(st.Deps, gate.ServiceName)
	if changed {
		if err := r.m.SetSshdStart("manual", deps); err != nil {
			return true, err
		}
		r.rec.SshdTouched = true
	}
	st, err = r.m.Service(gate.SshdService)
	if err != nil || st.StartType != "manual" || !containsFold(st.Deps, gate.ServiceName) || st.Running {
		return changed, fmt.Errorf("sshd reads back as %+v, want manual, stopped, depending on %s (%v)", st, gate.ServiceName, err)
	}
	return changed, nil
}

// gate: the tamper baseline, the gate's config and its first record in the mode she chose, then the service started;
// read back: the gate answers on its pipe and is zu.
func (r *setupRun) gate() (bool, error) {
	fp, err := r.m.Observe(r.exe)
	if err != nil {
		return false, fmt.Errorf("the fingerprint: %w", err)
	}
	changed := false
	if !fp.EventChannelEnabled {
		// the gate counts a session only with its accept line in OpenSSH/Operational; without the channel it goes deaf
		// and closes, so a baseline with the channel off would be a gate that never opens
		if err := r.m.EnableEventChannel(); err != nil {
			return false, fmt.Errorf("enable OpenSSH/Operational: %w", err)
		}
		changed = true
		if fp, err = r.m.Observe(r.exe); err != nil {
			return changed, fmt.Errorf("the fingerprint: %w", err)
		}
		if !fp.EventChannelEnabled {
			return changed, errors.New("OpenSSH/Operational is still disabled after enabling it")
		}
	}
	cfg := gate.Config{Identity: gate.Identity{OwnerSID: r.c.UserSID, SupportSID: r.rec.SupportSID}, Offered: Offered, Baseline: fp,
		Address: r.address}
	if err := cfg.Validate(); err != nil {
		return false, err
	}
	cb, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return changed, err
	}
	if cur, _, err := r.m.GateFile(GateConfigFile); err != nil {
		return changed, err
	} else if sha(cur) != sha(cb) {
		if err := r.m.WriteGateFile(GateConfigFile, cb); err != nil {
			return false, err
		}
		changed = true
	}
	keep := false
	if b, exists, err := r.m.GateFile(GateStateFile); err != nil {
		return changed, err
	} else if exists {
		var rec gate.Record
		keep = json.Unmarshal(b, &rec) == nil && rec.Validate() == nil && rec.Mode != gate.ModeNicht
	}
	if !keep {
		rb, err := json.MarshalIndent(gate.Record{V: gate.RecordVersion, Mode: r.mode, History: []gate.Visit{}}, "", "  ")
		if err != nil {
			return changed, err
		}
		if err := r.m.WriteGateFile(GateStateFile, rb); err != nil {
			return changed, err
		}
		changed = true
	}
	if err := r.m.StartService(gate.ServiceName); err != nil {
		return changed, fmt.Errorf("start the gate: %w", err)
	}
	var resp gate.Response
	deadline := r.now().Add(gateReadyWait)
	for {
		resp, err = r.m.GateStatus()
		if err == nil && resp.OK && resp.State == gate.Zu {
			break
		}
		if !r.now().Before(deadline) {
			return changed, fmt.Errorf("the gate does not answer zu within %s (state %q, %v)", gateReadyWait, resp.State, err)
		}
		r.sleep(time.Second)
	}
	if st, err := r.m.Rule(gate.BlockRuleName); err != nil || !st.Enabled {
		return changed, fmt.Errorf("the block rule is not on after the gate started (%v)", err)
	}
	if err := r.sshdStopped(); err != nil {
		return changed, err
	}
	r.rec.Done = true
	return changed, nil
}

func sameSet(a, b []string) bool {
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return slices.Equal(x, y)
}

func containsFold(xs []string, s string) bool {
	for _, x := range xs {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
