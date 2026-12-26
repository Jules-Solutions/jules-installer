package stages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// Page 10's notes (drafts for his read at t52).
const (
	noteUndoNichts = i18n.Key("rueckgaengig.nichts")       // the -WhatIf pass found nothing recorded to revert
	noteUndoListe  = i18n.Key("rueckgaengig.liste_fehler") // the -WhatIf pass failed: nothing was changed
)

// Step 30 -Uninstall, with -WhatIf or without, ends with exitKept when her workspace holds work of her own: it moves
// nothing, and says so in a line (contracts.md section 5, "Her own work stays"). That is no failure, and the other steps
// go on.
const (
	stepVault = "30"
	exitKept  = 4
)

// undoMachine marks the machine part's steps among those of an undo: its 10 and 20 are other steps than hers. Alone it
// is the whole machine part, when its record does not read.
const undoMachine = "maschine:"

// AfterConsent are the pages whose stages run after her consent, in order.
var AfterConsent = []gui.PageID{gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil, gui.PageClaude,
	gui.PageFernwartung, gui.PageFertig}

// FertigStage is page 10, «Fertig» (flow.md page 10): where her workspace is, the desktop shortcut, the log, the
// report, «Rückgängig machen», and the question whether the downloaded installer goes.
//
// «Rückgängig machen» (contracts.md section 5) runs every step of her scope with -Uninstall, in reverse step order
// (70, 60, 50, 45, 40, 30, 20, 10): each step reverts what its part of the state record names, and nothing else. The
// list first runs with -WhatIf, so the page shows what would be reverted before her second click reverts it. Step 30
// never gets -Force: her vault and her GitHub repository are never deleted (a cloned vault stays where it is, a new
// one is moved aside, one with work of hers stays too, and no script deletes a repository).
//
// The machine part goes in one elevated run, before her steps 20 and 10 (it was set up after them): t32's support
// removal when support access is on her PC, then step 20's machine-wide packages and step 10's long paths with -Uninstall, each
// only when the machine record, %ProgramData%\Jules Solutions\engine\setup-state-machine.json, names what it changed
// (contracts.md section 5). The list names those parts from the record, without a prompt; the revert asks once.
//
// The revert is marked in the state record before its first step (Setup.UndoBegins). Cut off, or with a step that
// failed, the mark stays, and the next start comes back to this page to finish it.
type FertigStage struct {
	Steps   Runner
	Setup   *Setup
	Report  ReportSender                      // «Bericht an Jules senden»; nil: not offered
	LogPath string                            // the run's log file
	Read    func(path string) ([]byte, error) // nil: os.ReadFile
	// Installer is the path of the running program; ProgramInstalled reports whether its installed copy sits in
	// %ProgramFiles%\Jules Solutions (nil checks the file). Only then may the download go: without the installed
	// copy, the download is what «Rückgängig machen» runs from later.
	Installer        string
	ProgramInstalled func() bool
	// Recycle moves the downloaded installer to her Recycle Bin once the program has ended; nil: RecycleAfterExit.
	Recycle func(path string) error
	// Machine reverts the machine part; nil: only her scope is reverted.
	Machine Elevated
	// DataDir is %ProgramData%\Jules Solutions, where the machine record is; nil: elevate.DefaultDataDir.
	DataDir func() (string, error)
	Log     Logf

	mu   sync.Mutex
	run  bool           // an undo pass runs
	list []gui.UndoPart // what the last list named; only the pass that runs touches it
}

var _ Stage = (*FertigStage)(nil)

// Enter implements Stage: page 10 runs no step; it is done when she sees it.
func (f *FertigStage) Enter(_ context.Context, u PageUpdater) (string, error) {
	d, err := f.Setup.Disk()
	if err != nil {
		return "", err
	}
	info := gui.FertigInfo{Folder: d.VaultDir(), Shortcut: d.setting("ShortcutName", ""), LogPath: f.LogPath,
		KeyItem: keystore.ItemTitle, CanDelete: f.canDelete(), ProgramCopy: f.installed()}
	rec, err := f.Setup.record()
	if err != nil {
		return "", err
	}
	undo, since := rec.Undo, ""
	if undo != nil && !undo.Time().IsZero() {
		since = formatDate(undo.Time())
	}
	// What waits, and whether her Start-menu entry is there, come from the record and the PC: a start may come straight
	// to this page, without the pages that know it.
	there := false
	if f.Machine != nil {
		there, _ = f.Setup.lookForSupport(u)
	}
	info.Open = partOpen(rec, there)
	info.Help = there && rec.Stages[string(gui.PageFernwartung)] != StagePartial && f.Setup.helpEntry()
	u.Update(func(st *gui.State) {
		st.Fertig = info
		st.NoReport = f.Report == nil
		st.Undo, st.UndoOpen, st.UndoSince, st.UndoKept, st.UndoFailed = "", undo != nil, since, false, nil
	})
	return StageDone, nil
}

// partOpen reports whether a part of her setup is not done, by the marks of the pages after her consent. Page 9 counts
// as in Resume.
func partOpen(rec setupstate.Record, supportThere bool) bool {
	for _, p := range AfterConsent {
		if p == gui.PageFertig || p == gui.PageFernwartung && !countsSupport(rec, supportThere) {
			continue
		}
		if rec.Stages[string(p)] != StageDone {
			return true
		}
	}
	return false
}

// installed: the elevated phase's copy of the program is in %ProgramFiles%\Jules Solutions.
func (f *FertigStage) installed() bool {
	if f.ProgramInstalled != nil {
		return f.ProgramInstalled()
	}
	return programInstalled()
}

// canDelete: the installed copy is there, and the running program is the download in her Downloads folder.
func (f *FertigStage) canDelete() bool {
	home := os.Getenv("USERPROFILE")
	if f.Installer == "" || home == "" || !f.installed() {
		return false
	}
	return strings.EqualFold(filepath.Dir(f.Installer), filepath.Join(home, "Downloads"))
}

// Act implements Stage.
func (f *FertigStage) Act(ctx context.Context, action, _ string, u PageUpdater) (bool, error) {
	switch action {
	case gui.ActRueckgaengig:
		return true, f.undo(ctx, u, true)
	case gui.ActRueckgaengigJa:
		return true, f.undo(ctx, u, false)
	case gui.ActRueckgaengigNein:
		u.Update(func(st *gui.State) {
			st.Undo, st.UndoAdmin = "", false
			delete(st.Progress, gui.PageFertig)
		})
		return true, nil
	case gui.ActBericht:
		return true, f.report(ctx)
	case gui.ActLoeschenJa:
		if !f.canDelete() {
			f.Log.printf("fertig: the installer stays (%s): no installed copy, or not her download", f.Installer)
			return true, nil
		}
		recycle := f.Recycle
		if recycle == nil {
			recycle = RecycleAfterExit
		}
		f.Log.printf("fertig: %s goes to her Recycle Bin when the program ends", f.Installer)
		return true, recycle(f.Installer)
	case gui.ActLoeschenNein:
		return true, nil
	}
	return false, nil
}

// ErrUndoRunning: «Rückgängig machen» while a pass runs.
var ErrUndoRunning = errors.New("stages: «Rückgängig machen» runs already")

// undo runs the -Uninstall pass: with whatIf the list she confirms, else the revert itself.
func (f *FertigStage) undo(ctx context.Context, u PageUpdater, whatIf bool) error {
	f.mu.Lock()
	if f.run {
		f.mu.Unlock()
		return ErrUndoRunning
	}
	f.run = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.run = false
		f.mu.Unlock()
	}()
	// nothing: the pass cannot run, and nothing was changed.
	nothing := func(err error) error {
		u.Update(func(st *gui.State) { st.Undo, st.Notes[gui.PageFertig] = "", gui.T(noteUndoListe) })
		return err
	}
	d, err := f.Setup.Disk()
	if err != nil {
		return nothing(err)
	}
	lib, err := f.Steps.Lib()
	if err != nil {
		return nothing(err)
	}
	steps, err := undoSteps(d, lib, whatIf)
	if err != nil {
		return nothing(err)
	}
	// An elevated run of an earlier start may still set up what this one would revert.
	if err := awaitAdmin(ctx, f.Machine, gui.PageFertig, u, f.Log); err != nil {
		return err
	}
	mplan, mrows, merr := f.machineUndo(u)
	stage, at := "sucht", time.Now()
	if !whatIf {
		if err := f.Setup.UndoBegins(at); err != nil {
			return nothing(err)
		}
		stage = "laeuft"
	}
	pending := false // an undo began and has not finished
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PageFertig)
		delete(st.Notes, gui.PageFertig)
		st.Undo, st.UndoAdmin, st.UndoKept, st.UndoFailed, st.UndoAgain = stage, len(mplan) > 0, false, nil, false
		if !whatIf {
			st.UndoOpen, st.UndoSince = true, formatDate(at)
		}
		pending = st.UndoOpen
	})
	// finish takes her consent and the marks away: everything that is ours is reverted.
	finish := func(kept bool) error {
		if err := f.Setup.Withdraw(); err != nil {
			u.Update(func(st *gui.State) { st.Undo = "" }) // her button works again; the mark, where one was set, is still there
			return err
		}
		u.Update(func(st *gui.State) { st.Undo, st.UndoOpen, st.UndoSince, st.UndoKept = "fertig", false, "", kept })
		return nil
	}
	u.Phase(gui.PhaseRunning)
	defer u.Phase(gui.PhaseDone)
	// The list's rows are remembered, so that an undo that fails in part can name what is left as the list named it.
	if whatIf {
		f.list = nil
	}
	reverted := map[gui.UndoPart]bool{}
	step := "" // the step whose lines arrive; the machine part's own steps carry the prefix undoMachine
	rows := &rowLines{LineUpdater: u, on: func(ev gui.EngineEvent) {
		part := gui.UndoPart{Step: step, Row: ev.ID}
		switch {
		case whatIf && ev.Kind == gui.KindPlan:
			f.list = append(f.list, part)
		case !whatIf && ev.Kind == gui.KindChange:
			reverted[part] = true
		}
	}}
	var failed []string
	// again: a step before her programs' was not reverted. The programs, and what step 10 set, stay for the next undo, which
	// needs them: uv takes jules-local away, and her profile's steps use git and Claude Code. held are those steps; support
	// access is not among them.
	again := false
	var held []string
	machineDone := false
	machine := func() error {
		machineDone = true
		if whatIf {
			// The list: the machine record names what the elevated run would revert, without a prompt.
			u.Update(func(st *gui.State) {
				pr, ok := st.Progress[gui.PageFertig]
				if !ok {
					pr = &gui.Progress{}
					st.Progress[gui.PageFertig] = pr
				}
				for _, ev := range mrows {
					pr.Apply(ev)
				}
			})
			for _, ev := range mrows {
				f.list = append(f.list, gui.UndoPart{Step: undoMachine + ev.Step, Row: ev.ID})
			}
			return nil
		}
		var plan elevate.Plan
		for _, e := range mplan {
			if again && (e.Step == planToolchain || e.Step == planPrepare) {
				held = append(held, undoMachine+e.Step)
			} else {
				plan = append(plan, e)
			}
		}
		if len(plan) == 0 {
			return nil
		}
		res, err := runElevated(ctx, f.Machine, plan, gui.PageFertig, u, f.Log)
		switch {
		case err != nil && ctx.Err() != nil:
			return err
		case err != nil:
			f.Log.printf("fertig: undo of the machine part: %v", err)
			for _, e := range plan {
				failed = append(failed, undoMachine+e.Step)
			}
			return nil
		}
		for _, s := range res.Steps {
			step = undoMachine + s.Step
			showResult(elevate.Result{Steps: []elevate.StepResult{s}}, rows.Line, f.Log)
		}
		for _, s := range failedSteps(plan, res, "") {
			failed = append(failed, undoMachine+s)
		}
		return nil
	}
	if merr != nil {
		// The machine record cannot be read: what the machine part changed is not known, so the list cannot be
		// complete, and nothing is reverted there.
		f.Log.printf("fertig: %v", merr)
		failed = append(failed, undoMachine)
	}
	kept := false
	for _, s := range steps {
		programs := !stepLess(planToolchain, s.ID) // step 20 or 10
		if !machineDone && programs {
			if err := machine(); err != nil {
				return err
			}
		}
		if again && programs {
			held = append(held, s.ID)
			continue
		}
		step = s.ID
		before := len(failed)
		exit, stderr, err := f.Steps.RunStep(ctx, s, rows.Line)
		switch {
		case err == nil && s.ID == stepVault && exit == exitKept:
			f.Log.printf("fertig: her workspace holds work of her own and stays")
			kept = true
		case err != nil && ctx.Err() != nil:
			return err
		case err != nil:
			f.Log.printf("fertig: undo of step %s did not run: %v", s.ID, err)
			failed = append(failed, s.ID)
		case exit != 0:
			f.Log.printf("fertig: undo of step %s ended with %d; stderr: %s", s.ID, exit, stderr)
			failed = append(failed, s.ID)
		}
		again = again || !whatIf && !programs && len(failed) > before
	}
	if !machineDone {
		if err := machine(); err != nil {
			return err
		}
	}
	if whatIf {
		if len(failed) > 0 {
			u.Update(func(st *gui.State) { st.Undo, st.Notes[gui.PageFertig] = "", gui.T(noteUndoListe) })
			return nil
		}
		switch {
		case len(f.list) > 0:
			u.Update(func(st *gui.State) { st.Undo, st.UndoKept = "liste", kept }) // the list is whole: now she may confirm it
		case pending || kept:
			return finish(kept) // nothing of ours is left: the undo that began before is finished
		default:
			u.Update(func(st *gui.State) { st.Undo, st.Notes[gui.PageFertig] = "", gui.T(noteUndoNichts) })
		}
		return nil
	}
	if len(failed) > 0 {
		if len(held) > 0 {
			f.Log.printf("fertig: steps %s stay for the next undo", strings.Join(held, ", "))
		}
		u.Update(func(st *gui.State) {
			st.Undo, st.UndoKept, st.UndoFailed, st.UndoAgain = "teilweise", kept, append(leftParts(failed, f.list, reverted), heldParts(held, f.list)...), again
		})
		return nil
	}
	return finish(kept)
}

// leftParts are the parts an undo left: of each failed step the rows the list named and the step did not revert; without
// such a row, the step itself. The machine part's steps lose their prefix: it is for this file alone.
func leftParts(failed []string, list []gui.UndoPart, reverted map[gui.UndoPart]bool) []gui.UndoPart {
	var out []gui.UndoPart
	for _, step := range failed {
		n := len(out)
		for _, p := range list {
			if p.Step == step && !reverted[p] {
				out = append(out, gui.UndoPart{Step: strings.TrimPrefix(step, undoMachine), Row: p.Row})
			}
		}
		if len(out) == n {
			out = append(out, gui.UndoPart{Step: strings.TrimPrefix(step, undoMachine)})
		}
	}
	return out
}

// heldParts are the rows the list named of the steps that wait for the next undo.
func heldParts(held []string, list []gui.UndoPart) []gui.UndoPart {
	var out []gui.UndoPart
	for _, p := range list {
		if slices.Contains(held, p.Step) {
			out = append(out, gui.UndoPart{Step: strings.TrimPrefix(p.Step, undoMachine), Row: p.Row})
		}
	}
	return out
}

// machineUndo is the machine part of «Rückgängig machen»: the elevated run's plan and the rows the list shows for
// it, from the machine record and a look at the PC for support access. Without Machine there is none.
func (f *FertigStage) machineUndo(u PageUpdater) (elevate.Plan, []gui.EngineEvent, error) {
	if f.Machine == nil {
		return nil, nil, nil
	}
	dataDir := f.DataDir
	if dataDir == nil {
		dataDir = elevate.DefaultDataDir
	}
	there, _ := f.Setup.lookForSupport(u)
	dir, err := dataDir()
	if err != nil {
		return machineUndoPlan(machineRecord{}, there), machineUndoRows(machineRecord{}, there), err
	}
	rec, err := readMachineRecord(dir, f.Read)
	if err != nil {
		return machineUndoPlan(machineRecord{}, there), machineUndoRows(machineRecord{}, there), err
	}
	return machineUndoPlan(rec, there), machineUndoRows(rec, there), nil
}

// undoSteps are her scope's steps with -Uninstall, in reverse step order: the profile's steps, 50, 45, 20 and 10.
func undoSteps(d *OnDisk, lib string, whatIf bool) ([]Step, error) {
	ps, err := d.ProfileSteps()
	if err != nil {
		return nil, err
	}
	for i := range ps {
		ps[i].Args = append([]string{"-Client", d.Client, "-EngineLib", lib, "-ProfileJson", d.ProfileJSON()}, ps[i].Args...)
	}
	steps := append(ps,
		Step{ID: "10", Script: step10, Args: []string{"-Client", d.Client}},
		Step{ID: "20", Script: step20, Args: []string{"-Client", d.Client}},
		Step{ID: "45", Script: step45, Args: []string{"-Client", d.Client}},
		Step{ID: "50", Script: step50, Args: []string{"-Client", d.Client}})
	for i := range steps {
		steps[i].Args = append(steps[i].Args, "-Uninstall")
		if whatIf {
			steps[i].Args = append(steps[i].Args, "-WhatIf")
		}
	}
	sort.SliceStable(steps, func(i, j int) bool { return stepLess(steps[j].ID, steps[i].ID) })
	return steps, nil
}

// rowLines passes every line on and names each ##JS line.
type rowLines struct {
	LineUpdater
	on func(ev gui.EngineEvent)
}

func (r *rowLines) Line(raw string) {
	r.LineUpdater.Line(raw)
	if ev, ok, err := gui.ParseLine(raw); ok && err == nil {
		r.on(ev)
	}
}

// report sends the state record and the log to her account, where Jules sees them; never a secret: the record holds
// none (REQ-GI-006), and the log is masked as it is written.
func (f *FertigStage) report(ctx context.Context) error {
	if f.Report == nil {
		return nil // not offered: no sender is wired
	}
	read := f.Read
	if read == nil {
		read = os.ReadFile
	}
	p, err := f.Setup.statePath()
	if err != nil {
		return err
	}
	rec, err := read(p)
	if err != nil {
		return err
	}
	var lines []string
	if f.LogPath != "" {
		data, err := read(f.LogPath)
		if err != nil {
			return err
		}
		lines = strings.Split(strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	}
	if err := f.Report.Send(ctx, Report{Record: rec, Log: lines}); err != nil {
		return err
	}
	f.Log.printf("fertig: the report went to her account")
	return nil
}

// RecycleAfterExit moves path to her Recycle Bin once this program has ended (Windows keeps a running program's
// file open): a hidden Windows PowerShell waits for this process, then hands the file to the Recycle Bin, from where
// she can restore it.
func RecycleAfterExit(path string) error {
	ps, err := windowsPowerShell()
	if err != nil {
		return err
	}
	script := "Wait-Process -Id " + strconv.Itoa(os.Getpid()) + " -ErrorAction SilentlyContinue; " +
		"Add-Type -AssemblyName Microsoft.VisualBasic; " +
		"[Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile(" + psQuote(path) + ", 'OnlyErrorDialogs', 'SendToRecycleBin')"
	cmd := proc.Command(context.Background(), ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	return cmd.Start()
}

// psQuote is a PowerShell single-quoted string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
