package support

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func installed(t *testing.T) *fake {
	t.Helper()
	f := newFake(t)
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	// what her helper and the Start-menu window wrote in her profile since
	f.herFiles[herContext().ProfileDir] = []string{"helper.log", `webview\EBWebView\Local State`}
	f.calls = nil
	return f
}

func runRemoval(t *testing.T, f *fake) ([]StepReport, lines) {
	t.Helper()
	var out lines
	now, sleep := testClock()
	reps := Removal{M: f, Now: now, Sleep: sleep}.Remove(herContext().Profiles, out.emit)
	return reps, out
}

func outcomes(reps []StepReport) map[int]Outcome {
	m := map[int]Outcome{}
	for _, r := range reps {
		m[r.N] = r.Outcome
	}
	return m
}

// Setup, then the removal: every step done, and the machine as it was before setup (P12's list, Evidence 9).
func TestRemovalUndoesSetup(t *testing.T) {
	f := installed(t)
	sid := f.users[SupportUser]
	f.procs = 2
	reps, out := runRemoval(t, f)
	for _, r := range reps {
		if r.Outcome != Done {
			t.Errorf("step %d: %s %v", r.N, r.Outcome, r.Err)
		}
	}
	if len(reps) != len(RemoveSteps) || len(out) != len(RemoveSteps) {
		t.Fatalf("%d reports, %d lines", len(reps), len(out))
	}
	for i, l := range out {
		if l.Kind != "change" || l.ID != fmt.Sprintf("%s-%d", RemoveStep, i+1) {
			t.Errorf("line %d: %+v", i, l)
		}
	}
	// the gate is closed first: before it, the removal only reads setup's record
	for _, c := range f.calls[:f.index("GateRemove")] {
		if !strings.HasPrefix(c, "GateFile ") {
			t.Errorf("%q before the gate is closed: %v", c, f.calls)
		}
	}
	if _, ok := f.users[SupportUser]; ok || f.profiles[sid] || f.admins[sid] {
		t.Error("the account or its profile is still there")
	}
	if _, ok := f.sshFiles[SupportKeysFile]; ok {
		t.Error("the key file is still there")
	}
	if string(f.sshFiles[SshdConfigFile]) != stockSshdConfig {
		t.Errorf("sshd_config is not the original:\n%s", f.sshFiles[SshdConfigFile])
	}
	if f.shell != nil || f.hidden[SupportUser] {
		t.Errorf("DefaultShell %v, hidden %v", f.shell, f.hidden[SupportUser])
	}
	if _, ok := f.rules[gate.BlockRuleName]; ok {
		t.Error("the block rule is still there")
	}
	if _, ok := f.rules[OpenSSHRule]; ok || f.capInstalled {
		t.Error("the capability setup added is still there")
	}
	if len(f.tasks[TaskFolder]) > 0 || f.services[gate.ServiceName].Exists || f.shortcut != nil {
		t.Errorf("tasks %v, gate service %+v, shortcut %v", f.tasks, f.services[gate.ServiceName], f.shortcut)
	}
	for _, name := range []string{RecordFile, GateConfigFile, GateStateFile} {
		if _, ok := f.gateFiles[name]; ok {
			t.Errorf("the gate's %s is not put aside", name)
		}
	}
	if len(f.herFiles) != 0 {
		t.Errorf("her gate files are still there: %v", f.herFiles)
	}
	if f.procs != 0 {
		t.Error("jules-support's processes are still there")
	}
}

// Removal step 3's trap (VM 250): the profile stays loaded until the next boot. The step is pending, and after step 8
// emptied the gate's task folder, a one-shot boot task OUTSIDE that folder deletes the profile by SID.
func TestRemovalLeavesTheProfileToABootTask(t *testing.T) {
	f := installed(t)
	sid := f.users[SupportUser]
	f.profileInUse = true
	reps, out := runRemoval(t, f)
	if o := outcomes(reps); o[3] != Pending || o[8] != Done {
		t.Fatalf("outcomes %v (%v)", o, reps)
	}
	if out[2].Kind != "note" || out[2].TextKey != "engine.support_entfernen.3.beim_neustart" {
		t.Errorf("step 3's line %+v", out[2])
	}
	xml, ok := f.tasks[ProfileTaskFolder][ProfileTaskName]
	if !ok {
		t.Fatalf("no boot task; tasks %v", f.tasks)
	}
	if f.index("DeleteTaskFolder "+TaskFolder) > f.index("RegisterTask "+ProfileTaskFolder) {
		t.Errorf("the boot task was made before the gate's folder was emptied: %v", f.calls)
	}
	if script := decodedCommand(t, xml); !strings.Contains(script, "SID='"+sid+"'") || !strings.Contains(script, "Unregister-ScheduledTask") {
		t.Errorf("boot task script:\n%s", script)
	}
	if _, ok := f.users[SupportUser]; ok {
		t.Error("the account is still there")
	}
}

// Removal step 7's trap (VM 250): the capability's own allow-any rule for 22 comes back only if it was enabled before
// setup; setup recorded its state BEFORE the install.
func TestRemovalRestoresTheOpenSSHRuleOnlyAsItWasBeforeSetup(t *testing.T) {
	for _, before := range []bool{true, false} {
		f := newFake(t)
		f.capInstalled = true
		f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "manual"}
		f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: before}
		if _, err := runSetup(t, f, setupArgs()); err != nil {
			t.Fatal(err)
		}
		reps, _ := runRemoval(t, f)
		if r := f.rules[OpenSSHRule]; !r.Exists || r.Enabled != before {
			t.Errorf("before setup %v: after removal %+v (%v)", before, r, reps)
		}
		if f.called("RemoveCapability") || !f.capInstalled {
			t.Error("the capability setup did not add was removed")
		}
		if outcomes(reps)[10] != Kept {
			t.Errorf("step 10: %v", outcomes(reps)[10])
		}
	}
}

// Removal step 8's trap (VM 250): every task in the gate's folder goes, not a fixed list.
func TestRemovalTakesEveryTaskInTheFolder(t *testing.T) {
	f := installed(t)
	f.tasks[TaskFolder]["added later"] = "<Task/>"
	reps, _ := runRemoval(t, f)
	if outcomes(reps)[8] != Done || len(f.tasks[TaskFolder]) != 0 {
		t.Fatalf("step 8 %v, tasks left %v", outcomes(reps)[8], f.tasks[TaskFolder])
	}
	if !f.called("DeleteTask " + TaskFolder + `\added later`) {
		t.Errorf("calls %v", f.calls)
	}
}

// Each step's effect failing on its own: that step is reported failed with the reason, and every other step still
// runs and is done.
func TestRemovalReportsEachFailedStepAndGoesOn(t *testing.T) {
	effects := map[int]string{
		1: "StopService sshd", 2: "EndSupportProcesses", 3: "DeleteUser " + SupportUser, 4: "RemoveSSHFile " + SupportKeysFile,
		5: "WriteSSHFile " + SshdConfigFile, 6: "SetHidden " + SupportUser + " false", 7: "RemoveRule " + gate.BlockRuleName,
		8: "DeleteTask " + TaskFolder + `\` + GuardTaskName, 9: "DeleteService " + gate.ServiceName, 10: "RemoveCapability OpenSSH.Server~~~~0.0.1.0",
		11: "RemoveTree " + herDir(herContext().ProfileDir),
	}
	for n := 1; n <= len(RemoveSteps); n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			f := installed(t)
			f.procs = 1
			s := f.services[gate.SshdService]
			s.Running = true // so step 1 has an sshd to stop
			f.services[gate.SshdService] = s
			f.fail["GateRemove"] = errors.New("no answer") // step 1 must close by itself
			f.fail[effects[n]] = errors.New("planted failure")
			reps, out := runRemoval(t, f)
			o := outcomes(reps)
			if o[n] != Failed {
				t.Fatalf("step %d: %v", n, o[n])
			}
			for m := 1; m <= len(RemoveSteps); m++ {
				if m != n && o[m] == Failed {
					t.Errorf("step %d failed too: %v", m, reps[m-1].Err)
				}
			}
			l := out[n-1]
			if l.Kind != "miss" || l.Args["schritt"] != fmt.Sprint(n) || !strings.Contains(l.Args["fehler"], "planted failure") {
				t.Errorf("line %+v", l)
			}
			if _, ok := f.gateFiles[RecordFile]; !ok {
				t.Error("setup's record was put aside after a failed removal")
			}
		})
	}
}

// Each step's effect claiming success without doing anything: the read-back reports the step failed.
func TestRemovalReadBackCatchesAnEffectThatDidNothing(t *testing.T) {
	lies := map[int]string{
		2: "EndSupportProcesses", 3: "DeleteUser", 4: "RemoveSSHFile " + SupportKeysFile, 5: "WriteSSHFile " + SshdConfigFile,
		6: "SetHidden", 7: "RemoveRule " + gate.BlockRuleName, 8: "DeleteTask", 9: "DeleteService", 10: "RemoveCapability",
		11: "RemoveTree",
	}
	for n, lie := range lies {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			f := installed(t)
			f.procs = 1
			f.lie[lie] = true
			reps, _ := runRemoval(t, f)
			if o := outcomes(reps); o[n] != Failed {
				t.Fatalf("step %d passes with an effect that did nothing: %v", n, o[n])
			}
		})
	}
	// step 1: the gate says zu, but the block rule stays off and sshd keeps running; the direct close is read back
	f := installed(t)
	r := f.rules[gate.BlockRuleName]
	r.Enabled = false
	f.rules[gate.BlockRuleName] = r
	s := f.services[gate.SshdService]
	s.Running = true
	f.services[gate.SshdService] = s
	f.lie["GateRemove"], f.lie["SetRuleEnabled "+gate.BlockRuleName], f.lie["StopService sshd"] = true, true, true
	if reps, _ := runRemoval(t, f); outcomes(reps)[1] != Failed {
		t.Fatalf("step 1 passes while the machine is open: %v", reps[0])
	}
}

// An account jules-support that setup did not create stays: the removal takes only what setup made.
func TestRemovalKeepsAnAccountSetupDidNotCreate(t *testing.T) {
	f := installed(t)
	rec, _, _ := loadRecord(f)
	rec.AccountCreated = false
	if err := saveRecord(f, rec); err != nil {
		t.Fatal(err)
	}
	reps, _ := runRemoval(t, f)
	if outcomes(reps)[3] != Kept || f.called("DeleteUser") {
		t.Fatalf("step 3 %v, calls %v", outcomes(reps)[3], f.calls)
	}
}

// Without setup's record the removal still removes by the fixed names, keeps the capability, and fails step 5 when
// sshd_config holds the head with no original to restore.
func TestRemovalWithoutARecord(t *testing.T) {
	f := installed(t)
	delete(f.gateFiles, RecordFile)
	reps, _ := runRemoval(t, f)
	o := outcomes(reps)
	if o[5] != Failed || o[10] != Kept || o[7] != Done || o[9] != Done {
		t.Fatalf("outcomes %v", o)
	}
	if !f.capInstalled {
		t.Error("the capability went without a record saying setup added it")
	}
}

func TestRemovalValidateTakesNoArguments(t *testing.T) {
	if err := (Removal{}).Validate(map[string]string{}, herContext()); err != nil {
		t.Fatalf("permit: %v", err)
	}
	var r *elevate.Refusal
	if err := (Removal{}).Validate(map[string]string{"keep_account": "1"}, herContext()); !errors.As(err, &r) {
		t.Fatalf("an argument is accepted: %v", err)
	}
}

// The task's error, which the result file carries to her window, names the failed steps.
func TestRemovalRunNamesTheFailedSteps(t *testing.T) {
	f := installed(t)
	f.fail["RemoveSSHFile "+SupportKeysFile] = errors.New("planted failure")
	f.fail["RemoveRule "+gate.BlockRuleName] = errors.New("planted failure")
	now, sleep := testClock()
	var out lines
	err := Removal{M: f, Now: now, Sleep: sleep}.Run(context.Background(), nil, herContext(), out.emit)
	if err == nil || !strings.Contains(err.Error(), "steps failed: 4 (planted failure); 7 (") {
		t.Fatalf("Run: %v", err)
	}
	if len(out) != len(RemoveSteps) {
		t.Errorf("%d lines", len(out))
	}
	if err := (Removal{M: installed(t)}).Run(context.Background(), nil, herContext(), func(engine.Line) {}); err != nil {
		t.Errorf("permit: %v", err)
	}
}

// Every text key the removal emits is in the catalog, in both forms of address, with the placeholders its line fills.
func TestRemovalKeysAreInTheCatalog(t *testing.T) {
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	var reps []StepReport
	for n := 1; n <= len(RemoveSteps); n++ {
		reps = append(reps, StepReport{N: n, Outcome: Done}, StepReport{N: n, Outcome: Kept})
	}
	reps = append(reps, StepReport{N: 3, Outcome: Pending}, StepReport{N: 11, Outcome: Pending}, StepReport{N: 1, Outcome: Failed, Err: errors.New("x")})
	for _, r := range reps {
		l := reportLine(r)
		for _, a := range []i18n.Address{i18n.Du, i18n.Sie} {
			if _, err := c.For(a).EngineText(l.ID, i18n.Key(l.TextKey), l.Args); err != nil {
				t.Errorf("%s (%s): %v", l.TextKey, a, err)
			}
		}
	}
}

// Step 1 when the gate does not answer (it crashed, or was stopped): the removal closes by itself, block rule on and
// sshd stopped, and reads that back.
func TestRemovalClosesByItselfWhenTheGateDoesNotAnswer(t *testing.T) {
	f := installed(t)
	f.fail["GateRemove"] = errors.New("no answer")
	r := f.rules[gate.BlockRuleName]
	r.Enabled = false
	f.rules[gate.BlockRuleName] = r
	s := f.services[gate.SshdService]
	s.Running = true
	f.services[gate.SshdService] = s
	reps, _ := runRemoval(t, f)
	if outcomes(reps)[1] != Done {
		t.Fatalf("step 1: %+v", reps[0])
	}
	iOn, iStop, iNext := f.index("SetRuleEnabled "+gate.BlockRuleName+" true"), f.index("StopService sshd"), f.index("DeleteUser")
	if iOn < 0 || iStop < 0 || iOn > iNext || iStop > iNext {
		t.Errorf("the direct close did not come first: %v", f.calls)
	}
}

// Step 11: what the gate's parts wrote in each user's profile goes, for every profile that has it. She clicked
// "entfernen" in the Start-menu window, so its WebView2 files are in use: they are deleted at the next boot, read back
// from Windows' own list, and the step is pending.
func TestRemovalRemovesHerGateFilesInEveryProfile(t *testing.T) {
	f := installed(t)
	other := `C:\Users\bert`
	f.herFiles[other] = []string{"helper.log"}
	inUse := herDir(herContext().ProfileDir) + `\webview\EBWebView\Local State`
	f.herInUse[inUse] = true
	now, sleep := testClock()
	var out lines
	reps := Removal{M: f, Now: now, Sleep: sleep}.Remove([]string{herContext().ProfileDir, other, `C:\Users\leer`}, out.emit)
	if o := outcomes(reps)[11]; o != Pending {
		t.Fatalf("step 11: %v %v", o, reps[10].Err)
	}
	if l := out[10]; l.Kind != "note" || l.TextKey != "engine.support_entfernen.11.beim_neustart" {
		t.Errorf("step 11's line %+v", l)
	}
	if _, ok := f.herFiles[other]; ok {
		t.Error("the other profile's gate folder is still there")
	}
	if !containsFold(f.bootDeletes, inUse) || !containsFold(f.bootDeletes, herDir(herContext().ProfileDir)) {
		t.Errorf("deletions at boot %v", f.bootDeletes)
	}

	// nothing in use: done; no gate folder anywhere: kept
	f = installed(t)
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Done || len(f.herFiles) != 0 {
		t.Fatalf("step 11: %v, left %v", outcomes(reps)[11], f.herFiles)
	}
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Kept {
		t.Fatalf("a second removal: step 11 %v", outcomes(reps)[11])
	}
}

// A file in use that Windows does not list for deletion at boot is a failure, not pending; a link on the way into a
// profile's gate folder is refused and nothing under it is touched.
func TestRemovalHerGateFilesReadBack(t *testing.T) {
	f := installed(t)
	f.herInUse[herDir(herContext().ProfileDir)+`\helper.log`] = true
	f.lie["DeleteAtBoot"] = true
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Failed || !strings.Contains(reps[10].Err.Error(), "not listed for deletion") {
		t.Fatalf("step 11: %v %v", outcomes(reps)[11], reps[10].Err)
	}
	f = installed(t)
	f.herLink[herContext().ProfileDir] = true
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Failed || f.called("RemoveTree") {
		t.Fatalf("a link on the way: step 11 %v, RemoveTree called %v", outcomes(reps)[11], f.called("RemoveTree"))
	}
}
