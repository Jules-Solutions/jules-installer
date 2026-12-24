package support

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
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
	f.runs = []string{"an earlier run.json"}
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

func anyFailed(reps []StepReport) bool {
	for _, r := range reps {
		if r.Outcome == Failed {
			return true
		}
	}
	return false
}

func outcomes(reps []StepReport) map[int]Outcome {
	m := map[int]Outcome{}
	for _, r := range reps {
		m[r.N] = r.Outcome
	}
	return m
}

// Setup, then the removal, on a fresh PC, on one whose SSH client had made its folder, and on two that had OpenSSH:
// every step done, and the machine exactly as it was before setup (P12's list, Evidence 9; review finding 13).
func TestRemovalUndoesSetup(t *testing.T) {
	for name, pc := range pcs {
		t.Run(name, func(t *testing.T) {
			f := pc(t)
			before := f.state()
			if _, err := runSetup(t, f, setupArgs()); err != nil {
				t.Fatalf("setup: %v", err)
			}
			f.open()
			f.procs = 2
			f.herFiles[herContext().ProfileDir] = []string{"helper.log"}
			f.runs = []string{"an earlier run.json"}
			f.calls = nil
			reps, out := runRemoval(t, f)
			for _, r := range reps {
				if want := r.Outcome == Done || (strings.HasSuffix(name, " OpenSSH") && r.N == 10 && r.Outcome == Left); !want {
					t.Errorf("step %d: %s %v", r.N, r.Outcome, r.Err)
				}
			}
			if len(reps) != len(RemoveSteps) || len(out) != len(RemoveSteps) {
				t.Fatalf("%d reports, %d lines", len(reps), len(out))
			}
			for i, l := range out {
				if (l.Kind != "change" && l.Kind != "check") || l.ID != fmt.Sprintf("%s-%d", RemoveStep, i+1) {
					t.Errorf("line %d: %+v", i, l)
				}
			}
			if after := f.state(); after != before {
				t.Errorf("not as before setup.\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if len(f.runs) != 0 {
				t.Errorf("results of earlier runs are left: %v", f.runs)
			}
			// sshd is closed first: before it, the removal only reads
			for _, c := range f.calls[:f.index("SetSshdStart disabled")] {
				if !strings.HasPrefix(c, "GateFile ") && !strings.HasPrefix(c, "Service ") {
					t.Errorf("%q before sshd is closed: %v", c, f.calls)
				}
			}
			// the record and the log go last
			if last := f.index("RemoveGateDir"); last < 0 || last != len(f.calls)-2 {
				t.Errorf("the gate's folder is call %d of %d, want the last but its read-back", last, len(f.calls))
			}
		})
	}
}

// Removal step 3's trap (VM 250): the profile stays loaded until the next boot. The step is pending, and a one-shot boot
// task OUTSIDE the gate's task folder, which step 8 removes, deletes the profile by SID. Its folder is made anew for it,
// whatever lay there, so that only SYSTEM and the Administrators can change what runs at the next start.
func TestRemovalLeavesTheProfileToABootTask(t *testing.T) {
	f := installed(t)
	sid := f.users[SupportUser]
	f.profileInUse = true
	f.tasks[ProfileTaskFolder] = map[string]string{ProfileTaskName: "<another/>", "another": "<another/>"}
	reps, out := runRemoval(t, f)
	if o := outcomes(reps); o[3] != Pending || o[8] != Done || o[12] != Done {
		t.Fatalf("outcomes %v (%v)", o, reps)
	}
	if out[2].Kind != "note" || out[2].TextKey != "engine.support_entfernen.3.beim_neustart" {
		t.Errorf("step 3's line %+v", out[2])
	}
	xml, ok := f.tasks[ProfileTaskFolder][ProfileTaskName]
	if !ok || len(f.tasks) != 1 || len(f.tasks[ProfileTaskFolder]) != 1 {
		t.Fatalf("want the boot task alone in its folder; tasks %v", f.tasks)
	}
	if made, set := f.index("PrepareTaskFolder "+ProfileTaskFolder), f.index("RegisterTask "+ProfileTaskFolder+`\`+ProfileTaskName); made < 0 || set < made {
		t.Errorf("the folder is made in call %d, the task in call %d", made, set)
	}
	if script := decodedCommand(t, xml); !strings.Contains(script, "SID='"+sid+"'") || !strings.Contains(script, "DeleteFolder('"+strings.TrimPrefix(ProfileTaskFolder, `\`)+"', 0)") {
		t.Errorf("boot task script:\n%s", script)
	}
	if _, ok := f.users[SupportUser]; ok {
		t.Error("the account is still there")
	}
}

// A profile that cannot be deleted keeps no administrator account on her PC: the account goes first (review finding
// 12). The step has failed all the same, and a second removal finishes it.
func TestRemovalDeletesTheAccountBeforeTheProfile(t *testing.T) {
	f := installed(t)
	sid := f.users[SupportUser]
	f.fail["DeleteProfile "+sid] = errors.New("planted failure")
	if reps, _ := runRemoval(t, f); outcomes(reps)[3] != Failed {
		t.Fatalf("step 3: %v", reps[2])
	}
	if _, ok := f.users[SupportUser]; ok || f.admins[sid] {
		t.Error("the administrator account stays because of its profile")
	}
	delete(f.fail, "DeleteProfile "+sid)
	if reps, _ := runRemoval(t, f); anyFailed(reps) || f.profiles[sid] {
		t.Errorf("the second removal: %v, profile there %v", reps, f.profiles[sid])
	}
}

// Removal step 7's trap (VM 250): the capability's own allow-any rule for 22 comes back only if it was enabled before
// setup; setup recorded its state BEFORE the install. The same for sshd's start type (step 8).
func TestRemovalRestoresTheOpenSSHRuleOnlyAsItWasBeforeSetup(t *testing.T) {
	for _, before := range []bool{true, false} {
		for _, start := range []string{"manual", "disabled"} {
			f := ownOpenSSH(t)
			f.rules[OpenSSHRule] = RuleState{Exists: true, Enabled: before}
			f.services[gate.SshdService] = ServiceState{Exists: true, StartType: start}
			if _, err := runSetup(t, f, setupArgs()); err != nil {
				t.Fatal(err)
			}
			reps, _ := runRemoval(t, f)
			if r := f.rules[OpenSSHRule]; !r.Exists || r.Enabled != before {
				t.Errorf("before setup %v: after removal %+v (%v)", before, r, reps)
			}
			if st := f.services[gate.SshdService]; st.StartType != start || containsFold(st.Deps, gate.ServiceName) {
				t.Errorf("sshd was %s before setup: after removal %+v", start, st)
			}
			if f.called("RemoveCapability") || f.capState != CapInstalled {
				t.Error("the capability setup did not add was removed")
			}
			if outcomes(reps)[10] != Left {
				t.Errorf("step 10: %v", outcomes(reps)[10])
			}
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
}

// Each step's effect failing on its own: that step is reported failed with the reason, and every other step still
// runs and is done. Two exceptions: with sshd still running (step 1) the steps that keep the access shut do nothing
// (review finding 3), and after any failure the record and the log stay (step 12).
func TestRemovalReportsEachFailedStepAndGoesOn(t *testing.T) {
	effects := map[int]string{
		1: "StopService sshd", 2: "EndSupportProcesses", 3: "DeleteUser " + SupportUser, 4: "RemoveSSHFile " + SupportKeysFile,
		5: "WriteSSHFile " + SshdConfigFile, 6: "SetHidden " + SupportUser + " false", 7: "RemoveRule " + gate.BlockRuleName,
		8: "DeleteTaskFolder " + TaskFolder, 9: "DeleteService " + gate.ServiceName, 10: "RemoveCapability OpenSSH.Server~~~~0.0.1.0",
		11: "RemoveHerFiles " + herContext().ProfileDir, 12: "RemoveGateDir",
	}
	for n := 1; n <= len(RemoveSteps); n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			f := installed(t)
			f.open() // so step 1 has an sshd to stop
			f.procs = 1
			f.fail["GateRemove"] = errors.New("no answer") // step 1 must close by itself
			f.fail[effects[n]] = errors.New("planted failure")
			reps, out := runRemoval(t, f)
			o := outcomes(reps)
			if o[n] != Failed {
				t.Fatalf("step %d: %v", n, o[n])
			}
			held := map[int]bool{12: true}
			if n == 1 {
				held = map[int]bool{5: true, 7: true, 8: true, 9: true, 10: true, 12: true}
			}
			for m := 1; m <= len(RemoveSteps); m++ {
				if m == n {
					continue
				}
				if (o[m] == Failed) != held[m] {
					t.Errorf("step %d: %v %v", m, o[m], reps[m-1].Err)
				} else if held[m] && !strings.Contains(reps[m-1].Err.Error(), "not done") {
					t.Errorf("step %d does not say that it did nothing: %v", m, reps[m-1].Err)
				}
			}
			l := out[n-1]
			if l.Kind != "miss" || l.Args["schritt"] != fmt.Sprint(n) || !strings.Contains(l.Args["fehler"], "planted failure") {
				t.Errorf("line %+v", l)
			}
			if _, ok := f.gateFiles[RecordFile]; !ok {
				t.Error("setup's record was put aside after a failed removal")
			}
			if there, _ := f.GateDirExists(); !there {
				t.Error("a part is left, and Installed would say no: the gate's folder is gone")
			}
		})
	}
}

// Each step's effect claiming success without doing anything: the read-back reports the step failed.
func TestRemovalReadBackCatchesAnEffectThatDidNothing(t *testing.T) {
	lies := map[int]string{
		2: "EndSupportProcesses", 3: "DeleteUser", 4: "RemoveSSHFile " + SupportKeysFile, 5: "WriteSSHFile " + SshdConfigFile,
		6: "SetHidden", 7: "RemoveRule " + gate.BlockRuleName, 8: "DeleteTaskFolder", 9: "DeleteService", 10: "RemoveCapability",
		12: "RemoveGateDir",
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
	// step 1: sshd claims to be stopped and disabled, and is not; the block rule claims to be on
	for _, lie := range []string{"StopService sshd", "SetSshdStart disabled", "SetRuleEnabled " + gate.BlockRuleName} {
		f := installed(t)
		f.open()
		f.lie["GateRemove"], f.lie[lie] = true, true
		if reps, _ := runRemoval(t, f); outcomes(reps)[1] != Failed {
			t.Errorf("step 1 passes although %q did nothing: %v", lie, reps[0])
		}
	}
}

// An account jules-support that setup did not create stays: the removal takes only what setup made.
func TestRemovalKeepsAnAccountSetupDidNotCreate(t *testing.T) {
	f := installed(t)
	rec, _, _ := loadRecord(f)
	rec.SupportSID = "S-1-5-21-1111111111-2222222222-3333333333-1500" // setup's own went, and this one came after it
	if err := saveRecord(f, rec); err != nil {
		t.Fatal(err)
	}
	f.procs = 1
	reps, out := runRemoval(t, f)
	if o := outcomes(reps); o[2] != Kept || o[3] != Left || f.called("DeleteUser") || f.called("EndSupportProcesses") {
		t.Fatalf("outcomes %v, calls %v", o, f.calls)
	}
	if out[2].TextKey != "engine.support_entfernen.3.bleibt" {
		t.Errorf("step 3's line %+v", out[2])
	}
}

// Without setup's record nobody can say what was there before setup. The removal closes, takes what carries the gate's
// own names, and leaves the account, OpenSSH and its rule. An account jules-support, or a head without its original, is
// a failure, so she is not told that everything is gone (review finding 12).
func TestRemovalWithoutARecord(t *testing.T) {
	f := installed(t)
	f.open()
	delete(f.gateFiles, RecordFile)
	reps, _ := runRemoval(t, f)
	want := map[int]Outcome{1: Done, 2: Kept, 3: Failed, 4: Done, 5: Failed, 6: Done, 7: Done, 8: Done, 9: Done, 10: Left, 11: Done, 12: Failed}
	if o := outcomes(reps); fmt.Sprint(o) != fmt.Sprint(want) {
		t.Fatalf("outcomes %v, want %v", o, want)
	}
	if _, ok := f.users[SupportUser]; !ok || f.capState != CapInstalled || f.called("SetRuleEnabled "+OpenSSHRule) {
		t.Error("the account, OpenSSH or its rule was touched without a record")
	}
	if st := f.services[gate.SshdService]; st.Running || st.StartType != "disabled" {
		t.Errorf("sshd %+v, want closed", st)
	}
}

// A second removal after a complete one has no record. On a PC with its own OpenSSH, in use again since, it changes
// nothing and stops nothing.
func TestASecondRemovalLeavesHerOwnOpenSSHAlone(t *testing.T) {
	f := ownOpenSSH(t)
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	if reps, _ := runRemoval(t, f); anyFailed(reps) {
		t.Fatalf("the first removal: %v", reps)
	}
	s := f.services[gate.SshdService]
	s.StartType, s.Running = "automatic", true
	f.services[gate.SshdService] = s
	before := f.state()
	reps, _ := runRemoval(t, f)
	if anyFailed(reps) || f.state() != before {
		t.Fatalf("%v\nbefore:\n%s\nafter:\n%s", reps, before, f.state())
	}
}

// The removal takes what the support made in %ProgramData%\ssh, by name. What she or her IT put there since stays: her
// keys, and on a PC that had OpenSSH the settings, if they are no longer Windows' own.
func TestRemovalLeavesWhatShePutIntoTheSSHFolder(t *testing.T) {
	var f *fake
	for name, pc := range map[string]func(*testing.T) *fake{"fresh": newFake, "unused OpenSSH": unusedOpenSSH} {
		f = pc(t)
		if _, err := runSetup(t, f, setupArgs()); err != nil {
			t.Fatal(err)
		}
		f.open()
		f.sshFiles[AdminKeysFile] = []byte("ssh-ed25519 AAAA her-own\r\n")
		if reps, _ := runRemoval(t, f); anyFailed(reps) {
			t.Fatalf("%s: %v", name, reps)
		}
		if got := sortedKeys(f.sshFiles); !f.sshDir || !slices.Equal(got, []string{AdminKeysFile}) {
			t.Errorf("%s: the folder is there %v, with %v; want her keys alone", name, f.sshDir, got)
		}
	}

	r := &removeRun{m: f, rec: Record{SSHDirBefore: &SSHDirState{}, StockConfigSHA: sha([]byte(stockSshdConfig))}}
	for text, ours := range map[string]bool{stockSshdConfig: true, stockSshdConfig + "Banner x\r\n": false} {
		f.sshFiles[SshdConfigFile] = []byte(text)
		if got, err := r.broughtSSHFile(SshdConfigFile); err != nil || got != ours {
			t.Errorf("settings that end in %q are the support's: %v (%v), want %v", text[len(text)-10:], got, err, ours)
		}
	}
}

// A record that cannot be read is no missing record: the removal says so, and keeps it.
func TestRemovalWithAnUnreadableRecord(t *testing.T) {
	f := installed(t)
	f.gateFiles[RecordFile] = []byte("{")
	reps, out := runRemoval(t, f)
	if reps[0].N != 0 || reps[0].Outcome != Failed || len(out) != len(RemoveSteps)+1 {
		t.Fatalf("reports %v", reps)
	}
	if _, ok := f.gateFiles[RecordFile]; !ok || f.called("DeleteUser") {
		t.Error("the unreadable record, or the account, is gone")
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
	reps = append(reps, StepReport{N: 3, Outcome: Left}, StepReport{N: 10, Outcome: Left}, StepReport{N: 3, Outcome: Pending},
		StepReport{N: 10, Outcome: Pending}, StepReport{N: 11, Outcome: OnClose}, StepReport{N: 1, Outcome: Failed, Err: errors.New("x")})
	for _, r := range reps {
		l := reportLine(r)
		for _, a := range []i18n.Address{i18n.Du, i18n.Sie} {
			if _, err := c.For(a).EngineText(l.ID, i18n.Key(l.TextKey), l.Args); err != nil {
				t.Errorf("%s (%s): %v", l.TextKey, a, err)
			}
		}
	}
}

// Step 1 closes by itself when the gate does not answer (it crashed, or was stopped), sshd first, whatever the
// firewall says: an unreadable firewall must not skip the stop (review finding 3).
func TestRemovalClosesByItself(t *testing.T) {
	f := installed(t)
	f.open()
	f.fail["GateRemove"] = errors.New("no answer")
	reps, _ := runRemoval(t, f)
	if outcomes(reps)[1] != Done {
		t.Fatalf("step 1: %+v", reps[0])
	}
	iStop, iGate, iOn := f.index("StopService sshd"), f.index("GateRemove"), f.index("SetRuleEnabled "+gate.BlockRuleName+" true")
	if iStop < 0 || iStop > iGate || iGate > iOn || iOn > f.index("DeleteUser") {
		t.Errorf("stop sshd (%d), ask the gate (%d), block rule on (%d), then the rest: %v", iStop, iGate, iOn, f.calls)
	}

	f = installed(t)
	f.open()
	f.fail["GateRemove"], f.fail["Rule "+gate.BlockRuleName] = errors.New("no answer"), errors.New("the firewall does not answer")
	reps, _ = runRemoval(t, f)
	if o := outcomes(reps); o[1] != Failed || o[7] != Failed || o[12] != Failed {
		t.Errorf("an unreadable firewall is not reported: %v", o)
	}
	if st := f.services[gate.SshdService]; st.Running {
		t.Error("sshd still runs because the firewall did not answer")
	}
}

// Review finding 3's probe: a grant open, a gate that does not answer and an sshd that will not stop. What keeps the
// access shut stays, and so does the record.
func TestRemovalKeepsTheProtectionWhileSshdRuns(t *testing.T) {
	f := installed(t)
	f.open()
	f.procs = 1
	f.fail["GateRemove"], f.fail["StopService sshd"] = errors.New("no answer"), errors.New("it will not stop")
	reps, _ := runRemoval(t, f)
	if !anyFailed(reps) || f.services[gate.SshdService].StartType != "disabled" {
		t.Errorf("reports %v, sshd %+v", reps, f.services[gate.SshdService])
	}
	protected(t, f)
	if _, ok := f.users[SupportUser]; ok || f.procs != 0 {
		t.Error("the account or its processes stay, which do not depend on sshd")
	}
	delete(f.fail, "GateRemove")
	delete(f.fail, "StopService sshd")
	if reps, _ := runRemoval(t, f); anyFailed(reps) {
		t.Errorf("the second removal does not finish: %v", reps)
	}
}

// Step 11: what the gate's parts wrote in each user's profile goes, for every profile that has it. She clicked
// "entfernen" in the Start-menu window, so it holds files: it removes them itself when it closes. Nothing is left to
// Windows for the next boot (review finding 6a).
func TestRemovalRemovesHerGateFilesInEveryProfile(t *testing.T) {
	f := installed(t)
	other := `C:\Users\bert`
	f.herFiles[other] = []string{"helper.log"}
	f.herInUse[herContext().ProfileDir] = true
	now, sleep := testClock()
	var out lines
	reps := Removal{M: f, Now: now, Sleep: sleep}.Remove([]string{herContext().ProfileDir, other, `C:\Users\leer`}, out.emit)
	if o := outcomes(reps); o[11] != OnClose || o[12] != Done {
		t.Fatalf("outcomes %v (%v)", o, reps)
	}
	if l := out[10]; l.Kind != "note" || l.TextKey != "engine.support_entfernen.11.beim_schliessen" {
		t.Errorf("step 11's line %+v", l)
	}
	if FinishesAtBoot(elevate.StepResult{Lines: out}) {
		t.Error("her window says that a rest goes at the next boot, and nothing does")
	}
	if _, ok := f.herFiles[other]; ok {
		t.Error("the other profile's gate folder is still there")
	}

	// nothing in use: done; no gate folder anywhere: kept
	f = installed(t)
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Done || len(f.herFiles) != 0 {
		t.Fatalf("step 11: %v, left %v", outcomes(reps)[11], f.herFiles)
	}
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Kept || outcomes(reps)[12] != Kept {
		t.Fatalf("a second removal: %v", reps)
	}
	// a link on the way into a profile's gate folder is a failure
	f = installed(t)
	f.herLink[herContext().ProfileDir] = true
	if reps, _ := runRemoval(t, f); outcomes(reps)[11] != Failed {
		t.Fatalf("a link on the way: step 11 %v", outcomes(reps)[11])
	}
}

// Windows can finish the uninstall at the next restart only: the step says so instead of "deinstalliert".
func TestRemovalSaysWhenTheUninstallNeedsARestart(t *testing.T) {
	f := installed(t)
	f.removedState = CapUninstallPending
	reps, out := runRemoval(t, f)
	if o := outcomes(reps); o[10] != Pending || o[12] != Done || !FinishesAtBoot(elevate.StepResult{Lines: out}) {
		t.Fatalf("outcomes %v", o)
	}
}

// What lay in %ProgramData%\ssh before setup stays; what setup's OpenSSH put there goes, host keys and logs included.
func TestRemovalTakesOnlySetupsSSHFiles(t *testing.T) {
	f := newFake(t)
	f.sshDir = true
	f.sshFiles["ssh_known_hosts"] = []byte("hers")
	before := f.state()
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	f.sshFiles["logs"] = []byte("written by sshd")
	if reps, _ := runRemoval(t, f); anyFailed(reps) || f.state() != before {
		t.Fatalf("%v\nbefore:\n%s\nafter:\n%s", reps, before, f.state())
	}
	// a file that does not go is a failure
	f = newFake(t)
	f.sshDir = true
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	f.lie["RemoveFromSSHDir"] = true
	if reps, _ := runRemoval(t, f); outcomes(reps)[10] != Failed {
		t.Errorf("step 10 passes with the host keys still there: %v", reps[9])
	}
}

// The gate's Repair can be interrupted while its stand-in for the block rule is up. The stand-in would keep port 22 shut
// while the gate is open, and stay on the PC after the removal: the next setup takes it away, and so does the removal.
func TestALeftStandInOfTheBlockRuleGoes(t *testing.T) {
	left := RuleState{Exists: true, Enabled: true, Shape: gate.BlockRuleShape, Remote: BlockRemote}
	f := newFake(t)
	before := f.state()
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	f.rules[gate.BlockRuleStandInName] = left
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatalf("setup again: %v", err)
	}
	if _, there := f.rules[gate.BlockRuleStandInName]; there || !f.rules[gate.BlockRuleName].Enabled {
		t.Errorf("after the setup: %+v", f.rules)
	}
	f.rules[gate.BlockRuleStandInName] = left
	if reps, _ := runRemoval(t, f); anyFailed(reps) || f.state() != before {
		t.Errorf("removal %v\nbefore:\n%s\nafter:\n%s", reps, before, f.state())
	}
}

// A setup that is ended while it writes in %ProgramData%\ssh leaves the half-written file: seen on a real machine, where
// the kill fell between the write and the rename. The next setup takes it away, and so does the removal; what lay there
// before setup, and what is not setup's, stays.
func TestHalfWrittenSSHFilesGo(t *testing.T) {
	ours := []string{SshdConfigFile + ".jules-new", SupportKeysFile + ".jules-new"}
	rsa, ecdsa := []string{"ssh_host_rsa_key.Ab12Cd34Ef", "ssh_host_rsa_key.pub.Zz98Yy76Xx"}, []string{"ssh_host_ecdsa_key.Qq11Ww22Ee"}
	all := maps.Clone(pcs)
	all["own OpenSSH with an RSA host key alone"] = func(t *testing.T) *fake {
		f := ownOpenSSH(t)
		delete(f.sshFiles, HostKeyFile)
		f.sshFiles["ssh_host_rsa_key"], f.sshFiles["ssh_host_rsa_key.pub"] = []byte("her host key"), []byte("its public half")
		return f
	}
	for name, pc := range all {
		t.Run(name, func(t *testing.T) {
			f := pc(t)
			hadDir := f.sshDir
			left, hers := slices.Clone(ours), []string{"sshd_config.bak", "sshd_config.jules-new2"}
			_, ed25519 := f.sshFiles[HostKeyFile]
			_, herRSA := f.sshFiles["ssh_host_rsa_key"]
			switch {
			case ed25519: // ssh-keygen never ran for setup here: such a name is a copy of hers
				hers = slices.Concat(hers, rsa, ecdsa)
			case herRSA: // it ran, and left her RSA key alone
				left, hers = slices.Concat(left, ecdsa), slices.Concat(hers, rsa)
			default:
				left = slices.Concat(left, rsa, ecdsa)
			}
			plant := func(names []string) {
				for _, n := range names {
					f.sshFiles[n] = []byte("half")
				}
			}
			there := func(names []string) (n int) {
				for _, x := range names {
					if _, ok := f.sshFiles[x]; ok {
						n++
					}
				}
				return n
			}
			if hadDir {
				f.sshFiles["ssh_host_rsa_key.backup2025"] = []byte("hers, from before")
			}
			before := f.state()
			if _, err := runSetup(t, f, setupArgs()); err != nil {
				t.Fatal(err)
			}
			plant(left)
			plant(hers)
			if _, err := runSetup(t, f, setupArgs()); err != nil {
				t.Fatalf("setup again: %v", err)
			}
			if there(left) != 0 || there(hers) != len(hers) {
				t.Errorf("after the setup: %d of %v, %d of her %v", there(left), left, there(hers), hers)
			}
			plant(left)
			if reps, _ := runRemoval(t, f); anyFailed(reps) || there(left) != 0 || there(hers) != len(hers) {
				t.Errorf("removal %v: %d of %v, %d of her %v", reps, there(left), left, there(hers), hers)
			}
			for _, n := range hers {
				delete(f.sshFiles, n)
			}
			f.sshDir = hadDir // her files kept the folder
			if after := f.state(); after != before {
				t.Errorf("not as before\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}
