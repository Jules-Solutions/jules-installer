package stages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// Page 10's notes (drafts for his read at t52).
const (
	noteUndoFertig    = i18n.Key("rueckgaengig.fertig")       // every step reverted what it recorded
	noteUndoTeilweise = i18n.Key("rueckgaengig.teilweise")    // a step failed; the others went on
	noteUndoNichts    = i18n.Key("rueckgaengig.nichts")       // the -WhatIf pass found nothing recorded to revert
	noteUndoListe     = i18n.Key("rueckgaengig.liste_fehler") // the -WhatIf pass failed: nothing was changed
)

// AfterConsent are the pages whose stages run after her consent, in order: their marks go when «Rückgängig machen»
// has reverted them.
var AfterConsent = []gui.PageID{gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil, gui.PageClaude,
	gui.PageFernwartung, gui.PageFertig}

// FertigStage is page 10, «Fertig» (flow.md page 10): where her workspace is, the desktop shortcut, the log, the
// report, «Rückgängig machen», and the question whether the downloaded installer goes.
//
// «Rückgängig machen» (contracts.md section 5) runs every step of her scope with -Uninstall, in reverse step order
// (70, 60, 50, 45, 40, 30, 20, 10): each step reverts what its part of the state record names, and nothing else. The
// list first runs with -WhatIf, so the page shows what would be reverted before her second click reverts it. Step 30
// never gets -Force: her vault and her GitHub repository are never deleted (a cloned vault stays where it is, a new
// one is moved aside, and no script deletes a repository). The machine part waits for the elevated phase (part 2).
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
	Log     Logf

	mu  sync.Mutex
	run bool // an undo pass runs
}

var _ Stage = (*FertigStage)(nil)

// Enter implements Stage: page 10 runs no step; it is done when she sees it.
func (f *FertigStage) Enter(_ context.Context, u PageUpdater) (string, error) {
	d, err := f.Setup.Disk()
	if err != nil {
		return "", err
	}
	info := gui.FertigInfo{Folder: d.VaultDir(), Shortcut: d.setting("ShortcutName", ""), LogPath: f.LogPath,
		CanDelete: f.canDelete()}
	u.Update(func(st *gui.State) {
		st.Fertig = info
		st.NoReport = f.Report == nil
		st.Undo = ""
	})
	return StageDone, nil
}

// canDelete: the installed copy is there, and the running program is the download in her Downloads folder.
func (f *FertigStage) canDelete() bool {
	installed := f.ProgramInstalled
	if installed == nil {
		installed = programInstalled
	}
	home := os.Getenv("USERPROFILE")
	if f.Installer == "" || home == "" || !installed() {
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
			st.Undo = ""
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
	d, err := f.Setup.Disk()
	if err != nil {
		return err
	}
	lib, err := f.Steps.Lib()
	if err != nil {
		return err
	}
	steps, err := undoSteps(d, lib, whatIf)
	if err != nil {
		return err
	}
	stage := "liste"
	if !whatIf {
		stage = "laeuft"
	}
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PageFertig)
		delete(st.Notes, gui.PageFertig)
		st.Undo = stage
	})
	u.Phase(gui.PhaseRunning)
	defer u.Phase(gui.PhaseDone)
	planned := 0
	count := &kindLines{LineUpdater: u, kind: gui.KindPlan, n: &planned}
	var failed []string
	for _, s := range steps {
		exit, stderr, err := f.Steps.RunStep(ctx, s, count.Line)
		switch {
		case err != nil && ctx.Err() != nil:
			return err
		case err != nil:
			f.Log.printf("fertig: undo of step %s did not run: %v", s.ID, err)
			failed = append(failed, s.ID)
		case exit != 0:
			f.Log.printf("fertig: undo of step %s ended with %d; stderr: %s", s.ID, exit, stderr)
			failed = append(failed, s.ID)
		}
	}
	if whatIf {
		if len(failed) > 0 {
			u.Update(func(st *gui.State) { st.Undo, st.Notes[gui.PageFertig] = "", gui.T(noteUndoListe) })
			return nil
		}
		if planned == 0 {
			u.Update(func(st *gui.State) { st.Undo, st.Notes[gui.PageFertig] = "", gui.T(noteUndoNichts) })
		}
		return nil
	}
	if len(failed) > 0 {
		u.Update(func(st *gui.State) {
			st.Undo = "teilweise"
			st.Notes[gui.PageFertig] = gui.Text{Key: noteUndoTeilweise, Vars: map[string]string{"schritte": strings.Join(failed, ", ")}}
		})
		return nil
	}
	if err := f.Setup.Unmark(AfterConsent...); err != nil {
		return err
	}
	u.Update(func(st *gui.State) { st.Undo, st.Notes[gui.PageFertig] = "fertig", gui.T(noteUndoFertig) })
	return nil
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

// kindLines passes every line on and counts the ##JS lines of one kind.
type kindLines struct {
	LineUpdater
	kind string
	n    *int
}

func (k *kindLines) Line(raw string) {
	k.LineUpdater.Line(raw)
	if ev, ok, err := gui.ParseLine(raw); ok && err == nil && ev.Kind == k.kind {
		*k.n++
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

// SupportNotBuilt is page 9 until part 2 wires the support stage (t30 to t32): the page says the support access
// comes with the next version of the installer, and its stage stays partial, so a resumed run of a later version
// sets it up.
type SupportNotBuilt struct{ Log Logf }

var _ Stage = SupportNotBuilt{}

// Enter implements Stage.
func (s SupportNotBuilt) Enter(_ context.Context, u PageUpdater) (string, error) {
	s.Log.printf("fernwartung: the support stage is not built in this version")
	u.Update(func(st *gui.State) { st.Support.Step = "nicht_gebaut" }) // the page says so (fernwartung.nicht_gebaut)
	return StagePartial, nil
}

// Act implements Stage: nothing to do on the page yet.
func (SupportNotBuilt) Act(context.Context, string, string, PageUpdater) (bool, error) {
	return false, nil
}
