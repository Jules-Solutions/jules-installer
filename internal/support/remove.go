package support

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

// Outcome is what one removal step did, as the report lists it.
type Outcome string

const (
	Done    Outcome = "done"    // removed, and read back as removed
	Kept    Outcome = "kept"    // nothing to remove, or not setup's to remove
	Pending Outcome = "pending" // finishes at the next boot (the profile)
	Failed  Outcome = "failed"
)

// StepReport is one step of the removal.
type StepReport struct {
	N       int
	Outcome Outcome
	Err     error
}

// serviceGoneWait bounds the wait for a deleted service to leave the service manager (it stays "marked for deletion"
// while a handle is open).
const serviceGoneWait = 15 * time.Second

// Removal is support-gate.md "Removal" 1 to 10, and 11, the files the gate's parts wrote in each user's profile, as a MachineTask of the elevated phase. Every step reads its result
// back. A step that fails does not stop the next one: each removes its own part, and the report lists each step as
// done, kept, pending or failed.
type Removal struct {
	M     Machine
	Now   func() time.Time
	Sleep func(time.Duration)
}

func (Removal) Step() string { return RemoveStep }

// Validate: the removal takes no arguments.
func (Removal) Validate(args map[string]string, _ elevate.Context) error {
	for _, k := range sortedKeys(args) {
		return &elevate.Refusal{Arg: k, Reason: "the removal takes no arguments"}
	}
	return nil
}

func (x Removal) machine() Machine {
	if x.M != nil {
		return x.M
	}
	return systemMachine()
}

type removeRun struct {
	m        Machine
	rec      Record
	haveRec  bool
	sid      string // jules-support's SID, from the record or by name
	profile  Outcome
	profErr  error // why step 8 could not make the boot task for a profile in use
	now      func() time.Time
	sleep    func(time.Duration)
	reports  []StepReport
	recError error
	profiles []string // every profile folder (elevate.Context.Profiles, from ProfileList)
}

// RemoveSteps is the order of support-gate.md "Removal". The boot task for a profile still in use is made after step 8,
// once the gate's task folder is empty, outside that folder.
var RemoveSteps = []func(*removeRun) (Outcome, error){
	(*removeRun).closeGate,
	(*removeRun).endProcesses,
	(*removeRun).account,
	(*removeRun).keyFile,
	(*removeRun).sshdConfig,
	(*removeRun).userList,
	(*removeRun).rules,
	(*removeRun).tasks,
	(*removeRun).service,
	(*removeRun).capability,
	(*removeRun).herFiles,
}

// Run removes support and reports every step. It returns an error naming the failed steps, if any.
func (x Removal) Run(_ context.Context, _ map[string]string, c elevate.Context, emit func(engine.Line)) error {
	reports := x.Remove(c.Profiles, emit)
	var failed []string
	for _, r := range reports {
		if r.Outcome == Failed {
			failed = append(failed, fmt.Sprintf("%d (%v)", r.N, r.Err))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("support removal, steps failed: %s", strings.Join(failed, "; "))
	}
	return nil
}

// Remove runs the steps for the given profile folders and returns their reports; emit gets one line per step.
func (x Removal) Remove(profiles []string, emit func(engine.Line)) []StepReport {
	if x.machine() == nil {
		reps := []StepReport{{N: 0, Outcome: Failed, Err: ErrNoMachine}}
		emit(reportLine(reps[0]))
		return reps
	}
	r := &removeRun{m: x.machine(), now: x.Now, sleep: x.Sleep, profiles: profiles}
	if r.now == nil {
		r.now = time.Now
	}
	if r.sleep == nil {
		r.sleep = time.Sleep
	}
	r.rec, r.haveRec, r.recError = loadRecord(r.m)
	if r.haveRec {
		r.sid = r.rec.SupportSID
	}
	for i, step := range RemoveSteps {
		n := i + 1
		out, err := step(r)
		if err != nil {
			out = Failed
		}
		if n == 3 {
			r.profile = out
		}
		r.reports = append(r.reports, StepReport{N: n, Outcome: out, Err: err})
	}
	// step 3 stays pending only if step 8 made its boot task
	r.reports[2].Outcome = r.profile
	if r.profErr != nil {
		r.reports[2].Err = r.profErr
	}
	if r.recError != nil {
		r.reports = append([]StepReport{{N: 0, Outcome: Failed, Err: fmt.Errorf("setup's record: %w", r.recError)}}, r.reports...)
	}
	failed := false
	for _, rep := range r.reports {
		failed = failed || rep.Outcome == Failed
	}
	// Setup's record and the gate's config and state are put aside (step 9, the gate uninstalled) only when every step
	// succeeded: a second removal still needs the record (the original sshd_config's hash, whether the capability was
	// setup's), and a new setup then starts clean, her old choice of mode included.
	if !failed {
		suffix := ".entfernt-" + r.now().UTC().Format(removedRecordFmt)
		var errs []error
		for _, name := range []string{GateConfigFile, GateStateFile, RecordFile} {
			_, exists, err := r.m.GateFile(name)
			if err == nil && exists {
				err = r.m.RenameGateFile(name, name+suffix)
			}
			if err == nil {
				_, exists, err = r.m.GateFile(name)
				if err == nil && exists {
					err = errors.New("it is still there")
				}
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("the gate's %s: %w", name, err))
			}
		}
		if len(errs) > 0 {
			for i := range r.reports {
				if r.reports[i].N == 9 {
					r.reports[i].Outcome, r.reports[i].Err = Failed, errors.Join(errs...)
				}
			}
		}
	}
	for _, rep := range r.reports {
		emit(reportLine(rep))
	}
	return r.reports
}

// pendingKind is the line kind of a Pending step, and of no other outcome (FinishesAtBoot reads it).
const pendingKind = "note"

func reportLine(r StepReport) engine.Line {
	n := strconv.Itoa(r.N)
	l := engine.Line{V: 1, Step: RemoveStep, ID: RemoveStep + "-" + n}
	switch r.Outcome {
	case Done:
		l.Kind, l.TextKey = "change", "engine.support_entfernen."+n+".erledigt"
	case Kept:
		l.Kind, l.TextKey = "check", "engine.support_entfernen."+n+".nichts"
	case Pending:
		l.Kind, l.TextKey = pendingKind, "engine.support_entfernen."+n+".beim_neustart"
	default:
		l.Kind, l.TextKey = "miss", "engine.support_entfernen.fehlgeschlagen"
		msg := "unknown"
		if r.Err != nil {
			msg = r.Err.Error()
		}
		l.Args = map[string]string{"schritt": n, "fehler": msg}
	}
	return l
}

// 1. Close the gate: "remove" on its pipe (it closes and locks), then the close made sure of directly: the block rule
// on and sshd stopped. Read back: zu.
func (r *removeRun) closeGate() (Outcome, error) {
	_, pipeErr := r.m.GateRemove() // a gate that is gone or does not answer: the direct close below still runs
	rule, err := r.m.Rule(gate.BlockRuleName)
	if err != nil {
		return Failed, err
	}
	if rule.Exists && !rule.Enabled {
		if err := r.m.SetRuleEnabled(gate.BlockRuleName, true); err != nil {
			return Failed, err
		}
	}
	sshd, err := r.m.Service(gate.SshdService)
	if err != nil {
		return Failed, err
	}
	if sshd.Exists && sshd.Running {
		if err := r.m.StopService(gate.SshdService); err != nil {
			return Failed, err
		}
	}
	rule, err = r.m.Rule(gate.BlockRuleName)
	if err != nil {
		return Failed, err
	}
	sshd, err = r.m.Service(gate.SshdService)
	if err != nil {
		return Failed, err
	}
	if (rule.Exists && !rule.Enabled) || sshd.Running {
		return Failed, fmt.Errorf("not zu after the close: block rule enabled %v, sshd running %v (pipe: %v)", rule.Enabled, sshd.Running, pipeErr)
	}
	if !rule.Exists && !sshd.Exists {
		return Kept, nil
	}
	return Done, nil
}

// 2. End jules-support's processes. Read back: none left.
func (r *removeRun) endProcesses() (Outcome, error) {
	n, err := r.m.SupportProcesses()
	if err != nil {
		return Failed, err
	}
	if n == 0 {
		return Kept, nil
	}
	if err := r.m.EndSupportProcesses(); err != nil {
		return Failed, err
	}
	if n, err = r.m.SupportProcesses(); err != nil || n != 0 {
		return Failed, fmt.Errorf("%d processes of %s left (%v)", n, SupportUser, err)
	}
	return Done, nil
}

// 3. The account and its profile. The profile can be in use until the next boot: then it is pending, and step 8 makes
// a one-shot boot task. An account setup did not create is not removed.
func (r *removeRun) account() (Outcome, error) {
	sid, exists, err := r.m.User(SupportUser)
	if err != nil {
		return Failed, err
	}
	if exists && r.haveRec && !(r.rec.AccountCreated && r.rec.SupportSID == sid) {
		return Kept, nil // not setup's account (setup refused to touch it)
	}
	if exists {
		r.sid = sid
	}
	out := Kept
	if r.sid != "" {
		if has, err := r.m.ProfileExists(r.sid); err != nil {
			return Failed, err
		} else if has {
			if err := r.m.DeleteProfile(r.sid); errors.Is(err, ErrProfileInUse) {
				out = Pending
			} else if err != nil {
				return Failed, err
			} else {
				out = Done
			}
		}
	}
	if exists {
		if err := r.m.DeleteUser(SupportUser); err != nil {
			return Failed, err
		}
		if out == Kept {
			out = Done
		}
	}
	if _, still, err := r.m.User(SupportUser); err != nil || still {
		return Failed, fmt.Errorf("%s is still there (%v)", SupportUser, err)
	}
	if r.sid != "" && out != Pending {
		if has, err := r.m.ProfileExists(r.sid); err != nil || has {
			return Failed, fmt.Errorf("the profile of %s is still there (%v)", r.sid, err)
		}
	}
	return out, nil
}

// 4. The key file. Read back: absent.
func (r *removeRun) keyFile() (Outcome, error) {
	_, exists, err := r.m.SSHFile(SupportKeysFile)
	if err != nil {
		return Failed, err
	}
	if !exists {
		return Kept, nil
	}
	if err := r.m.RemoveSSHFile(SupportKeysFile); err != nil {
		return Failed, err
	}
	if _, exists, err := r.m.SSHFile(SupportKeysFile); err != nil || exists {
		return Failed, fmt.Errorf("%s is still there (%v)", SupportKeysFile, err)
	}
	return Done, nil
}

// 5. sshd_config from setup's copy, checked against its sha256, and the SSH shell as before. Read back: the hashes.
func (r *removeRun) sshdConfig() (Outcome, error) {
	if !r.haveRec || r.rec.SshdConfigOrigSHA == "" {
		cur, exists, err := r.m.SSHFile(SshdConfigFile)
		if err != nil {
			return Failed, err
		}
		if exists && (strings.Contains(string(cur), HeadBegin) || strings.Contains(string(cur), MatchBegin)) {
			return Failed, errors.New("sshd_config holds the head, and setup kept no original to restore")
		}
		return Kept, nil
	}
	orig, exists, err := r.m.GateFile(BaselineOrig)
	if err != nil {
		return Failed, err
	}
	if !exists || sha(orig) != r.rec.SshdConfigOrigSHA {
		return Failed, fmt.Errorf("setup's copy of the original sshd_config is missing or changed")
	}
	if err := r.m.WriteSSHFile(SshdConfigFile, orig, false); err != nil {
		return Failed, err
	}
	if b, _, err := r.m.SSHFile(SshdConfigFile); err != nil || sha(b) != r.rec.SshdConfigOrigSHA {
		return Failed, fmt.Errorf("sshd_config does not read back as the original (%v)", err)
	}
	if r.rec.ShellTouched {
		if r.rec.ShellBefore != nil {
			err = r.m.SetDefaultShell(*r.rec.ShellBefore)
		} else {
			err = r.m.ClearDefaultShell()
		}
		if err != nil {
			return Failed, fmt.Errorf("DefaultShell: %w", err)
		}
		v, set, err := r.m.DefaultShell()
		if err != nil || set != (r.rec.ShellBefore != nil) || (set && v != *r.rec.ShellBefore) {
			return Failed, fmt.Errorf("DefaultShell reads back as %q (set %v), not as before (%v)", v, set, err)
		}
	}
	return Done, nil
}

// 6. The UserList value. Read back: absent.
func (r *removeRun) userList() (Outcome, error) {
	hidden, err := r.m.Hidden(SupportUser)
	if err != nil {
		return Failed, err
	}
	if !hidden {
		return Kept, nil
	}
	if err := r.m.SetHidden(SupportUser, false); err != nil {
		return Failed, err
	}
	if hidden, err := r.m.Hidden(SupportUser); err != nil || hidden {
		return Failed, fmt.Errorf("the UserList value is still there (%v)", err)
	}
	return Done, nil
}

// 7. The block rule goes. OpenSSH-Server-In-TCP stays disabled unless setup found it enabled before the capability
// install. Tailscale-In is never touched. Read back: both.
func (r *removeRun) rules() (Outcome, error) {
	out := Kept
	block, err := r.m.Rule(gate.BlockRuleName)
	if err != nil {
		return Failed, err
	}
	if block.Exists {
		if err := r.m.RemoveRule(gate.BlockRuleName); err != nil {
			return Failed, err
		}
		out = Done
	}
	wantOn := r.haveRec && r.rec.OpenSSHRuleBefore == ruleEnabled
	o, err := r.m.Rule(OpenSSHRule)
	if err != nil {
		return Failed, err
	}
	if o.Exists && o.Enabled != wantOn {
		if err := r.m.SetRuleEnabled(OpenSSHRule, wantOn); err != nil {
			return Failed, err
		}
		out = Done
	}
	if block, err = r.m.Rule(gate.BlockRuleName); err != nil || block.Exists {
		return Failed, fmt.Errorf("the block rule is still there (%v)", err)
	}
	if o, err = r.m.Rule(OpenSSHRule); err != nil || (o.Exists && o.Enabled != wantOn) {
		return Failed, fmt.Errorf("%s enabled %v, want %v (%v)", OpenSSHRule, o.Enabled, wantOn, err)
	}
	return out, nil
}

// 8. Every task in the gate's task folder, then the folder, and sshd's dependency on the gate. Then, if step 3 left
// the profile in use, the one-shot boot task outside that folder. Read back: the folder empty, sshd free of the gate,
// the boot task there.
func (r *removeRun) tasks() (Outcome, error) {
	out := Kept
	names, err := r.m.Tasks(TaskFolder)
	if err != nil {
		return Failed, err
	}
	var errs []error
	for _, n := range names {
		if err := r.m.DeleteTask(TaskFolder, n); err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", n, err))
		}
		out = Done
	}
	if len(names) > 0 || (r.haveRec && len(r.rec.Tasks) > 0) {
		if err := r.m.DeleteTaskFolder(TaskFolder); err != nil {
			errs = append(errs, fmt.Errorf("the folder %s: %w", TaskFolder, err))
		}
	}
	if left, err := r.m.Tasks(TaskFolder); err != nil || len(left) > 0 {
		errs = append(errs, fmt.Errorf("tasks left in %s: %v (%v)", TaskFolder, left, err))
	}
	sshd, err := r.m.Service(gate.SshdService)
	if err != nil {
		errs = append(errs, err)
	} else if sshd.Exists && containsFold(sshd.Deps, gate.ServiceName) {
		var deps []string
		for _, d := range sshd.Deps {
			if !strings.EqualFold(d, gate.ServiceName) {
				deps = append(deps, d)
			}
		}
		start := "manual"
		if r.haveRec && r.rec.SshdBefore != nil && r.rec.SshdBefore.Exists && r.rec.SshdBefore.StartType != "" {
			start = r.rec.SshdBefore.StartType
		}
		if err := r.m.SetSshdStart(start, deps); err != nil {
			errs = append(errs, fmt.Errorf("sshd: %w", err))
		} else if st, err := r.m.Service(gate.SshdService); err != nil || containsFold(st.Deps, gate.ServiceName) {
			errs = append(errs, fmt.Errorf("sshd still depends on the gate (%v)", err))
		}
		out = Done
	}
	if r.profile == Pending {
		if err := r.bootTask(); err != nil {
			r.profile, r.profErr = Failed, fmt.Errorf("the boot task for the profile: %w", err)
			errs = append(errs, r.profErr)
		}
	}
	if len(errs) > 0 {
		return Failed, errors.Join(errs...)
	}
	return out, nil
}

func (r *removeRun) bootTask() error {
	ps, err := r.m.PowerShell()
	if err != nil {
		return err
	}
	xml, err := ProfileTaskXML(ps, r.sid)
	if err != nil {
		return err
	}
	if err := r.m.RegisterTask(ProfileTaskFolder, ProfileTaskName, xml); err != nil {
		return err
	}
	if ok, err := r.m.TaskExists(ProfileTaskFolder, ProfileTaskName); err != nil || !ok {
		return fmt.Errorf("it does not read back (%v)", err)
	}
	return nil
}

// 9. The gate service and the Start-menu entry. Read back: both absent.
func (r *removeRun) service() (Outcome, error) {
	out := Kept
	st, err := r.m.Service(gate.ServiceName)
	if err != nil {
		return Failed, err
	}
	var errs []error
	if st.Exists {
		if st.Running {
			if err := r.m.StopService(gate.ServiceName); err != nil {
				errs = append(errs, fmt.Errorf("stop: %w", err))
			}
		}
		if err := r.m.DeleteService(gate.ServiceName); err != nil {
			errs = append(errs, fmt.Errorf("delete: %w", err))
		}
		out = Done
		deadline := r.now().Add(serviceGoneWait)
		for {
			st, err = r.m.Service(gate.ServiceName)
			if err == nil && !st.Exists {
				break
			}
			if !r.now().Before(deadline) {
				errs = append(errs, fmt.Errorf("the service %s is still there after %s (%v)", gate.ServiceName, serviceGoneWait, err))
				break
			}
			r.sleep(time.Second)
		}
	}
	sc, err := r.m.Shortcut()
	if err != nil {
		errs = append(errs, err)
	} else if sc.Exists {
		if err := r.m.RemoveShortcut(); err != nil {
			errs = append(errs, err)
		} else if still, err := r.m.Shortcut(); err != nil || still.Exists {
			errs = append(errs, fmt.Errorf("the Start-menu entry is still there (%v)", err))
		}
		out = Done
	}
	if len(errs) > 0 {
		return Failed, errors.Join(errs...)
	}
	return out, nil
}

// 10. The OpenSSH capability, only if setup added it. Read back: not installed.
func (r *removeRun) capability() (Outcome, error) {
	if !r.haveRec || !r.rec.CapabilityAdded {
		return Kept, nil
	}
	name, installed, err := r.m.Capability()
	if err != nil {
		return Failed, err
	}
	if !installed {
		return Kept, nil
	}
	if err := r.m.RemoveCapability(name); err != nil {
		return Failed, err
	}
	if _, installed, err := r.m.Capability(); err != nil || installed {
		return Failed, fmt.Errorf("%s is still installed (%v)", name, err)
	}
	return Done, nil
}

// 11. The files the gate's parts wrote in each user's profile: her helper's log and the Start-menu window's WebView2
// folder, under <profile>\AppData\Local\JulesSolutions\gate. Nothing is followed through a link. A file in use (the
// window's WebView2 files: she clicked "entfernen" in that window) is deleted at the next boot, which is read back from
// the list Windows keeps of them; the step is then pending. Read back: every folder gone, or every file left listed
// for deletion at boot.
func (r *removeRun) herFiles() (Outcome, error) {
	out := Kept
	var errs []error
	var pending []string
	for _, p := range r.profiles {
		dir, exists, err := r.m.HerGateDir(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !exists {
			continue
		}
		left, err := r.m.RemoveTree(dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		if out == Kept {
			out = Done
		}
		_, still, err := r.m.HerGateDir(p)
		switch {
		case err != nil:
			errs = append(errs, err)
		case still && len(left) == 0:
			errs = append(errs, fmt.Errorf("%s is still there", dir))
		case !still && len(left) > 0:
			errs = append(errs, fmt.Errorf("%s is gone, but %d of its files are reported in use", dir, len(left)))
		}
		pending = append(pending, left...)
	}
	if len(pending) > 0 && len(errs) == 0 {
		atBoot, err := r.m.DeletesAtBoot()
		if err != nil {
			return Failed, fmt.Errorf("the deletions at the next boot: %w", err)
		}
		for _, p := range pending {
			if !containsFold(atBoot, p) {
				errs = append(errs, fmt.Errorf("%s is in use and not listed for deletion at the next boot", p))
			}
		}
		out = Pending
	}
	if len(errs) > 0 {
		return Failed, errors.Join(errs...)
	}
	return out, nil
}
