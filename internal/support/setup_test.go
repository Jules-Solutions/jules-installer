package support

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func runSetup(t *testing.T, f *fake, args map[string]string) (lines, error) {
	t.Helper()
	var out lines
	now, sleep := testClock()
	x := Setup{M: f, Key: f.key, Now: now, Sleep: sleep}
	if err := x.Prepare(context.Background(), args, herContext()); err != nil {
		return out, err
	}
	return out, x.Run(context.Background(), args, herContext(), out.emit)
}

// A fresh machine: no OpenSSH server, no account, nothing of the gate. Setup does items 1 to 7 without ever starting
// sshd, and reads every change back.
func TestSetupOnAFreshMachine(t *testing.T) {
	f := newFake(t)
	out, err := runSetup(t, f, setupArgs())
	if err != nil {
		t.Fatalf("setup: %v\ncalls: %v", err, f.calls)
	}
	if len(out) != len(SetupSteps) {
		t.Fatalf("%d lines, want one per step (%d): %+v", len(out), len(SetupSteps), out)
	}
	for i, l := range out {
		if SetupSteps[i].id == "wirksam" { // the read-back of sshd -T changes nothing
			if l.Kind != "check" || l.ID != "support-wirksam" || l.Undo != "" {
				t.Errorf("line %d: %+v", i, l)
			}
			continue
		}
		if l.Kind != "change" || l.ID != "support-"+SetupSteps[i].id || l.Undo != RemoveStep || l.Step != SetupStep {
			t.Errorf("line %d: %+v", i, l)
		}
	}
	// the order the safety rests on
	before := func(a, b string) {
		t.Helper()
		ia, ib := f.index(a), f.index(b)
		if ia < 0 || ib < 0 || ia > ib {
			t.Errorf("%q (call %d) must come before %q (call %d)", a, ia, b, ib)
		}
	}
	before("Rule "+OpenSSHRule, "AddCapability")                         // the rule's state BEFORE the install
	before("AddCapability", "SetSshdStart disabled")                     // nothing can start sshd until the gate is there
	before("SetSshdStart disabled", "SetSshdStart manual")               //
	before("CreateGateService", "SetSshdStart manual "+gate.ServiceName) // sshd depends on a service that exists
	before("PrepareTaskFolder "+TaskFolder, "RegisterTask "+TaskFolder)  // the guard never lies in a folder someone else made
	before("RegisterTask "+TaskFolder, "Observe")                        // the baseline sees the guard task
	before("SetSshdStart manual "+gate.ServiceName, "Observe")           // and sshd's dependency
	before("WriteGateFile "+GateConfigFile, "StartService "+gate.ServiceName)
	if f.called("StartService sshd") {
		t.Errorf("setup started sshd: %v", f.calls)
	}

	rec, ok, err := loadRecord(f)
	if err != nil || !ok {
		t.Fatalf("record: %v %v", ok, err)
	}
	if rec.OpenSSHRuleBefore != ruleAbsent || !rec.CapabilityAdded || !rec.AccountCreated || !rec.BlockRuleCreated ||
		!rec.ServiceCreated || !rec.ShortcutCreated || !rec.Done || !rec.Hidden || rec.SupportSID != f.users[SupportUser] {
		t.Errorf("record %+v", rec)
	}
	// the machine as the design wants it
	if r := f.rules[OpenSSHRule]; !r.Exists || r.Enabled {
		t.Errorf("%s: %+v, want there and disabled", OpenSSHRule, r)
	}
	if r := f.rules[gate.BlockRuleName]; !r.Enabled || r.Shape != gate.BlockRuleShape {
		t.Errorf("block rule %+v", r)
	}
	sid := f.users[SupportUser]
	if !f.admins[sid] || !f.hidden[SupportUser] {
		t.Errorf("jules-support: admin %v, hidden %v", f.admins[sid], f.hidden[SupportUser])
	}
	cfg := string(f.sshFiles[SshdConfigFile])
	if !strings.HasPrefix(cfg, HeadBegin) || !strings.Contains(cfg, "Match User "+SupportUser) {
		t.Errorf("sshd_config:\n%s", cfg)
	}
	if string(f.gateFiles[BaselineOrig]) != stockSshdConfig {
		t.Errorf("the original kept is not the stock file:\n%s", f.gateFiles[BaselineOrig])
	}
	if string(f.gateFiles[BaselineConfig]) != cfg {
		t.Error("the gate's repair copy of sshd_config differs from the one written")
	}
	key := string(f.sshFiles[SupportKeysFile])
	if !strings.HasPrefix(key, "ssh-ed25519 ") || !strings.HasSuffix(key, " "+KeyComment+"\r\n") || checkAdminACL(f.acls[SupportKeysFile]) != nil {
		t.Errorf("key file %q, ACL %+v", key, f.acls[SupportKeysFile])
	}
	if f.shell == nil || *f.shell != `C:\Program Files\PowerShell\7\pwsh.exe` {
		t.Errorf("DefaultShell %v", f.shell)
	}
	sshd := f.services[gate.SshdService]
	if sshd.Running || sshd.StartType != "manual" || !containsFold(sshd.Deps, gate.ServiceName) {
		t.Errorf("sshd %+v", sshd)
	}
	if g := f.services[gate.ServiceName]; !g.Running || g.StartType != "automatic" {
		t.Errorf("the gate %+v", g)
	}
	if f.shortcut == nil || f.shortcut.Target != f.exe || f.shortcut.Args != "gate window" || f.shortcut.ShowCmd != 7 {
		t.Errorf("Start-menu entry %v", f.shortcut)
	}
	xml := f.tasks[TaskFolder][GuardTaskName]
	if !strings.Contains(xml, "<MultipleInstancesPolicy>Parallel</MultipleInstancesPolicy>") || !strings.Contains(xml, "<Arguments>gate guard</Arguments>") {
		t.Errorf("guard task:\n%s", xml)
	}
	// the gate's config: the gate itself loads it
	var c gate.Config
	if err := json.Unmarshal(f.gateFiles[GateConfigFile], &c); err != nil || c.Validate() != nil {
		t.Fatalf("config %s: %v %v", f.gateFiles[GateConfigFile], err, c.Validate())
	}
	if c.OwnerSID != herSID || c.SupportSID != sid || len(c.Offered) != 1 || c.Offered[0] != gate.ModeAufAnfrage ||
		!c.Baseline.SshdDependsOnGate || c.Baseline.GuardTaskSHA256 == sha(nil) || c.Baseline.SshdConfigSHA256 != sha([]byte(cfg)) {
		t.Errorf("config %+v", c)
	}
	var st gate.Record
	if err := json.Unmarshal(f.gateFiles[GateStateFile], &st); err != nil || st.Validate() != nil || st.Mode != gate.ModeAufAnfrage || st.Grant {
		t.Errorf("gate record %s: %v", f.gateFiles[GateStateFile], err)
	}
}

// A second run finds everything in place: no change, and the original sshd_config stays the stock file.
func TestSetupAgainChangesNothing(t *testing.T) {
	f := newFake(t)
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	orig := string(f.gateFiles[BaselineOrig])
	cfg := string(f.sshFiles[SshdConfigFile])
	f.calls = nil
	out, err := runSetup(t, f, setupArgs())
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for _, l := range out {
		if l.Kind != "check" && l.ID != "support-konto" && l.ID != "support-tor" {
			t.Errorf("second run changed: %+v", l)
		}
	}
	if string(f.gateFiles[BaselineOrig]) != orig || string(f.sshFiles[SshdConfigFile]) != cfg {
		t.Error("the second run changed the original or the head")
	}
	if f.called("AddCapability") || f.called("CreateBlockRule") || f.called("StartService sshd") {
		t.Errorf("the second run redid work: %v", f.calls)
	}
}

// Setup reads OpenSSH-Server-In-TCP before installing the capability: on a machine where the rule was enabled before
// setup, the record says so, and the rule is still disabled.
func TestSetupRecordsTheOpenSSHRuleAsFoundBefore(t *testing.T) {
	f := newFake(t)
	f.capState = CapInstalled
	f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "disabled"}
	f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: true}
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	rec, _, _ := loadRecord(f)
	if rec.OpenSSHRuleBefore != ruleEnabled || rec.CapabilityAdded || f.rules[OpenSSHRule].Enabled {
		t.Errorf("record %q, added %v; rule now enabled %v", rec.OpenSSHRuleBefore, rec.CapabilityAdded, f.rules[OpenSSHRule].Enabled)
	}
	if rec.SshdBefore == nil || rec.SshdBefore.StartType != "disabled" {
		t.Errorf("sshd before: %+v", rec.SshdBefore)
	}
}

// Setup writes her form of address into the gate's config, and the gate's own loader reads it back. A plan without one
// writes none, which the loader takes too. A later setup with another address replaces it.
func TestSetupWritesHerAddress(t *testing.T) {
	f := newFake(t)
	load := func() gate.Config {
		t.Helper()
		p := filepath.Join(t.TempDir(), GateConfigFile)
		if err := os.WriteFile(p, f.gateFiles[GateConfigFile], 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := gate.LoadConfig(p)
		if err != nil {
			t.Fatalf("the gate refuses the config setup wrote: %v\n%s", err, f.gateFiles[GateConfigFile])
		}
		return c
	}
	for _, a := range append([]i18n.Address{""}, i18n.Addresses...) {
		args := setupArgs()
		if a != "" {
			args[ArgAddress] = string(a)
		}
		if _, err := runSetup(t, f, args); err != nil {
			t.Fatalf("address %q: %v", a, err)
		}
		if c := load(); c.Address != a {
			t.Errorf("address %q: the gate reads %q", a, c.Address)
		}
		if has := strings.Contains(string(f.gateFiles[GateConfigFile]), `"address"`); has != (a != "") {
			t.Errorf("address %q: the config names one: %t", a, has)
		}
	}
}

func TestSetupWithoutAKeyChangesNothing(t *testing.T) {
	if PublicKeyED25519 != "" {
		t.Skip("this build carries a support key")
	}
	f := newFake(t)
	var out lines
	err := Setup{M: f}.Run(context.Background(), setupArgs(), herContext(), out.emit)
	if !errors.Is(err, ErrNoSupportKey) || len(f.calls) != 0 || len(out) != 0 {
		t.Fatalf("err %v, %d calls, %d lines", err, len(f.calls), len(out))
	}
	if !errors.Is(Available(), ErrNoSupportKey) {
		t.Errorf("Available: %v", Available())
	}
}

// An account jules-support that setup did not create (planted, its password known to someone) is not taken over.
func TestSetupRefusesAForeignSupportAccount(t *testing.T) {
	f := newFake(t)
	f.users[SupportUser] = "S-1-5-21-1111111111-2222222222-3333333333-1500"
	_, err := runSetup(t, f, setupArgs())
	refusedWith(t, f, err, "konto")
}

func TestSetupOnAManagedPCLeavesTheAccountVisible(t *testing.T) {
	f := newFake(t)
	args := setupArgs()
	args[ArgPC] = PCManaged
	if _, err := runSetup(t, f, args); err != nil {
		t.Fatal(err)
	}
	if f.hidden[SupportUser] {
		t.Fatal("hidden on a managed PC")
	}
}

func TestSetupPutsTheOriginalBackWhenSshdRefusesTheHead(t *testing.T) {
	f := newFake(t)
	f.sshdTestErr = errors.New("line 3: Bad configuration option")
	_, err := runSetup(t, f, setupArgs())
	if err == nil || !strings.Contains(err.Error(), "sshd_config") {
		t.Fatalf("err %v", err)
	}
	if string(f.sshFiles[SshdConfigFile]) != stockSshdConfig {
		t.Errorf("the original is not back:\n%s", f.sshFiles[SshdConfigFile])
	}
}

// Each step's effect, failing on its own: the run stops at that step, says which, and nothing after it runs.
func TestSetupStopsAtTheStepThatFails(t *testing.T) {
	effects := map[string]string{
		"ordner": "PrepareGateDir", "openssh": "AddCapability " + "OpenSSH.Server~~~~0.0.1.0", "sperrregel": "CreateBlockRule",
		"konto": "CreateSupportUser", "hostkeys": "MakeHostKeys", "sshd_config": "WriteGateFile " + BaselineOrig,
		"schluessel": "WriteSSHFile " + SupportKeysFile, "wirksam": "SshdEffective " + SupportUser + " 127.0.0.1", "shell": "SetDefaultShell " + `C:\Program Files\PowerShell\7\pwsh.exe`,
		"dienst": "CreateGateService " + `C:\Program Files\Jules Solutions\jules-installer.exe`, "waechter": "RegisterTask " + TaskFolder + `\` + GuardTaskName,
		"startmenue": "CreateShortcut", "sshd_dienst": "SetSshdStart manual " + gate.ServiceName, "tor": "StartService " + gate.ServiceName,
	}
	for i, st := range SetupSteps {
		t.Run(st.id, func(t *testing.T) {
			call, ok := effects[st.id]
			if !ok {
				t.Fatalf("no effect named for step %s", st.id)
			}
			f := newFake(t)
			f.fail[call] = errors.New("planted failure")
			out, err := runSetup(t, f, setupArgs())
			if err == nil || !strings.Contains(err.Error(), "step "+st.id+":") || !strings.Contains(err.Error(), "planted failure") {
				t.Fatalf("err %v", err)
			}
			if len(out) != i {
				t.Errorf("%d lines, want %d (the steps before)", len(out), i)
			}
			// Installed rests on this: from the first step on the gate's folder is there, and before it nothing is.
			if there, _ := f.GateDirExists(); there != (i > 0) {
				t.Errorf("stopped at step %d, and the gate's folder is there: %v", i+1, there)
			}
			if i+1 < len(SetupSteps) {
				if next, ok := effects[SetupSteps[i+1].id]; ok && f.called(next) {
					t.Errorf("the next step's effect %q ran", next)
				}
			}
		})
	}
}

// Each step's effect claiming success without doing anything: the read-back catches it.
func TestSetupReadBackCatchesAnEffectThatDidNothing(t *testing.T) {
	lies := map[string]string{
		"openssh": "AddCapability", "sperrregel": "CreateBlockRule", "konto": "AddAdministrator",
		"hostkeys": "MakeHostKeys", "sshd_config": "WriteSSHFile " + SshdConfigFile, "schluessel": "WriteSSHFile " + SupportKeysFile,
		"shell": "SetDefaultShell", "dienst": "CreateGateService", "waechter": "RegisterTask " + GuardTaskName,
		"startmenue": "CreateShortcut", "sshd_dienst": "SetSshdStart manual", "tor": "StartService " + gate.ServiceName,
	}
	for _, st := range SetupSteps {
		lie, ok := lies[st.id]
		if !ok {
			continue // ordner and wirksam change nothing themselves
		}
		t.Run(st.id, func(t *testing.T) {
			f := newFake(t)
			f.lie[lie] = true
			_, err := runSetup(t, f, setupArgs())
			if err == nil || !strings.Contains(err.Error(), "step "+st.id+":") {
				t.Fatalf("an effect that did nothing passes: %v", err)
			}
		})
	}
}

func TestSetupValidate(t *testing.T) {
	c := herContext()
	if err := (Setup{}).Validate(setupArgs(), c); err != nil {
		t.Fatalf("permit: %v", err)
	}
	for name, args := range map[string]map[string]string{
		"ständig (no trusted offer yet)": {ArgMode: string(gate.ModeStaendig), ArgPC: PCPrivate},
		"nicht":                          {ArgMode: string(gate.ModeNicht), ArgPC: PCPrivate},
		"no mode":                        {ArgPC: PCPrivate},
		"no pc":                          {ArgMode: string(gate.ModeAufAnfrage)},
		"another pc":                     {ArgMode: string(gate.ModeAufAnfrage), ArgPC: "firma"},
		"an unknown address":             {ArgMode: string(gate.ModeAufAnfrage), ArgPC: PCPrivate, ArgAddress: "ihr"},
		"an empty address":               {ArgMode: string(gate.ModeAufAnfrage), ArgPC: PCPrivate, ArgAddress: ""},
		"a key":                          {ArgMode: string(gate.ModeAufAnfrage), ArgPC: PCPrivate, "key": "ssh-ed25519 AAAA"},
	} {
		var r *elevate.Refusal
		if err := (Setup{}).Validate(args, c); !errors.As(err, &r) {
			t.Errorf("%s: %v", name, err)
		}
	}
	c.UserSID = "S-1-5-18"
	if err := (Setup{}).Validate(setupArgs(), c); err == nil {
		t.Error("SYSTEM as her is accepted")
	}
}

// Prepare stops sshd before the gate: the program the gate runs from is replaced after it.
func TestSetupPrepareStopsSshdThenTheGate(t *testing.T) {
	f := installed(t)
	f.open()
	if err := (Setup{M: f, Key: f.key}).Prepare(context.Background(), nil, herContext()); err != nil {
		t.Fatal(err)
	}
	if f.index("StopService sshd") < 0 || f.index("StopService sshd") > f.index("StopService "+gate.ServiceName) {
		t.Fatalf("calls %v", f.calls)
	}
}

// Without the support key the elevated phase's Prepare refuses too: sshd and the gate keep running, nothing is touched.
func TestSetupPrepareWithoutAKeyStopsNothing(t *testing.T) {
	if PublicKeyED25519 != "" {
		t.Skip("this build carries a support key")
	}
	f := newFake(t)
	f.services[gate.SshdService] = ServiceState{Exists: true, Running: true}
	f.services[gate.ServiceName] = ServiceState{Exists: true, Running: true}
	err := (Setup{M: f}).Prepare(context.Background(), nil, herContext())
	if !errors.Is(err, ErrNoSupportKey) || len(f.calls) != 0 {
		t.Fatalf("err %v, calls %v", err, f.calls)
	}
}

// The key file must come out owned by the Administrators with a protected DACL naming only SYSTEM and them: a file
// that inherits her rights from its folder would let her, or anything running as her, add a key.
func TestSetupRefusesAKeyFileOthersCanChange(t *testing.T) {
	f := newFake(t)
	f.lie["ACL"] = true // the write leaves the folder's inherited DACL on the file
	_, err := runSetup(t, f, setupArgs())
	if err == nil || !strings.Contains(err.Error(), "step schluessel:") || !strings.Contains(err.Error(), "inherits") {
		t.Fatalf("err %v", err)
	}
	if f.called("SshdEffective") {
		t.Error("setup went on past the key file")
	}
}

// OpenSSH/Operational is the gate's witness of every login: with the channel off the gate goes deaf and closes, so
// setup turns it on before it records the baseline, and fails if it stays off.
func TestSetupTurnsOnTheOpenSSHChannel(t *testing.T) {
	f := newFake(t)
	f.channelOff = true
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	var c gate.Config
	if err := json.Unmarshal(f.gateFiles[GateConfigFile], &c); err != nil || !c.Baseline.EventChannelEnabled || !f.called("SetEventChannel true") {
		t.Fatalf("baseline channel %v, enabled called %v (%v)", c.Baseline.EventChannelEnabled, f.called("SetEventChannel true"), err)
	}
	f = newFake(t)
	f.channelOff, f.lie["SetEventChannel"] = true, true
	if _, err := runSetup(t, f, setupArgs()); err == nil || !strings.Contains(err.Error(), "step tor:") {
		t.Fatalf("a channel that stays off passes: %v", err)
	}
	if _, ok := f.gateFiles[GateConfigFile]; ok {
		t.Error("the config was written with the channel off")
	}
}

// The Start-menu entry starts her window minimized without focus (SW_SHOWMINNOACTIVE): the release binary is a
// console program that frees its console when it is alone on it, and started minimized that console stays out of
// sight. An entry that opens a normal window is replaced; one that still reads back so fails the step.
func TestSetupStartMenuEntryStartsMinimized(t *testing.T) {
	f := newFake(t)
	f.exe = `C:\Program Files\Jules Solutions\jules-installer.exe`
	f.shortcut = &ShortcutState{Exists: true, Target: f.exe, Args: "gate window", ShowCmd: 1}
	out, err := runSetup(t, f, setupArgs())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range out {
		if l.ID == "support-startmenue" && l.Kind != "change" {
			t.Errorf("an entry that opens a normal window was kept: %+v", l)
		}
	}
	if f.shortcut.ShowCmd != 7 {
		t.Fatalf("ShowCmd %d", f.shortcut.ShowCmd)
	}
	f = newFake(t)
	f.lie["ShowCmd"] = true
	if _, err := runSetup(t, f, setupArgs()); err == nil || !strings.Contains(err.Error(), "step startmenue:") {
		t.Fatalf("an entry that opens a normal window passes the read-back: %v", err)
	}
}
