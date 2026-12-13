package stages

import (
	"errors"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// ErrNothingToResume: --resume found no consent in the state record; the run starts at page 1.
var ErrNothingToResume = errors.New("stages: the state record holds no consent to resume after")

// ResumePage is where --resume starts (contracts.md section 5): the first page after her consent whose stage is not
// marked done; page 9 only when she chose support. All done: page 10, where «Rückgängig machen» is. Without her
// consent (and pages 2 to 4 marked done with it) there is nothing to resume.
func ResumePage(rec setupstate.Record) (gui.PageID, error) {
	if rec.Consent == nil || rec.Stages[string(gui.PageEinverstanden)] != StageDone {
		return "", ErrNothingToResume
	}
	for _, p := range AfterConsent {
		if p == gui.PageFernwartung && !supportChosen(rec.Consent.Support) {
			continue
		}
		if rec.Stages[string(p)] != StageDone {
			return p, nil
		}
	}
	return gui.PageFertig, nil
}
