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
	Done    Outcome = "done"     // removed, and read back as removed
	Kept    Outcome = "kept"     // there is nothing to remove
	Left    Outcome = "left"     // it is there and stays: setup did not make it
	Pending Outcome = "pending"  // Windows finishes it at the next boot (the profile, the capability)
	OnClose Outcome = "on-close" // her open window holds files, and removes them itself when it closes
	Failed  Outcome = "failed"
)

// StepReport is one step of the removal.
type StepReport struct {
	N       int
	Outcome Outcome
	Err     error
}

// serviceGoneWait bounds the wait for a deleted service to leave the service manager (it stays "marked for deletion"
// while a handle is open), and gateDirWait the wait for the ended gate to let go of its log.
const (
	serviceGoneWait = 15 * time.Second
	gateDirWait     = 15 * time.Second
)

// Removal is support-gate.md "Removal" 1 to 10, then 11, the files the gate's parts wrote in each user's profile, and
// 12, the gate's own folder, as a MachineTask of the elevated phase. Every step reads its result back.
//
// A step that fails does not stop the next one, with one exception: the steps that take away what keeps the access
// shut (whileClosed) do nothing until sshd is stopped and cannot start. So whatever fails, the PC ends closed.
//
// Without setup's record the removal cannot tell what was there before setup. It then removes only what carries the
// gate's own names, and leaves the account, the OpenSSH rule and an sshd without the gate's marks alone.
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
	ours     bool   // sshd is setup's to stop and to change (step 1)
	open     error  // why sshd is not known to be stopped and unable to start; nil: the PC is closed (step 1)
	now      func() time.Time
	sleep    func(time.Duration)
	reports  []StepReport
	recError error
	profiles []string // every profile folder (elevate.Context.Profiles, from ProfileList)
}

// RemoveSteps is the order of support-gate.md "Removal".
var RemoveSteps = []func(*removeRun) (Outcome, error){
	(*removeRun).closeGate,
	(*removeRun).endProcesses,
	(*removeRun).account,
	(*removeRun).keyFile,
	whileClosed((*removeRun).sshdConfig),
	(*removeRun).userList,
	whileClosed((*removeRun).rules),
	whileClosed((*removeRun).tasks),
	whileClosed((*removeRun).service),
	whileClosed((*removeRun).capability),
	(*removeRun).herFiles,
	(*removeRun).gateDir,
}

// whileClosed is a step that takes away part of what keeps the access shut: the sshd settings that let only
// jules-support in, the block rule, the guard, the gate. It does nothing, and says why, while sshd runs.
func whileClosed(step func(*removeRun) (Outcome, error)) func(*removeRun) (Outcome, error) {
	return func(r *removeRun) (Outcome, error) {
		err := r.open
		if err == nil && r.ours {
			var st ServiceState
			if st, err = r.m.Service(gate.SshdService); err == nil && st.Running {
				err = errors.New("sshd runs again")
			}
		}
		if err != nil {
			return Failed, fmt.Errorf("not done, because the access is not closed: %w", err)
		}
		return step(r)
	}
}

// failed reports whether a step so far has failed.
func (r *removeRun) failed() bool {
	for _, rep := range r.reports {
		if rep.Outcome == Failed {
			return true
		}
	}
	return false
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
	if r.recError != nil {
		r.reports = append(r.reports, StepReport{N: 0, Outcome: Failed, Err: fmt.Errorf("setup's record: %w", r.recError)})
	}
	if r.haveRec {
		r.sid = r.rec.SupportSID
	}
	for i, step := range RemoveSteps {
		out, err := step(r)
		if err != nil {
			out = Failed
		}
		r.reports = append(r.reports, StepReport{N: i + 1, Outcome: out, Err: err})
	}
	for _, rep := range r.reports {
		emit(reportLine(rep))
	}
	return r.reports
}

// atBoot ends the text key of a Pending step, and of no other outcome (FinishesAtBoot reads it).
const atBoot = ".beim_neustart"

func reportLine(r StepReport) engine.Line {
	n := strconv.Itoa(r.N)
	l := engine.Line{V: 1, Step: RemoveStep, ID: RemoveStep + "-" + n}
	switch r.Outcome {
	case Done:
		l.Kind, l.TextKey = "change", "engine.support_entfernen."+n+".erledigt"
	case Kept:
		l.Kind, l.TextKey = "check", "engine.support_entfernen."+n+".nichts"
	case Left:
		l.Kind, l.TextKey = "check", "engine.support_entfernen."+n+".bleibt"
	case Pending:
		l.Kind, l.TextKey = "note", "engine.support_entfernen."+n+atBoot
	case OnClose:
		l.Kind, l.TextKey = "note", "engine.support_entfernen."+n+".beim_schliessen"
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

// 1. Close: sshd first, disabled and stopped, whatever the gate or the firewall answers. Then "remove" on the gate's
// pipe (it closes and locks), and the block rule on. Read back: sshd stopped and disabled, the block rule on.
func (r *removeRun) closeGate() (Outcome, error) {
	var errs []error
	if r.open = r.closeSshd(); r.open != nil {
		errs = append(errs, r.open)
	}
	_, pipeErr := r.m.GateRemove() // a gate that is gone or does not answer: the direct close still holds
	rule, err := r.m.Rule(gate.BlockRuleName)
	if err == nil && rule.Exists && !rule.Enabled {
		if err = r.m.SetRuleEnabled(gate.BlockRuleName, true); err == nil {
			if rule, err = r.m.Rule(gate.BlockRuleName); err == nil && !rule.Enabled {
				err = errors.New("it is still off")
			}
		}
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("the block rule: %w", err))
	}
	if r.ours && r.open == nil { // read last: the gate may have been about to open
		if r.open = r.sshdShut(); r.open != nil {
			errs = append(errs, r.open)
		}
	}
	if len(errs) > 0 {
		return Failed, fmt.Errorf("%w (the gate's answer: %v)", errors.Join(errs...), pipeErr)
	}
	if !r.ours && !rule.Exists {
		return Kept, nil
	}
	return Done, nil
}

// closeSshd disables and stops an sshd that is setup's, and says whether it is (r.ours). It is setup's by the record,
// by its dependency on the gate, or by the head in its settings; another one is left alone.
func (r *removeRun) closeSshd() error {
	st, err := r.m.Service(gate.SshdService)
	if err != nil {
		if r.haveRec && ownSshd(r.rec, ServiceState{}) {
			r.ours = true
			err = errors.Join(err, r.m.StopService(gate.SshdService)) // stopped unseen; the read-back decides
		}
		return fmt.Errorf("whether sshd runs could not be read: %w", err)
	}
	if !st.Exists {
		return nil
	}
	r.ours = ownSshd(r.rec, st)
	if !r.ours {
		cfg, _, err := r.m.SSHFile(SshdConfigFile)
		if err != nil {
			return fmt.Errorf("whose sshd this is could not be read: %w", err)
		}
		r.ours = hasHead(cfg)
	}
	if !r.ours {
		return nil
	}
	var errs []error
	if st.StartType != "disabled" {
		if err := r.m.SetSshdStart("disabled", st.Deps); err != nil {
			errs = append(errs, fmt.Errorf("disable sshd: %w", err))
		}
	}
	if st.Running {
		if err := r.m.StopService(gate.SshdService); err != nil {
			errs = append(errs, fmt.Errorf("stop sshd: %w", err))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return r.sshdShut()
}

func (r *removeRun) sshdShut() error {
	st, err := r.m.Service(gate.SshdService)
	switch {
	case err != nil:
		return fmt.Errorf("whether sshd runs could not be read: %w", err)
	case st.Running:
		return errors.New("sshd still runs")
	case st.Exists && st.StartType != "disabled":
		return fmt.Errorf("sshd can still be started (%s)", st.StartType)
	}
	return nil
}

// 2. End jules-support's processes: a session outlives sshd's stop. Read back: none left.
func (r *removeRun) endProcesses() (Outcome, error) {
	if sid, exists, err := r.m.User(SupportUser); err != nil {
		return Failed, err
	} else if exists && r.haveRec && !r.rec.ownsAccount(sid) {
		return Kept, nil // someone else's account
	}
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

// 3. The account, then its profile: a profile that cannot be deleted must not keep an administrator account on her PC.
// The profile can be in use until the next boot; then a one-shot boot task deletes it, and the step is pending. The
// task lies outside the gate's task folder, which step 8 removes.
//
// An account that the record says is not setup's stays. Without a record nobody can say whose it is: it stays, and the
// step fails, so she is not told that support is gone while an administrator account of that name is there.
func (r *removeRun) account() (Outcome, error) {
	sid, exists, err := r.m.User(SupportUser)
	if err != nil {
		return Failed, err
	}
	out := Kept
	if exists {
		if !r.haveRec {
			return Failed, fmt.Errorf("an account %s is there, and setup's record of whose it is is not: it stays", SupportUser)
		}
		if !r.rec.ownsAccount(sid) {
			return Left, nil
		}
		r.sid = sid
		if err := r.m.DeleteUser(SupportUser); err != nil {
			return Failed, err
		}
		if _, still, err := r.m.User(SupportUser); err != nil || still {
			return Failed, fmt.Errorf("%s is still there (%v)", SupportUser, err)
		}
		out = Done
	}
	if r.sid == "" {
		return out, nil
	}
	has, err := r.m.ProfileExists(r.sid)
	if err != nil {
		return Failed, fmt.Errorf("the profile of %s: %w", r.sid, err)
	}
	if !has {
		return out, nil
	}
	if err := r.m.DeleteProfile(r.sid); errors.Is(err, ErrProfileInUse) {
		if err := r.bootTask(); err != nil {
			return Failed, fmt.Errorf("the boot task for the profile: %w", err)
		}
		return Pending, nil
	} else if err != nil {
		return Failed, fmt.Errorf("the profile of %s: %w", r.sid, err)
	}
	if has, err := r.m.ProfileExists(r.sid); err != nil || has {
		return Failed, fmt.Errorf("the profile of %s is still there (%v)", r.sid, err)
	}
	return Done, nil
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
	if err := r.m.PrepareTaskFolder(ProfileTaskFolder); err != nil {
		return fmt.Errorf("the task folder %s: %w", ProfileTaskFolder, err)
	}
	if err := r.m.RegisterTask(ProfileTaskFolder, ProfileTaskName, xml); err != nil {
		return err
	}
	if ok, err := r.m.TaskExists(ProfileTaskFolder, ProfileTaskName); err != nil || !ok {
		return fmt.Errorf("it does not read back (%v)", err)
	}
	return nil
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
	cur, exists, err := r.m.SSHFile(SshdConfigFile)
	if err != nil {
		return Failed, err
	}
	out := Kept
	switch {
	case !r.haveRec || r.rec.SshdConfigOrigSHA == "":
		if exists && hasHead(cur) {
			return Failed, errors.New("sshd_config holds the head, and setup kept no original to restore")
		}
	case !exists && (r.rec.CapabilityAdded || r.rec.StockConfigSHA != ""):
		// a removal before this one has taken the file that setup brought, and then failed in a later step
	case sha(cur) != r.rec.SshdConfigOrigSHA:
		orig, exists, err := r.m.GateFile(BaselineOrig)
		if err != nil {
			return Failed, err
		}
		if !exists || sha(orig) != r.rec.SshdConfigOrigSHA {
			return Failed, errors.New("setup's copy of the original sshd_config is missing or changed")
		}
		if err := r.m.WriteSSHFile(SshdConfigFile, orig, false); err != nil {
			return Failed, err
		}
		if b, _, err := r.m.SSHFile(SshdConfigFile); err != nil || sha(b) != r.rec.SshdConfigOrigSHA {
			return Failed, fmt.Errorf("sshd_config does not read back as the original (%v)", err)
		}
		out = Done
	}
	if !r.rec.ShellTouched {
		return out, nil
	}
	before := r.rec.ShellBefore
	asBefore := func() (bool, error) {
		v, set, err := r.m.DefaultShell()
		return set == (before != nil) && (before == nil || v == *before), err
	}
	if same, err := asBefore(); err != nil {
		return Failed, fmt.Errorf("DefaultShell: %w", err)
	} else if same {
		return out, nil
	}
	if before != nil {
		err = r.m.SetDefaultShell(*before)
	} else {
		err = r.m.ClearDefaultShell()
	}
	if err != nil {
		return Failed, fmt.Errorf("DefaultShell: %w", err)
	}
	if same, err := asBefore(); err != nil || !same {
		return Failed, fmt.Errorf("DefaultShell does not read back as before setup (%v)", err)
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

// 7. The block rule goes. OpenSSH-Server-In-TCP is as it was before setup, which the record alone knows: enabled only
// if setup found it enabled before the capability install. Tailscale-In is never touched. Read back: both.
func (r *removeRun) rules() (Outcome, error) {
	out := Kept
	// the stand-in too: a Repair that was interrupted can leave it
	for _, name := range []string{gate.BlockRuleName, gate.BlockRuleStandInName} {
		rule, err := r.m.Rule(name)
		if err != nil {
			return Failed, err
		}
		if rule.Exists {
			if err := r.m.RemoveRule(name); err != nil {
				return Failed, err
			}
			out = Done
		}
		if rule, err = r.m.Rule(name); err != nil || rule.Exists {
			return Failed, fmt.Errorf("the rule %s is still there (%v)", name, err)
		}
	}
	if !r.haveRec || r.rec.OpenSSHRuleBefore == "" {
		return out, nil
	}
	wantOn := r.rec.OpenSSHRuleBefore == ruleEnabled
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
	if o, err = r.m.Rule(OpenSSHRule); err != nil || (o.Exists && o.Enabled != wantOn) {
		return Failed, fmt.Errorf("%s enabled %v, want %v (%v)", OpenSSHRule, o.Enabled, wantOn, err)
	}
	return out, nil
}

// 8. The guard: the gate's task folder with every task in it, whatever its name, and the folder of a setup that was cut
// while it asked sshd. Then sshd's dependency on the gate,
// and, now that nothing of the gate watches it any more, sshd's start type as it was before setup. An sshd that setup
// brought stays disabled until step 10 removes it, and so does any sshd after a step that failed: her second try finds
// the record and finishes. Read back: the folder gone, sshd as wanted.
func (r *removeRun) tasks() (Outcome, error) {
	out := Kept
	var errs []error
	for _, folder := range []string{TaskFolder, SetupTaskFolder} {
		if _, there, err := r.m.Tasks(folder); err != nil {
			errs = append(errs, fmt.Errorf("the tasks in %s could not be read: %w", folder, err))
		} else if there {
			out = Done
			if err := r.m.DeleteTaskFolder(folder); err != nil {
				errs = append(errs, fmt.Errorf("the folder %s: %w", folder, err))
			} else if left, there, err := r.m.Tasks(folder); err != nil || there {
				errs = append(errs, fmt.Errorf("the folder %s is still there with the tasks %v (%v)", folder, left, err))
			}
		}
	}
	if r.ours {
		before := r.rec.SshdBefore
		start := "disabled"
		if before != nil && before.Exists && before.StartType != "" && len(errs) == 0 && !r.failed() {
			start = before.StartType
		}
		if changed, err := r.sshdFree(start); err != nil {
			errs = append(errs, err)
		} else if changed {
			out = Done
		}
	}
	if len(errs) > 0 {
		return Failed, errors.Join(errs...)
	}
	return out, nil
}

// sshdFree gives sshd the start type and takes its dependency on the gate away.
func (r *removeRun) sshdFree(start string) (changed bool, err error) {
	st, err := r.m.Service(gate.SshdService)
	if err != nil {
		return false, fmt.Errorf("sshd: %w", err)
	}
	if !st.Exists || (st.StartType == start && !containsFold(st.Deps, gate.ServiceName)) {
		return false, nil
	}
	var deps []string
	for _, d := range st.Deps {
		if !strings.EqualFold(d, gate.ServiceName) {
			deps = append(deps, d)
		}
	}
	if err := r.m.SetSshdStart(start, deps); err != nil {
		return true, fmt.Errorf("sshd: %w", err)
	}
	if st, err := r.m.Service(gate.SshdService); err != nil || st.StartType != start || containsFold(st.Deps, gate.ServiceName) {
		return true, fmt.Errorf("sshd reads back as %+v, want start type %s and no dependency on the gate (%v)", st, start, err)
	}
	return true, nil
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

// 10. OpenSSH itself, only if setup added it, and what the support brought into %ProgramData%\ssh: the host keys,
// sshd_config, its logs. What lay in that folder before setup stays. An OpenSSH that was there before stays, and its
// event log is as it was. Read back: not installed (or uninstalled by Windows at the next boot), the files gone.
func (r *removeRun) capability() (Outcome, error) {
	if !r.haveRec || !r.rec.CapabilityAdded {
		if r.rec.ChannelTouched {
			if err := r.m.SetEventChannel(false); err != nil {
				return Failed, fmt.Errorf("OpenSSH/Operational: %w", err)
			}
			if on, err := r.m.EventChannel(); err != nil || on {
				return Failed, fmt.Errorf("OpenSSH/Operational is still on (%v)", err)
			}
		}
		cleared, err := r.sshFiles()
		if err != nil {
			return Failed, fmt.Errorf(`%%ProgramData%%\ssh: %w`, err)
		}
		if st, err := r.m.Service(gate.SshdService); err != nil {
			return Failed, err
		} else if st.Exists {
			return Left, nil
		}
		if cleared {
			return Done, nil
		}
		return Kept, nil
	}
	name, state, err := r.m.Capability()
	if err != nil {
		return Failed, err
	}
	out := Kept
	if state == CapInstalled {
		if err := r.m.RemoveCapability(name); err != nil {
			return Failed, err
		}
		if _, state, err = r.m.Capability(); err != nil || state == CapInstalled {
			return Failed, fmt.Errorf("%s is still installed (%v)", name, err)
		}
		out = Done
	}
	if state == CapUninstallPending {
		out = Pending
	}
	cleared, err := r.sshFiles()
	if err != nil {
		return Failed, fmt.Errorf(`%%ProgramData%%\ssh: %w`, err)
	}
	if cleared && out == Kept {
		out = Done
	}
	return out, nil
}

// sshFiles removes from %ProgramData%\ssh, by name, what the support brought, and the folder if it was not there before
// and nothing else is in it. A file that came since and is not the support's is hers, or her IT's.
func (r *removeRun) sshFiles() (changed bool, err error) {
	before := r.rec.SSHDirBefore
	if before == nil {
		return false, nil // setup did not get as far as the install
	}
	brought := func() (names []string, others int, there bool, err error) {
		all, there, err := r.m.SSHDir()
		if err != nil {
			return nil, 0, false, err
		}
		for _, n := range all {
			ours := false
			if before.halfWritten(n) {
				ours = true
			} else if !containsFold(before.Names, n) {
				if ours, err = r.broughtSSHFile(n); err != nil {
					return nil, 0, false, fmt.Errorf("%s: %w", n, err)
				}
			}
			if ours {
				names = append(names, n)
			} else {
				others++
			}
		}
		return names, others, there, nil
	}
	names, others, there, err := brought()
	if err != nil || !there {
		return false, err
	}
	if !before.Exists && others == 0 {
		if err := r.m.RemoveSSHDir(); err != nil {
			return true, err
		}
		if _, there, err := r.m.SSHDir(); err != nil || there {
			return true, fmt.Errorf("the folder is still there (%v)", err)
		}
		return true, nil
	}
	for _, n := range names {
		if err := r.m.RemoveFromSSHDir(n); err != nil {
			return true, fmt.Errorf("%s: %w", n, err)
		}
	}
	if left, _, _, err := brought(); err != nil || len(left) > 0 {
		return true, fmt.Errorf("%v still there (%v)", left, err)
	}
	return len(names) > 0, nil
}

// broughtSSHFile reports whether the support brought the file n, which was not there before setup: what a first start of
// sshd makes. The settings are its own as long as they are Windows' own, or when OpenSSH came and goes with it.
func (r *removeRun) broughtSSHFile(n string) (bool, error) {
	if !strings.EqualFold(n, SshdConfigFile) {
		return sshdMakes.MatchString(n) || strings.EqualFold(n, SupportKeysFile), nil
	}
	if r.rec.CapabilityAdded {
		return true, nil
	}
	b, _, err := r.m.SSHFile(SshdConfigFile)
	return err == nil && sha(b) == r.rec.StockConfigSHA, err
}

// 11. The files the gate's parts wrote in each user's profile: her helper's log and the Start-menu window's WebView2
// folder, under <profile>\AppData\Local\JulesSolutions\gate. She clicked "entfernen" in that window, so it holds some
// of them: it removes its folder itself, with her rights, when it closes (window.Main). Nothing in a profile is handed
// to Windows for deletion at the next boot: that would be a path, looked up later by SYSTEM in a folder that an
// ordinary program can rearrange until then.
func (r *removeRun) herFiles() (Outcome, error) {
	out := Kept
	var errs []error
	for _, p := range r.profiles {
		h, err := r.m.RemoveHerFiles(p)
		switch {
		case err != nil:
			errs = append(errs, err)
		case h.InUse:
			out = OnClose
		case h.Found && out == Kept:
			out = Done
		}
	}
	if len(errs) > 0 {
		return Failed, errors.Join(errs...)
	}
	return out, nil
}

// 12. The results of earlier elevated runs, then the gate's folder: her choice of mode, the history of visits, the
// copies of sshd_config and the keys, setup's record and the gate's log. It goes last and only after every other step
// is done: the record is what a second removal needs, and the log is what tells Jules why a step failed. The result of
// this run is written after it and stays: her window reads it.
func (r *removeRun) gateDir() (Outcome, error) {
	if r.failed() {
		return Failed, errors.New("not done: setup's record and the gate's log stay until every other step is done")
	}
	there, err := r.m.GateDirExists()
	if err != nil {
		return Failed, err
	}
	if err := r.m.ClearRuns(); err != nil {
		return Failed, fmt.Errorf("the results of earlier runs: %w", err)
	}
	if !there {
		return Kept, nil
	}
	deadline := r.now().Add(gateDirWait)
	for {
		if err = r.m.RemoveGateDir(); err == nil {
			break
		}
		if !r.now().Before(deadline) {
			return Failed, fmt.Errorf("the gate's folder: %w", err)
		}
		r.sleep(time.Second)
	}
	if there, err := r.m.GateDirExists(); err != nil || there {
		return Failed, fmt.Errorf("the gate's folder is still there (%v)", err)
	}
	return Done, nil
}
