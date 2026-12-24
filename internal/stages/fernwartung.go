package stages

import (
	"context"
	"errors"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// Page 9's notes (drafts for his read at t52).
const (
	noteSupportFailed       = i18n.Key("fernwartung.fehlgeschlagen")        // the setup did not finish
	noteSupportRemoveFailed = i18n.Key("fernwartung.entfernen_fehler")      // the removal left parts
	noteSupportRemoveNo     = i18n.Key("fernwartung.entfernen_abgebrochen") // the removal's prompt was cancelled
)

// ErrSupportFailed: the support setup did not finish (its parts are in the log); page 9 fails, and «Nochmals
// versuchen» runs the setup again in an elevated run of its own.
var ErrSupportFailed = errors.New("stages: the support setup did not finish")

// ErrSupportBusy: «Fernwartung entfernen» while a removal runs.
var ErrSupportBusy = errors.New("stages: the support removal runs already")

// SupportStage is page 9, «Fernwartung» (flow.md page 9): the machine part of support access, set up by t32's
// support setup (internal/support) in page 5's elevated run, and the page's honest state of it:
//
//   - nicht_gewaehlt: she chose «nicht einrichten» on page 4; nothing is set up (done);
//   - nicht_gebaut: this build cannot set it up (no support key, or not the mode she chose; waiting);
//   - eingerichtet: the setup finished, the gate is closed, the Start-menu entry is there (done);
//   - fehlgeschlagen: the setup did not finish; «Nochmals versuchen» runs it in a run of its own, «Fernwartung
//     entfernen» removes what it set up (failed);
//   - abgelehnt: something on this PC stands in the way (an SSH server of its own, the firewall off); the setup changed
//     nothing, and the page says what it is and to call Jules (waiting: a later start tries again);
//   - spaeter: the admin prompt was cancelled; nothing is set up (waiting: a later start asks again).
//
// Page 5's run hands its outcome over in Outcome. Without one (a resumed run, or «Nochmals versuchen» here), the page
// runs the setup in an elevated run of its own, with its own admin prompt. «Fernwartung entfernen» runs t32's
// removal (support.RemoveStep), one more admin prompt, as the page says.
type SupportStage struct {
	Machine Elevated        // nil: this program has no elevated phase (the page says support cannot be set up)
	Outcome *MachineOutcome // page 5's run
	// Available reports whether this build can set up support; nil: support.Available (the support key).
	Available func() error
	PC        func() string // the setup's pc argument; nil: step 00's record says (pcKind)
	// Setup marks the page done once she removed support here, so a resumed run does not set it up again.
	Setup *Setup
	Log   Logf

	mu   sync.Mutex
	busy bool
}

var _ Stage = (*SupportStage)(nil)

// Enter implements Stage.
func (s *SupportStage) Enter(ctx context.Context, u PageUpdater) (string, error) {
	u.Update(func(st *gui.State) {
		st.Support = gui.SupportStage{}
		delete(st.Notes, gui.PageFernwartung)
	})
	var mode string
	var addr i18n.Address
	u.Read(func(st *gui.State) { mode, addr = st.Consent.Support, st.Address })
	step := func(v string) { u.Update(func(st *gui.State) { st.Support.Step = v }) }
	if !supportChosen(mode) {
		step("nicht_gewaehlt")
		return StageDone, nil
	}
	pc := s.PC
	if pc == nil {
		pc = defaultPC(s.Log)
	}
	entry, err := supportEntry(mode, "", addr, s.Available)
	if err == nil && s.Machine == nil {
		err = errors.New("this program has no elevated phase")
	}
	if err != nil {
		s.Log.printf("fernwartung: support is not set up: %v", err)
		step(supportNotHere)
		return StageWaiting, nil
	}
	switch s.Outcome.takeSupport() {
	case supportSetUp:
		step(supportSetUp)
		return StageDone, nil
	case supportFailed:
		return s.failed(u)
	case supportRefused:
		return s.refused(u, s.Outcome.reason())
	case supportLater:
		step(supportLater)
		return StageWaiting, nil
	case supportNotHere:
		step(supportNotHere)
		return StageWaiting, nil
	}
	// No outcome of page 5 in this run: a run of its own.
	entry.Args[support.ArgPC] = pc()
	step("admin")
	u.Phase(gui.PhaseRunning)
	res, err := s.Machine.Run(ctx, elevate.Plan{*entry})
	switch {
	case errors.Is(err, elevate.ErrCancelled):
		step(supportLater)
		return StageWaiting, nil
	case err != nil:
		s.Log.printf("fernwartung: %v", err)
		return s.failed(u)
	}
	showResult(res, nil, s.Log)
	switch got, why := supportResult(res); got {
	case supportSetUp:
		step(supportSetUp)
		return StageDone, nil
	case supportRefused:
		return s.refused(u, why)
	}
	return s.failed(u)
}

// refused is the page after a setup that found something in its way: why is the note. Nothing was changed, so there is
// nothing to try again here and nothing to remove, and her run goes on.
func (s *SupportStage) refused(u PageUpdater, why gui.Text) (string, error) {
	u.Update(func(st *gui.State) { st.Support.Step, st.Notes[gui.PageFernwartung] = supportRefused, why })
	return StageWaiting, nil
}

// failed is the page after a setup that did not finish: the note, and «Fernwartung entfernen» for what it set up.
func (s *SupportStage) failed(u PageUpdater) (string, error) {
	u.Update(func(st *gui.State) {
		st.Support.Step = supportFailed
		st.Notes[gui.PageFernwartung] = gui.T(noteSupportFailed)
	})
	return "", ErrSupportFailed
}

// Act implements Stage: «Fernwartung entfernen» runs t32's removal in an elevated run, one more admin prompt.
func (s *SupportStage) Act(ctx context.Context, action, _ string, u PageUpdater) (bool, error) {
	if action != gui.ActEntfernen {
		return false, nil
	}
	if s.Machine == nil {
		return true, nil // nothing set up: the page offers no removal
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return true, ErrSupportBusy
	}
	s.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()
	var before string
	u.Read(func(st *gui.State) { before = st.Support.Step })
	u.Update(func(st *gui.State) {
		st.Support.Step = "entfernen"
		delete(st.Notes, gui.PageFernwartung)
	})
	u.Phase(gui.PhaseRunning)
	res, err := s.Machine.Run(ctx, elevate.Plan{{Step: support.RemoveStep, Args: map[string]string{}}})
	if errors.Is(err, elevate.ErrCancelled) {
		u.Update(func(st *gui.State) {
			st.Support.Step = before
			st.Notes[gui.PageFernwartung] = gui.T(noteSupportRemoveNo)
		})
		u.Phase(gui.PhaseDone)
		return true, nil
	}
	atBoot := false
	if err == nil {
		showResult(res, nil, s.Log)
		r, ok := stepResult(res, support.RemoveStep)
		if !ok || !entryDone(r) {
			err = errors.New("the removal left parts")
		}
		atBoot = support.FinishesAtBoot(r)
	}
	if err != nil {
		s.Log.printf("fernwartung: removal: %v", err)
		u.Update(func(st *gui.State) {
			st.Support.Step = supportFailed
			st.Notes[gui.PageFernwartung] = gui.T(noteSupportRemoveFailed)
		})
		u.Phase(gui.PhaseDone)
		return true, nil
	}
	s.Log.printf("fernwartung: removed")
	if s.Setup != nil {
		if err := s.Setup.Mark(gui.PageFernwartung, StageDone); err != nil {
			s.Log.printf("fernwartung: the page's mark: %v", err)
		}
	}
	u.Update(func(st *gui.State) { st.Support.Step, st.Support.AtBoot = "entfernt", atBoot })
	u.Phase(gui.PhaseDone)
	return true, nil
}
