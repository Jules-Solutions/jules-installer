package stages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// StateReader reads what she chose on the page (*gui.Updater): her consent reads her support choice with it.
type StateReader interface {
	Read(f func(st *gui.State))
}

// planScripts are the engine's user-scope steps the consent page runs with -WhatIf: their PLAN lines name the
// programs and settings that will change (step 20, step 10), and which of them wait for the one admin prompt
// (args.scope "Machine").
//
// Not run here, and why:
//   - Machine scope: a machine-scope step runs only from the admin-only copy in %ProgramFiles%\Jules Solutions,
//     elevated (contracts section 1), so it has no -WhatIf before her consent. What it will do is named from the user
//     scope's own lines (step 20 plans the machine-wide packages, step 10 the long paths), from her support choice,
//     and from the program folder, which the elevated phase always installs.
//
// Steps 45 and 50 and the profile's steps (30 to 70) need her profile bundle unpacked: ConsentStage.After runs their
// -WhatIf pass from it (step 45 plans the download without fetching it, step 50 runs without -KeyItem, so nothing of
// her 1Password is read before her consent). The page names their parts in its fixed groups: her account and key,
// GitHub, her workspace.
var planScripts = []string{"10-Prepare-Windows.ps1", "20-Install-Toolchain.ps1"}

// ConsentStage is page 4, «Einverstanden?» (flow.md page 4): the -WhatIf pass, then her consent, recorded in the
// state record before anything after it may run (contracts section 5; REQ-GI-003).
type ConsentStage struct {
	Steps  Steps
	Bundle func() *downloads.Bundle // her profile, in memory since page 2
	Dir    func() (string, error)   // her client file, as on page 3; nil: %LOCALAPPDATA%\JulesSolutions\installer\profile
	State  func() (string, error)   // the state record; nil: setupstate.Path
	// ProgramInstalled reports whether the program already sits in %ProgramFiles%\Jules Solutions (an earlier run);
	// nil checks the file. Without it, the elevated phase installs it, so the admin prompt comes.
	ProgramInstalled func() bool
	Catalog          string // the catalog's version, i18n.Catalog.Version: the texts she read
	Installer        string // the program's version, "<version>+<commit>"
	Now              func() time.Time
	Log              Logf
	// After, with Setup, runs the -WhatIf pass of steps 45 and 50 and of the profile's steps from her bundle
	// unpacked (Setup.Disk); Channel is step 45's logged-in download. Nil: only planScripts.
	After   Runner
	Setup   *Setup
	Channel string

	mu   sync.Mutex
	stop context.CancelFunc // ends the current -WhatIf pass: at «Abbrechen», or when the next one starts
}

// The page's notes (drafts for his read at t52).
const (
	notePlanFehler      = i18n.Key("einverstanden.plan_fehler")      // the -WhatIf pass failed; «Nochmals versuchen» runs it again
	noteSpeichernFehler = i18n.Key("einverstanden.speichern_fehler") // her consent could not be recorded; the button stays
)

// pageRun is one run of page 4's -WhatIf pass. Starting the next ends the one before, and «Abbrechen» ends the
// current one, both under the stage's lock. Every effect of the run passes do, under the same lock, while the run is
// current, so an ended run changes nothing on the page: not its rows, its plan or its phase (the run of page 2 since
// #17, here for page 4). Its answer to the controller is then that it was ended, which ends nothing.
type pageRun struct {
	mu   *sync.Mutex
	ctx  context.Context
	page LineUpdater
}

func (r *pageRun) do(f func()) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return false
	}
	f()
	return true
}

func (r *pageRun) Update(f func(st *gui.State)) { r.do(func() { r.page.Update(f) }) }
func (r *pageRun) Phase(p gui.Phase)            { r.do(func() { r.page.Phase(p) }) }
func (r *pageRun) Line(raw string)              { r.do(func() { r.page.Line(raw) }) }

// end is the run's answer: that it was ended, once it was, whatever it was doing.
func (r *pageRun) end(err error) error {
	if !r.do(func() {}) {
		return r.ctx.Err()
	}
	return err
}

// start ends the running pass, if any, and starts the next.
func (c *ConsentStage) start(ctx context.Context, u LineUpdater) *pageRun {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop != nil {
		c.stop()
	}
	r := &pageRun{mu: &c.mu, page: u}
	r.ctx, c.stop = context.WithCancel(ctx)
	return r
}

// cancel ends the running pass: its steps are stopped, and it changes nothing after.
func (c *ConsentStage) cancel() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop != nil {
		c.stop()
	}
}

// Enter runs page 4's -WhatIf pass. It changes nothing: every step runs with -WhatIf, and nothing is written.
func (c *ConsentStage) Enter(ctx context.Context, u LineUpdater) error {
	r := c.start(ctx, u)
	return r.end(c.pass(r))
}

func (c *ConsentStage) pass(u *pageRun) error {
	ctx := u.ctx
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PageEinverstanden)
		delete(st.Notes, gui.PageEinverstanden)
	})
	u.Phase(gui.PhaseRunning)
	var b *downloads.Bundle
	if c.Bundle != nil {
		b = c.Bundle()
	}
	dir, err := profileDir(c.Dir)
	if err != nil {
		return err
	}
	client, err := clientFile(dir, b)
	if err != nil {
		return err
	}
	var ids []string
	seen := map[string]bool{}
	admin, failed := false, false
	onLine := func(raw string) {
		u.Line(raw)
		ev, ok, perr := gui.ParseLine(raw)
		if !ok || perr != nil {
			return
		}
		switch ev.Kind {
		case gui.KindPlan:
			if !seen[ev.ID] {
				seen[ev.ID] = true
				ids = append(ids, ev.ID)
			}
			if ev.Args["scope"] == "Machine" {
				admin = true
			}
		case gui.KindMiss:
			failed = true
		}
	}
	for _, script := range planScripts {
		exit, stderr, err := c.Steps.Run(ctx, script, []string{"-WhatIf", "-Client", client}, onLine)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err() // «Abbrechen»: the rest of the pass does not run
		}
		if exit != 0 {
			failed = true
			c.Log.printf("einverstanden: step %s -WhatIf ended with %d; stderr: %s", script, exit, stderr)
		}
	}
	after, err := c.afterSteps()
	if err != nil {
		return err
	}
	for _, s := range after {
		exit, stderr, err := c.After.RunStep(ctx, s, onLine)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err() // «Abbrechen»: the rest of the pass does not run
		}
		if exit != 0 {
			failed = true
			c.Log.printf("einverstanden: step %s -WhatIf ended with %d; stderr: %s", s.ID, exit, stderr)
		}
	}
	if failed {
		u.Update(func(st *gui.State) { st.Notes[gui.PageEinverstanden] = gui.T(notePlanFehler) })
		u.Phase(gui.PhaseFailed)
		return nil
	}
	installed := c.ProgramInstalled
	if installed == nil {
		installed = programInstalled
	}
	if !installed() {
		admin = true // the elevated phase always installs the program into %ProgramFiles%\Jules Solutions (flow.md 5c)
	}
	alias := ""
	if b.Profile != nil {
		alias = vaultAlias(b.Profile.Vault.LegacyPath, b.Profile.Vault.Dir)
	}
	u.Update(func(st *gui.State) {
		st.PlanIDs, st.NeedAdmin, st.VaultAlias = ids, admin, alias
	})
	u.Phase(gui.PhaseDone)
	return nil
}

// programInstalled checks %ProgramFiles%\Jules Solutions\jules-installer.exe, where the elevated phase puts the
// program.
func programInstalled() bool {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(pf, "Jules Solutions", "jules-installer.exe"))
	return err == nil && fi.Mode().IsRegular()
}

// winVar is a %NAME% reference in a Windows path.
var winVar = regexp.MustCompile(`%([A-Za-z0-9_()]+)%`)

// vaultAlias is the old path her files name when it differs from her clone's folder (contracts section 1, the vault
// alias, revision 4.2): the elevated phase makes it a junction to the clone, and the page names it. Windows paths
// compare without regard to case.
func vaultAlias(legacy, dir string) string {
	if legacy == "" {
		return ""
	}
	expand := func(p string) string {
		p = winVar.ReplaceAllStringFunc(p, func(m string) string {
			if v := os.Getenv(m[1 : len(m)-1]); v != "" {
				return v
			}
			return m
		})
		return strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
	}
	if strings.EqualFold(expand(legacy), expand(dir)) {
		return ""
	}
	return legacy
}

// ErrNoChoice: her consent without a support choice the page offers.
var ErrNoChoice = errors.New("stages: no support choice to record")

// Act handles page 4's own actions: her consent, recorded in the state record before the controller lets anything
// after page 4 run (gui.Controller, ActEinverstanden: an error here keeps her consent unrecorded and the pages after
// it closed); and «Abbrechen», which stops the page. handled is false for anything else.
//
// A consent that cannot be recorded says so on the page, and the button stays: she can try again.
func (c *ConsentStage) Act(action string, u Updater, r StateReader) (handled bool, err error) {
	switch action {
	case gui.ActEinverstanden:
		if err := c.record(r); err != nil {
			c.Log.printf("einverstanden: her consent is not recorded: %v", err)
			u.Update(func(st *gui.State) { st.Notes[gui.PageEinverstanden] = gui.T(noteSpeichernFehler) })
			return true, err
		}
		u.Update(func(st *gui.State) { delete(st.Notes, gui.PageEinverstanden) })
		return true, nil
	case gui.ActAbbrechen:
		c.cancel() // the -WhatIf pass, if it still runs, ends here and changes nothing after
		u.Phase(gui.PhaseStopped)
		return true, nil
	}
	return false, nil
}

// record writes her consent: the program's version, the consent (time, the catalog she read, her support choice,
// and that the page listed what leaves this computer, which page 4 always does), and pages 2 to 4 as done. Nothing
// before it is written to the record (contracts section 5: the program writes at page 4 and between stages).
func (c *ConsentStage) record(r StateReader) error {
	var support string
	r.Read(func(st *gui.State) { support = st.Consent.Support })
	switch support {
	case gui.SupportOnRequest, gui.SupportStanding, gui.SupportNone:
	default:
		return ErrNoChoice
	}
	path := c.State
	if path == nil {
		path = setupstate.Path
	}
	p, err := path()
	if err != nil {
		return err
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	at := now()
	res, err := setupstate.Update(p, func(rec *setupstate.Record) error {
		rec.Installer = c.Installer
		rec.Consent = setupstate.NewConsent(at, c.Catalog, support, true)
		forgetAfterConsent(rec) // an earlier run's marks say nothing about what she agreed to now
		// An undo mark is still here only when the start could not read her profile on disk, without which no undo runs.
		// She has set her PC up anew since, and a later start must not offer to take that away as the rest of the old undo.
		rec.Undo = nil
		rec.Stages[string(gui.PageAnmelden)] = setupstate.StagePartial // done once page 5a has stored her key (Setup.KeyStored)
		for _, pg := range []gui.PageID{gui.PagePruefen, gui.PageEinverstanden} {
			rec.Stages[string(pg)] = setupstate.StageDone
		}
		return nil
	})
	if res.MovedAside != "" {
		c.Log.printf("einverstanden: the state record did not parse; kept as %s, a new one started", res.MovedAside)
	}
	if err != nil {
		return err
	}
	c.Log.printf("einverstanden: her consent is recorded in %s (support %s)", p, support)
	return nil
}

// afterSteps is the -WhatIf pass of the steps after her consent that run from her bundle: step 45, then the profile's
// steps with step 50 in their number order, as pages 6 and 7 run them. Every one carries -WhatIf.
func (c *ConsentStage) afterSteps() ([]Step, error) {
	if c.After == nil || c.Setup == nil {
		return nil, nil
	}
	d, err := c.Setup.Disk()
	if err != nil {
		return nil, err
	}
	lib, err := c.After.Lib()
	if err != nil {
		return nil, err
	}
	prof, err := profilSteps(d, lib, d.ProfileJSON(), true)
	if err != nil {
		return nil, err
	}
	return append(julesLocalSteps(d, c.Channel, "", true), prof...), nil
}
