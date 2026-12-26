// Package stages runs the guided installer's pages behind the window: it is
// the gui.Driver of the real program. Each page with a stage of its own is
// built here; a page without one goes to Next.
package stages

import (
	"context"
	"errors"
	"fmt"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

// Updater is what a stage changes on the window: *gui.Updater in the program,
// a plain state in the tests.
type Updater interface {
	Update(func(s *gui.State))
	Phase(p gui.Phase)
}

// Logf writes one line to the installer's log (never a key).
type Logf func(format string, args ...any)

func (l Logf) printf(format string, args ...any) {
	if l != nil {
		l(format, args...)
	}
}

// Driver is the gui.Driver of the program.
type Driver struct {
	SignIn  *SignIn       // page 2
	Check   *CheckStage   // page 3, the read-only check
	Consent *ConsentStage // page 4, the -WhatIf pass and her consent
	Key     *KeyStage     // page 5a, 1Password and her key, when Programmes is not set
	// The stages after her consent (pages 5 to 10). Each is marked in the state record before its first step and
	// after its last (Setup.Mark): a resumed run starts at the first page not marked done.
	Programmes Stage // page 5: 1Password, her programs, the machine part
	JulesLocal Stage // page 6
	Profil     Stage // page 7
	Claude     Stage // page 8
	Support    Stage // page 9
	Fertig     Stage // page 10
	Setup      *Setup
	Next       gui.Driver // every other page
}

var _ gui.Driver = (*Driver)(nil)

// stage is page's stage after her consent, or nil.
func (d *Driver) stage(page gui.PageID) Stage {
	var s Stage
	switch page {
	case gui.PageProgramme:
		s = d.Programmes
	case gui.PageJulesLocal:
		s = d.JulesLocal
	case gui.PageProfil:
		s = d.Profil
	case gui.PageClaude:
		s = d.Claude
	case gui.PageFernwartung:
		s = d.Support
	case gui.PageFertig:
		s = d.Fertig
	}
	if s == nil || d.Setup == nil {
		return nil
	}
	return s
}

// enterStage runs a stage after her consent between its two marks: partial before its first step, then the mark
// the stage gives. A stage that fails keeps partial.
//
// Page 10 runs no step, and its mark says that it was reached once: it is never taken back to partial.
func (d *Driver) enterStage(ctx context.Context, page gui.PageID, s Stage, u PageUpdater) error {
	if page == gui.PageFernwartung {
		d.Setup.heedRemoval(u) // it goes by the page's mark, which is partial from here on
	}
	if page != gui.PageFertig {
		if err := d.Setup.Mark(page, StagePartial); err != nil {
			return err
		}
	}
	mark, err := s.Enter(ctx, u)
	if err != nil {
		return err
	}
	return d.Setup.Mark(page, mark)
}

// Enter implements gui.Driver.
func (d *Driver) Enter(ctx context.Context, page gui.PageID, u *gui.Updater) error {
	switch {
	case page == gui.PageAnmelden && d.SignIn != nil:
		return d.SignIn.Enter(ctx, u)
	case page == gui.PagePruefen && d.Check != nil:
		return d.Check.Enter(ctx, u)
	case page == gui.PageEinverstanden && d.Consent != nil:
		return d.Consent.Enter(ctx, u)
	case d.stage(page) != nil:
		return d.enterStage(ctx, page, d.stage(page), u)
	case page == gui.PageProgramme && d.Key != nil:
		if err := d.Key.Enter(ctx, u); err != nil {
			return err
		}
	}
	if d.Next != nil {
		return d.Next.Enter(ctx, page, u)
	}
	return nil
}

// Act implements gui.Driver.
func (d *Driver) Act(ctx context.Context, page gui.PageID, action, value string, u *gui.Updater) error {
	if page == gui.PageAnmelden && d.SignIn != nil {
		if handled, err := d.SignIn.Act(ctx, action, value, u); handled {
			return err
		}
	}
	if page == gui.PagePruefen && d.Check != nil {
		if handled, err := d.Check.Act(ctx, action); handled {
			return err
		}
	}
	if page == gui.PageEinverstanden && d.Consent != nil {
		if action == gui.ActAbbrechen && d.SignIn != nil {
			// «Abbrechen» says nothing was changed and her key is deleted (einverstanden.abgebrochen): it is,
			// before the page says so. Her consent is not given, so a minted key is revoked.
			d.SignIn.Close(false)
		}
		if handled, err := d.Consent.Act(action, u, u); handled {
			return err
		}
	}
	if s := d.stage(page); s != nil {
		if handled, err := s.Act(ctx, action, value, u); handled {
			return err
		}
	}
	if d.Next != nil {
		return d.Next.Act(ctx, page, action, value, u)
	}
	return nil
}

// ErrNotBuilt: the page's stage is not in this build yet.
var ErrNotBuilt = errors.New("stages: this page's stage is not built yet")

// Unbuilt is the program's Next: page 1 runs nothing (flow.md page 1) and
// passes; any other page that reaches it has no stage in this build and fails
// with ErrNotBuilt instead of showing itself done.
type Unbuilt struct{}

var _ gui.Driver = Unbuilt{}

// Enter implements gui.Driver.
func (Unbuilt) Enter(_ context.Context, page gui.PageID, _ *gui.Updater) error {
	if page == gui.PageWillkommen {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNotBuilt, page)
}

// Act implements gui.Driver.
func (Unbuilt) Act(context.Context, gui.PageID, string, string, *gui.Updater) error { return nil }

// Close ends the run (gui.Closer): before her consent her key is revoked, and
// in any case it is wiped. The program ends after it, so it gives the revokes
// still retrying up to RevokeSettle (the window is closed by then).
func (d *Driver) Close(consented bool) {
	if d.SignIn != nil {
		d.SignIn.Close(consented)
		d.SignIn.WaitRevokes(RevokeSettle)
	}
}
