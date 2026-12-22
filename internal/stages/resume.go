package stages

import (
	"errors"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// ErrNothingToResume: the state record holds no consent to go on after; the run starts at page 1.
var ErrNothingToResume = errors.New("stages: the state record holds no consent to resume after")

// ErrOtherConsent: her consent is for another version of the program, or for other texts; the run starts at page 1
// and asks her again.
var ErrOtherConsent = errors.New("stages: her consent is for another version of the program")

// ResumePage is where an earlier run goes on (contracts.md section 5): the first page after her consent whose stage
// is not finished; without one, the first whose stage waits for another part; without one, page 10, where
// «Rückgängig machen» is. Page 9 counts only when she chose support.
//
// Without her consent, with page 4 marked done, there is nothing to resume. Every page but page 10 runs steps, so it
// also needs a consent for this program (installer, as the record names it) and its texts (catalog).
func ResumePage(rec setupstate.Record, installer, catalog string) (gui.PageID, error) {
	if rec.Consent == nil || rec.Stages[string(gui.PageEinverstanden)] != StageDone {
		return "", ErrNothingToResume
	}
	page := gui.PageFertig
	for _, p := range AfterConsent {
		if p == gui.PageFernwartung && !supportChosen(rec.Consent.Support) {
			continue
		}
		mark := rec.Stages[string(p)]
		if mark == StageWaiting && page == gui.PageFertig {
			page = p
		}
		if mark != StageDone && mark != StageWaiting {
			page = p
			break
		}
	}
	if page != gui.PageFertig && (rec.Installer != installer || rec.Consent.Catalog != catalog) {
		return "", ErrOtherConsent
	}
	return page, nil
}
