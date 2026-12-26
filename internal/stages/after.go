package stages

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// Stage is one page's stage after her consent (flow.md pages 5 to 10). Enter runs it and says how the state record
// marks it: StageDone; StageWaiting when its own part is done and another part waits (for an admin, or for a part this
// version does not have); StagePartial when it is not finished. A failed step is an error: the page fails, its mark
// stays partial, and «Nochmals versuchen» runs the stage again (every step is idempotent). Act takes her clicks on
// the page; handled is false for anything else.
type Stage interface {
	Enter(ctx context.Context, u PageUpdater) (mark string, err error)
	Act(ctx context.Context, action, value string, u PageUpdater) (handled bool, err error)
}

// PageUpdater is what a stage after her consent reports through and reads her choices with (*gui.Updater).
type PageUpdater interface {
	LineUpdater
	StateReader
}

// The stage marks of the state record (contracts.md section 5).
const (
	StageDone    = setupstate.StageDone
	StagePartial = setupstate.StagePartial
	StageWaiting = setupstate.StageWaiting
)

// ErrStepFailed: a step ended with exit code 1 (its FEHLT lines on the page say what failed).
var ErrStepFailed = errors.New("stages: a step failed")

// ErrNoKeyRef: a stage needs her key's item in 1Password, and there is none (page 5a did not store it).
var ErrNoKeyRef = errors.New("stages: her key is not in 1Password")

// Setup is what the stages after her consent share: her bundle on disk, her key's reference in 1Password, and the
// state record they mark.
type Setup struct {
	Profiles func() (string, error)   // the profile folder; nil: %LOCALAPPDATA%\JulesSolutions\installer\profile
	Memory   func() *downloads.Bundle // her bundle, in memory since page 2; nil, or nil returned, on a resumed run
	// FindKey finds her key's item in 1Password when page 5a did not store it in this run (a resumed run).
	FindKey func(ctx context.Context) (keystore.Ref, error)
	State   func() (string, error) // the state record; nil: setupstate.Path
	// SupportThere looks whether support access is on her PC; nil: support.Installed.
	SupportThere func() (bool, error)
	// EntryThere looks whether her Start-menu entry «Jules Fernwartung» is there; nil: support.EntryThere.
	EntryThere func() (bool, error)
	Log        Logf

	mu  sync.Mutex
	ref keystore.Ref
}

// lookForSupport asks her PC whether support access is there, whole or in part, and tells the pages. Her choice in this
// run does not say it: an earlier run may have set it up, and one without an administrator never did. Only where the PC
// does not answer (answered) does her choice stand in.
func (s *Setup) lookForSupport(u PageUpdater) (there, answered bool) {
	look := s.SupportThere
	if look == nil {
		look = support.Installed
	}
	there, err := look()
	if err != nil {
		s.Log.printf("fernwartung: whether it is on this PC: %v; going by her choice", err)
	}
	u.Update(func(st *gui.State) {
		if err != nil {
			there = supportChosen(st.Consent.Support)
		}
		st.SupportThere = there
	})
	return there, err == nil
}

// helpEntry reports whether the Start-menu entry that page 10 names is there. A PC that does not answer has none to name.
func (s *Setup) helpEntry() bool {
	look := s.EntryThere
	if look == nil {
		look = support.EntryThere
	}
	there, err := look()
	if err != nil {
		s.Log.printf("fertig: whether the Start-menu entry is there: %v", err)
	}
	return there
}

// RememberRemoval looks for a support access that she chose, that page 9 finished, and of which nothing is on her PC any
// more: she removed it, and what did it left no note (her window in the Start menu does). «nicht einrichten» then
// goes into rec and into the record on disk, before anything is planned, so that going on with another step never brings
// it back (contracts.md section 5). A new consent takes page 9's mark away, so a new yes counts. there is what the PC
// says; where it does not answer, her choice stands in, and nothing changes.
//
// Where her window left a note, whatever page 9's mark, the record takes it over here, and the note goes. While something
// is still there the removal may be at work, or may be declined, so the note stays and says it alone. A caller whose PC
// does not answer says there, so the note stays then too.
func (s *Setup) RememberRemoval(rec *setupstate.Record, there bool) bool {
	if there || rec.Consent == nil {
		return false
	}
	if rec.Removed {
		s.Log.printf("fernwartung: she removed it in the Start menu; «nicht einrichten» goes into the record")
		if err := s.update(func(r *setupstate.Record) {
			if r.Consent != nil {
				r.Consent.Support = setupstate.SupportNone
			}
		}); err != nil {
			s.Log.printf("fernwartung: her choice: %v", err)
			return true // the note still says it
		}
		rec.Removed = false
		return true
	}
	if !supportChosen(rec.Consent.Support) || rec.Stages[string(gui.PageFernwartung)] != StageDone {
		return false
	}
	s.Log.printf("fernwartung: it was set up, and nothing of it is on this PC any more: she removed it, and it stays removed")
	rec.Consent.Support = setupstate.SupportNone
	if err := s.setSupport(setupstate.SupportNone, StageDone); err != nil {
		s.Log.printf("fernwartung: her choice: %v", err)
	}
	return true
}

// heedRemoval is RememberRemoval while the program is open, for a page that is about to plan; it asks the PC as
// lookForSupport does. The record counts over what this run knows: since page 4 wrote it, only a removal has changed it,
// and her window in the Start menu notes one before it starts.
func (s *Setup) heedRemoval(u PageUpdater) {
	there, answered := s.lookForSupport(u)
	rec, err := s.record()
	if err != nil {
		s.Log.printf("fernwartung: the state record: %v; going by her choice in this run", err)
		return
	}
	if s.RememberRemoval(&rec, there || !answered) || rec.Consent != nil && rec.Consent.Support == setupstate.SupportNone {
		u.Update(func(st *gui.State) { st.Consent.Support = gui.SupportNone })
	}
}

// setSupport writes her support choice and page 9's mark into the record, in one go; an empty mark takes it away.
func (s *Setup) setSupport(choice, mark string) error {
	return s.update(func(r *setupstate.Record) {
		if r.Consent != nil {
			r.Consent.Support = choice
		}
		if mark == "" {
			delete(r.Stages, string(gui.PageFernwartung))
		} else {
			r.Stages[string(gui.PageFernwartung)] = mark
		}
	})
}

// Disk is her bundle on disk: unpacked from memory in a run that signed in, from the earlier run's zip in a
// resumed one. Each call checks every file again and writes back what changed, so no stage runs a stale file.
func (s *Setup) Disk() (*OnDisk, error) {
	base, err := profileDir(s.Profiles)
	if err != nil {
		return nil, err
	}
	if s.Memory != nil {
		if b := s.Memory(); b != nil {
			return Unpack(base, b)
		}
	}
	return LoadOnDisk(base)
}

// SetKeyRef records where page 5a stored her key.
func (s *Setup) SetKeyRef(r keystore.Ref) {
	s.mu.Lock()
	s.ref = r
	s.mu.Unlock()
}

// KeyStored is SetKeyRef with the sign-in marked done: a later start has no need of it. Page 5a calls it once her key is
// in her 1Password and read back, between two steps.
func (s *Setup) KeyStored(r keystore.Ref) {
	s.SetKeyRef(r)
	if err := s.Mark(gui.PageAnmelden, StageDone); err != nil {
		s.Log.printf("stages: %v; a later start asks her to sign in again", err)
	}
}

// KeyLost takes that back: her key is not in her 1Password after all, and only the sign-in gives her a new one.
func (s *Setup) KeyLost() {
	if err := s.Mark(gui.PageAnmelden, StagePartial); err != nil {
		s.Log.printf("stages: %v", err)
	}
}

// KeyRef is her key's item in 1Password: where page 5a stored it, or, in a resumed run, the item FindKey finds.
func (s *Setup) KeyRef(ctx context.Context) (keystore.Ref, error) {
	s.mu.Lock()
	r := s.ref
	s.mu.Unlock()
	if r != "" {
		return r, nil
	}
	if s.FindKey == nil {
		return "", ErrNoKeyRef
	}
	r, err := s.FindKey(ctx)
	if err != nil {
		return "", err
	}
	if r == "" {
		return "", ErrNoKeyRef
	}
	s.SetKeyRef(r)
	return r, nil
}

func (s *Setup) statePath() (string, error) {
	if s.State != nil {
		return s.State()
	}
	return setupstate.Path()
}

// Mark writes a page's stage mark into the state record. It runs only between stages: before a stage's first
// step and after its last (contracts.md section 5).
func (s *Setup) Mark(page gui.PageID, mark string) error {
	if err := s.update(func(r *setupstate.Record) { r.Stages[string(page)] = mark }); err != nil {
		return err
	}
	s.Log.printf("stages: %s marked %s", page, mark)
	return nil
}

// update changes the program's keys in the state record.
func (s *Setup) update(f func(r *setupstate.Record)) error {
	p, err := s.statePath()
	if err != nil {
		return err
	}
	res, err := setupstate.Update(p, func(r *setupstate.Record) error { f(r); return nil })
	if res.MovedAside != "" {
		s.Log.printf("stages: the state record did not parse; kept as %s, a new one started", res.MovedAside)
	}
	return err
}

// UndoBegins marks the undo before its first step (contracts.md section 5): a start after an undo that was cut off, or
// in which a step failed, finds the mark, goes to page 10 and offers to finish it. Only Withdraw takes the mark away.
func (s *Setup) UndoBegins(at time.Time) error {
	return s.update(func(r *setupstate.Record) { r.Undo = setupstate.NewUndo(at) })
}

// record reads the state record.
func (s *Setup) record() (setupstate.Record, error) {
	p, err := s.statePath()
	if err != nil {
		return setupstate.Record{}, err
	}
	return setupstate.Read(p)
}

// Withdraw takes her consent out of the state record after a full «Rückgängig machen», with page 4's mark, the marks
// of the stages after it and the undo's own: nothing runs again before she has consented again (REQ-GI-003).
func (s *Setup) Withdraw() error {
	return s.update(func(r *setupstate.Record) {
		r.Consent, r.Undo = nil, nil
		delete(r.Stages, string(gui.PageEinverstanden))
		delete(r.Stages, string(gui.PageFertig))
		forgetAfterConsent(r)
	})
}

// forgetAfterConsent takes out the marks of the stages after page 4, but not page 10's: what an earlier run set up is still
// there, and that mark keeps «Rückgängig machen» within reach when the new run stops on the way (contracts.md section 5).
func forgetAfterConsent(r *setupstate.Record) {
	for _, pg := range AfterConsent {
		if pg != gui.PageFertig {
			delete(r.Stages, string(pg))
		}
	}
}

// The engine's steps after her consent, by file name.
const (
	step10 = "10-Prepare-Windows.ps1"
	step20 = "20-Install-Toolchain.ps1"
	step45 = "45-Install-JulesLocal.ps1"
	step50 = "50-Set-McpConfig.ps1"
)

// keyEnv is the variable step 45 reads her key from for the logged-in download (-KeyEnv): op run fills it from
// 1Password for that one process.
const keyEnv = "JULES_INSTALLER_KEY"

// JulesLocalPath is jules-api's logged-in download of jules-local, latest (contracts.md section 3).
const JulesLocalPath = "/api/vault/jules-local"

// julesLocalSteps is page 6: jules-local from the logged-in download (step 45). whatIf is page 4's pass: no key,
// nothing fetched.
func julesLocalSteps(d *OnDisk, channel string, ref keystore.Ref, whatIf bool) []Step {
	s := Step{ID: "45", Script: step45, Args: []string{"-Client", d.Client, "-Channel", channel}}
	if whatIf {
		s.Args = append(s.Args, "-WhatIf")
		return []Step{s}
	}
	s.Args = append(s.Args, "-KeyEnv", keyEnv)
	s.Refs = map[string]string{keyEnv: string(ref)}
	return []Step{s}
}

// profilSteps is page 7: the profile's steps and engine step 50 in their number order (30, 40, 50, 60, 70). Step 50
// writes .mcp.json into her vault, so it runs after step 30 has made or cloned it; with -KeyItem it writes her key's
// reference into her client file, which step 70's launcher reads. whatIf is page 4's pass: 50 without -KeyItem and
// -TestKey, so nothing in her 1Password is read before her consent. profileJSON is the profile's steps' -ProfileJson.
func profilSteps(d *OnDisk, lib, profileJSON string, whatIf bool) ([]Step, error) {
	ps, err := d.ProfileSteps()
	if err != nil {
		return nil, err
	}
	for i := range ps {
		ps[i].Args = append([]string{"-Client", d.Client, "-EngineLib", lib, "-ProfileJson", profileJSON}, ps[i].Args...)
		if whatIf {
			ps[i].Args = append(ps[i].Args, "-WhatIf")
		}
	}
	s50 := Step{ID: "50", Script: step50, Args: []string{"-Client", d.Client}}
	if whatIf {
		s50.Args = append(s50.Args, "-WhatIf")
	} else {
		s50.Args = append(s50.Args, "-KeyItem", keystore.ItemTitle, "-TestKey")
	}
	out := make([]Step, 0, len(ps)+1)
	placed := false
	for _, s := range ps {
		if !placed && stepLess(s50.ID, s.ID) {
			out, placed = append(out, s50), true
		}
		out = append(out, s)
	}
	if !placed {
		out = append(out, s50)
	}
	return out, nil
}

// runSteps runs steps in order, each line to the page. A step that exits 1 stops the list: ErrStepFailed.
func runSteps(ctx context.Context, r Runner, steps []Step, u LineUpdater, before func(Step), log Logf) error {
	for _, s := range steps {
		if before != nil {
			before(s)
		}
		exit, stderr, err := r.RunStep(ctx, s, u.Line)
		if err != nil {
			return err
		}
		if exit != 0 {
			log.printf("stages: step %s ended with %d; stderr: %s", s.ID, exit, stderr)
			return fmt.Errorf("%w: step %s ended with %d", ErrStepFailed, s.ID, exit)
		}
	}
	return nil
}

// expandWin expands %NAME% references in a Windows path, as the engine does ([Environment]::ExpandEnvironmentVariables).
func expandWin(p string) string {
	p = winVar.ReplaceAllStringFunc(p, func(m string) string {
		if v := os.Getenv(m[1 : len(m)-1]); v != "" {
			return v
		}
		return m
	})
	return strings.TrimRight(filepath.FromSlash(p), `\/`)
}

// VaultDir is her vault's folder, as the profile's steps resolve vault.dir.
func (d *OnDisk) VaultDir() string { return expandWin(d.Profile.Vault.Dir) }

// setting is a string value of the profile's settings (contracts.md section 2), or def.
func (d *OnDisk) setting(name, def string) string {
	if v, ok := d.Profile.Settings[name].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

// envName is a Windows environment variable name a setting may give.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
