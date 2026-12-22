// Package stages runs the guided installer's pages behind the window: it is
// the gui.Driver of the real program. Each page with a stage of its own is
// built here; the pages not built here yet go to Next (the replay of the
// preview, until t26 brings their stages).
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
	Key     *KeyStage     // page 5a, 1Password and her key
	Next    gui.Driver    // every other page, until its stage is built here
}

var _ gui.Driver = (*Driver)(nil)

// Enter implements gui.Driver.
func (d *Driver) Enter(ctx context.Context, page gui.PageID, u *gui.Updater) error {
	switch {
	case page == gui.PageAnmelden && d.SignIn != nil:
		return d.SignIn.Enter(ctx, u)
	case page == gui.PagePruefen && d.Check != nil:
		return d.Check.Enter(ctx, u)
	case page == gui.PageEinverstanden && d.Consent != nil:
		return d.Consent.Enter(ctx, u)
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
	if d.Next != nil {
		return d.Next.Act(ctx, page, action, value, u)
	}
	return nil
}

// ErrNotBuilt: the page's stage is not in this build yet.
var ErrNotBuilt = errors.New("stages: this page's stage is not built yet")

// Unbuilt is the program's Next until every stage is built here (pages 3
// and 4 with t21's engine, 5b onward with t26). Page 1 runs nothing (flow.md
// page 1) and passes; every other page fails with ErrNotBuilt instead of
// showing itself done.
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
