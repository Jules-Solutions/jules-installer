package stages

import (
	"errors"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// ErrNothingToResume: the state record holds no consent to go on after; the run starts at page 1.
var ErrNothingToResume = errors.New("stages: the state record holds no consent to resume after")

// ErrOtherConsent: her consent is for another version of the program, or for other texts, and page 10 was never
// reached; the run starts at page 1 and asks her again.
var ErrOtherConsent = errors.New("stages: her consent is for another version of the program")

// Where is what a start can go on with after an earlier run (contracts.md section 5).
type Where struct {
	// Page is where «Weitermachen» goes on: the sign-in, or a page after her consent. Empty: no part of the setup is
	// open, or her consent is for another version of the program.
	Page gui.PageID
	// Last: page 10 was reached once, so a start offers it directly, with «Rückgängig machen», in every version of the
	// program: page 10 only shows and reverts.
	Last bool
	// Undo: an undo began and has not finished. The start goes to page 10 and offers to finish it, and to nothing else:
	// going on would install again what she was taking away.
	Undo *setupstate.Undo
}

// Resume reads rec for the running program (installer, as the record names it, and its texts, catalog).
//
// A run goes on at the first page whose stage is not finished; without one, at the first whose stage waits for another
// part. Page 9 counts when she chose support, or when support access is on her PC (supportThere) and the page can offer to
// remove it. The sign-in is finished only once her key is in her 1Password (page 5a, Setup.KeyStored): until then the key
// was only in memory, closing the window revoked it, and the run goes on there.
// Without her consent, with page 4 marked done, there is nothing to go on with.
func Resume(rec setupstate.Record, installer, catalog string, supportThere bool) (Where, error) {
	if rec.Undo != nil {
		return Where{Undo: rec.Undo}, nil
	}
	if rec.Consent == nil || rec.Stages[string(gui.PageEinverstanden)] != StageDone {
		return Where{}, ErrNothingToResume
	}
	w := Where{Last: rec.Stages[string(gui.PageFertig)] == StageDone}
	for _, p := range append([]gui.PageID{gui.PageAnmelden}, AfterConsent...) {
		if p == gui.PageFertig || p == gui.PageFernwartung && !countsSupport(rec, supportThere) {
			continue
		}
		mark := rec.Stages[string(p)]
		if mark != StageDone && mark != StageWaiting {
			w.Page = p
			break
		}
		if w.Page == "" && mark == StageWaiting {
			w.Page = p
		}
	}
	if w.Page == "" { // only page 10 is left
		w.Last = true
		return w, nil
	}
	if rec.Installer != installer || rec.Consent.Catalog != catalog {
		if !w.Last {
			return Where{}, ErrOtherConsent
		}
		w.Page = ""
	}
	return w, nil
}

// countsSupport: page 9 belongs to her run.
func countsSupport(rec setupstate.Record, supportThere bool) bool {
	return supportThere || rec.Consent != nil && supportChosen(rec.Consent.Support)
}
