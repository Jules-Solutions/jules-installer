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
	noteSupportFailed       = i18n.Key("fernwartung.fehlgeschlagen")        // the setup did not finish and left a part
	noteSupportFailedClean  = i18n.Key("fernwartung.fehlgeschlagen_leer")   // the setup did not finish and left nothing
	noteSupportRemoveFailed = i18n.Key("fernwartung.entfernen_fehler")      // the removal left parts
	noteSupportRemoveNo     = i18n.Key("fernwartung.entfernen_abgebrochen") // the removal's prompt was cancelled
)

// ErrSupportFailed: the support setup did not finish (its parts are in the log); page 9 fails, and «Nochmals
// versuchen» runs the setup again in an elevated run of its own.
var ErrSupportFailed = errors.New("stages: the support setup did not finish")

// ErrSupportBusy: «Fernwartung entfernen» while the page's own stage or a removal runs.
var ErrSupportBusy = errors.New("stages: page 9 is at work already")

// SupportStage is page 9, «Fernwartung» (flow.md page 9): the machine part of support access, set up by t32's
// support setup (internal/support) in page 5's elevated run, and the page's honest state of it:
//
//   - wartet: the page has not looked yet, because an earlier start's elevated run is still at work; the note says so,
//     and there is nothing to click;
//   - nicht_gewaehlt: she chose «nicht einrichten» on page 4, and nothing is there (done);
//   - abgewaehlt: she chose «nicht einrichten», and an earlier run's support access is there: the page says so and
//     offers to remove it (done);
//   - von_frueher: an earlier run's support access is there, and this run did not set it up anew, because this build
//     cannot, something stood in the way or the prompt was cancelled: it is as it was, and she may remove it;
//   - nicht_gebaut: this build cannot set it up (no support key, or not the mode she chose; waiting);
//   - eingerichtet: the setup finished, the gate is closed, the Start-menu entry is there (done);
//   - fehlgeschlagen: the setup did not finish; «Nochmals versuchen» runs it in a run of its own, «Fernwartung
//     entfernen» removes what it set up, where it left something, and «Später mit Jules» goes on without it (failed);
//   - abgelehnt: something on this PC stands in the way (an SSH server of its own, the firewall off); the setup changed
//     nothing, and the page says what it is and to call Jules (waiting: a later start tries again);
//   - spaeter: the admin prompt was cancelled; nothing is set up (waiting: a later start asks again).
//
// Whether support access is there is looked up on the PC (Setup.lookForSupport), never taken from her choice: she must be
// able to rely on what the page says (REQ-GI-010).
//
// Page 5's run hands its outcome over in Outcome. Without one (a resumed run, or «Nochmals versuchen» here), the page
// runs the setup in an elevated run of its own, with its own admin prompt. «Fernwartung entfernen» runs t32's
// removal (support.RemoveStep), one more admin prompt, as the page says. The two never run beside each other: whichever
// came second would decide what is on her PC.
type SupportStage struct {
	Machine Elevated        // nil: this program has no elevated phase (the page says support cannot be set up)
	Outcome *MachineOutcome // page 5's run
	// Available reports whether this build can set up support; nil: support.Available (the support key).
	Available func() error
	PC        func() string // the setup's pc argument; nil: step 00's record says (pcKind)
	// Setup looks for support access on the PC, and writes her choice «nicht» once she removes it here, so no later start
	// sets it up again.
	Setup *Setup
	Log   Logf

	mu   sync.Mutex
	busy bool
}

var _ Stage = (*SupportStage)(nil)

// claim takes the page for its own stage or for a removal, one at a time.
func (s *SupportStage) claim() (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return nil, false
	}
	s.busy = true
	return func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}, true
}

// Enter implements Stage.
func (s *SupportStage) Enter(ctx context.Context, u PageUpdater) (string, error) {
	release, ok := s.claim()
	if !ok {
		return "", ErrSupportBusy
	}
	defer release()
	u.Update(func(st *gui.State) {
		st.Support = gui.SupportStage{Step: supportWaits}
		delete(st.Notes, gui.PageFernwartung)
	})
	step := func(v string) { u.Update(func(st *gui.State) { st.Support.Step = v }) }
	if err := awaitAdmin(ctx, s.Machine, gui.PageFernwartung, u, s.Log); err != nil {
		return "", err
	}
	s.Setup.heedRemoval(u) // also of the run it waited for: her window in the Start menu
	var mode string
	var addr i18n.Address
	var there bool
	u.Read(func(st *gui.State) { mode, addr, there = st.Consent.Support, st.Address, st.SupportThere })
	if !supportChosen(mode) {
		if there {
			step(supportUnwanted)
		} else {
			step("nicht_gewaehlt")
		}
		return StageDone, nil
	}
	// notNow: this run did not set it up. What an earlier one left is there all the same.
	notNow := func(v, mark string) (string, error) {
		if there {
			step(supportEarlier)
		} else {
			step(v)
		}
		return mark, nil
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
		if there {
			return notNow(supportNotHere, StageDone) // she chose it, and it is there
		}
		return notNow(supportNotHere, StageWaiting)
	}
	switch s.Outcome.takeSupport() {
	case supportSetUp:
		step(supportSetUp)
		return StageDone, nil
	case supportFailed:
		return s.failed(u, there, nil)
	case supportRefused:
		if there {
			s.Log.printf("fernwartung: not set up anew: %s", s.Outcome.reason().Key)
			return notNow(supportRefused, StageWaiting)
		}
		return s.refused(u, s.Outcome.reason())
	case supportLater:
		return notNow(supportLater, StageWaiting)
	case supportNotHere:
		return notNow(supportNotHere, StageWaiting)
	}
	// No outcome of page 5 in this run: a run of its own.
	entry.Args[support.ArgPC] = pc()
	step("admin")
	u.Phase(gui.PhaseRunning)
	res, err := runElevated(ctx, s.Machine, elevate.Plan{*entry}, gui.PageFernwartung, u, s.Log)
	there, _ = s.Setup.lookForSupport(u)
	switch {
	case errors.Is(err, elevate.ErrCancelled):
		return notNow(supportLater, StageWaiting)
	case err != nil:
		s.Log.printf("fernwartung: %v", err)
		return s.failed(u, there, err)
	}
	showResult(res, nil, s.Log)
	switch got, why := supportResult(res); got {
	case supportSetUp:
		step(supportSetUp)
		return StageDone, nil
	case supportRefused:
		if there {
			s.Log.printf("fernwartung: not set up anew: %s", why.Key)
			return notNow(supportRefused, StageWaiting)
		}
		return s.refused(u, why)
	}
	return s.failed(u, there, nil)
}

// refused is the page after a setup that found something in its way: why is the note. Nothing was changed, so there is
// nothing to try again here and nothing to remove, and her run goes on.
func (s *SupportStage) refused(u PageUpdater, why gui.Text) (string, error) {
	u.Update(func(st *gui.State) { st.Support.Step, st.Notes[gui.PageFernwartung] = supportRefused, why })
	return StageWaiting, nil
}

// failed is the page after a setup that did not finish: the note, and «Fernwartung entfernen» where it left something.
func (s *SupportStage) failed(u PageUpdater, there bool, err error) (string, error) {
	note := noteSupportFailedClean
	switch {
	case errors.Is(err, elevate.ErrRunning):
		note = noteAdminBusy
	case there:
		note = noteSupportFailed
	}
	u.Update(func(st *gui.State) {
		st.Support.Step = supportFailed
		st.Notes[gui.PageFernwartung] = gui.T(note)
	})
	return "", ErrSupportFailed
}

// Act implements Stage: «Fernwartung entfernen» runs t32's removal in an elevated run, one more admin prompt; «Später mit
// Jules» goes on from a setup that failed. Its page keeps the mark partial, so a later start comes back to it.
//
// Closing her window does not end a removal. That she does not want support access any more is in the record before the
// removal starts, so no start meanwhile or after it sets it up again; the mark stays partial until it has finished.
func (s *SupportStage) Act(ctx context.Context, action, _ string, u PageUpdater) (bool, error) {
	if action == gui.ActSpaeter {
		failed := false
		u.Read(func(st *gui.State) { failed = st.Support.Step == supportFailed })
		if failed {
			u.Phase(gui.PhaseDone)
		}
		return true, nil
	}
	if action != gui.ActEntfernen {
		return false, nil
	}
	if s.Machine == nil {
		return true, nil // nothing set up: the page offers no removal
	}
	release, ok := s.claim()
	if !ok {
		return true, ErrSupportBusy
	}
	defer release()
	choose := func(choice, mark string) {
		u.Update(func(st *gui.State) { st.Consent.Support = choice })
		if err := s.Setup.setSupport(choice, mark); err != nil {
			s.Log.printf("fernwartung: her choice: %v", err)
		}
	}
	var before, choice string
	u.Read(func(st *gui.State) { before, choice = st.Support.Step, st.Consent.Support })
	rec, err := s.Setup.record()
	if err != nil {
		s.Log.printf("fernwartung: the state record: %v", err)
	} else if rec.Consent != nil {
		choice = rec.Consent.Support // her window in the Start menu may have noted a removal since this page opened
	}
	u.Update(func(st *gui.State) {
		st.Support.Step = "entfernen"
		delete(st.Notes, gui.PageFernwartung)
	})
	u.Phase(gui.PhaseRunning)
	choose(gui.SupportNone, StagePartial)
	// asItWas: nothing ran, so the page and her choice are as they were.
	asItWas := func(note i18n.Key) (bool, error) {
		choose(choice, rec.Stages[string(gui.PageFernwartung)])
		u.Update(func(st *gui.State) {
			st.Support.Step = before
			st.Notes[gui.PageFernwartung] = gui.T(note)
		})
		u.Phase(gui.PhaseDone)
		return true, nil
	}
	res, err := runElevated(ctx, s.Machine, elevate.Plan{{Step: support.RemoveStep, Args: map[string]string{}}}, gui.PageFernwartung, u, s.Log)
	switch {
	case errors.Is(err, elevate.ErrCancelled):
		return asItWas(noteSupportRemoveNo)
	case errors.Is(err, elevate.ErrRunning):
		s.Log.printf("fernwartung: removal: %v", err)
		return asItWas(noteAdminBusy)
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
	s.Setup.lookForSupport(u)
	if err != nil { // the mark stays partial: a later start comes back to this page and offers the removal again
		s.Log.printf("fernwartung: removal: %v", err)
		u.Update(func(st *gui.State) {
			st.Support.Step = supportFailed
			st.Notes[gui.PageFernwartung] = gui.T(noteSupportRemoveFailed)
		})
		u.Phase(gui.PhaseDone)
		return true, nil
	}
	if err := s.Setup.Mark(gui.PageFernwartung, StageDone); err != nil {
		s.Log.printf("fernwartung: the page's mark: %v", err)
	}
	s.Log.printf("fernwartung: removed")
	u.Update(func(st *gui.State) { st.Support.Step, st.Support.AtBoot = "entfernt", atBoot })
	u.Phase(gui.PhaseDone)
	return true, nil
}
