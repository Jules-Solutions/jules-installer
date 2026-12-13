package stages

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// blockingSteps holds step 10 until release is closed, so «Abbrechen» can be clicked while page 4's -WhatIf pass
// runs. Like a step that does not notice its end, it ignores ctx.
type blockingSteps struct {
	fakeSteps
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func (b *blockingSteps) Run(ctx context.Context, script string, args []string, line func(string)) (int, string, error) {
	if script == "10-Prepare-Windows.ps1" {
		b.once.Do(func() { close(b.started) })
		<-b.release
	}
	return b.fakeSteps.Run(ctx, script, args, line)
}

// The #18 review's probe P1, finding 1: «Abbrechen» while page 4's -WhatIf pass runs ends the pass. When the pass's
// step returns after it, nothing of the pass changes the page: page 4 stays stopped, «Einverstanden» is not offered
// again, and no consent can be recorded with the key «Abbrechen» revoked.
func TestRev18AbbrechenWhileWhatIfRuns(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "profile")
	state := filepath.Join(root, "setup-state.json")
	b := testBundle(t)
	a := &fakeAuth{}
	steps := &blockingSteps{fakeSteps: fakeSteps{out: planLines()}, release: make(chan struct{}), started: make(chan struct{})}
	steps.out[preflightScript] = checkLines(plantRecord(t))
	t.Setenv("JULES_SETUP_STATE", "")
	si := &SignIn{Auth: a, Profiles: bundleProfiles{b}, Poll: time.Millisecond}
	d := &Driver{SignIn: si,
		Check: &CheckStage{Steps: steps, Bundle: si.Bundle, Dir: func() (string, error) { return dir, nil }},
		Consent: &ConsentStage{Steps: steps, Bundle: si.Bundle, Dir: func() (string, error) { return dir, nil },
			State: func() (string, error) { return state, nil }, Catalog: "cafe01", Installer: "dev+none",
			ProgramInstalled: func() bool { return true }},
		Next: Unbuilt{}}
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	c := gui.NewController(cat, gui.NewState(i18n.Sie, ""), d, gui.Options{})
	t.Cleanup(c.Finish)
	c.Start()
	if err := c.Act(gui.ActLos, ""); err != nil {
		t.Fatal(err)
	}
	weiter(t, c, gui.PageAnmelden)
	weiter(t, c, gui.PagePruefen)
	select {
	case <-steps.started:
	case <-time.After(10 * time.Second):
		t.Fatal("page 4's -WhatIf pass never started")
	}
	if err := c.Act(gui.ActAbbrechen, ""); err != nil {
		t.Fatal(err)
	}
	waitView(t, c, "the page stopped", func(vm gui.ViewModel) bool { _, ok := action(vm, gui.ActSchliessen); return ok })
	close(steps.release)
	// The pass's step returns now; give its end every chance to reach the page.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		vm, _ := c.View()
		if ja, ok := action(vm, gui.ActEinverstanden); ok && !ja.Disabled {
			err := c.Act(gui.ActEinverstanden, "")
			_, serr := os.Stat(state)
			t.Fatalf("after «Abbrechen» the -WhatIf pass's end re-opened page 4: «Einverstanden» enabled; her click: err %v, consented %v, record written %v",
				err, c.Consented(), serr == nil)
		}
		time.Sleep(10 * time.Millisecond)
	}
	vm, _ := c.View()
	if _, ok := action(vm, gui.ActSchliessen); !ok || c.Consented() {
		t.Errorf("after the pass ended: «Schliessen» offered %v, consented %v; want the stopped page, no consent", ok, c.Consented())
	}
	if _, err := os.Stat(state); err == nil {
		t.Error("a state record was written after «Abbrechen»")
	}
	// The pass was ended: step 20 never ran after «Abbrechen».
	steps.mu.Lock()
	defer steps.mu.Unlock()
	for _, call := range steps.calls {
		if call.script == "20-Install-Toolchain.ps1" {
			t.Error("step 20 ran after «Abbrechen» ended the pass")
		}
	}
}

// An ended run of page 4 changes nothing: not a row, the page's state or its phase, however late its effects come;
// and its answer to the controller is that it was ended.
func TestPageRunEndedChangesNothing(t *testing.T) {
	c := &ConsentStage{}
	u := newLineUpdater()
	r := c.start(ctx(t), u)
	r.Phase(gui.PhaseRunning)
	c.cancel()
	r.Line(js("10", "plan", "langpfade", "engine.10.lange_pfade_admin", nil))
	r.Update(func(st *gui.State) { st.NeedAdmin = true })
	r.Phase(gui.PhaseDone)
	if u.last() != gui.PhaseRunning || len(u.lines) != 0 || u.st.NeedAdmin {
		t.Errorf("after its end: phase %v, lines %d, admin %v; want running, none, false", u.last(), len(u.lines), u.st.NeedAdmin)
	}
	if err := r.end(nil); err != context.Canceled {
		t.Errorf("an ended run answers %v; want context.Canceled", err)
	}
	// The next run is current; the one before it is ended by it.
	r2 := c.start(ctx(t), u)
	r.Phase(gui.PhaseFailed)
	r2.Phase(gui.PhaseDone)
	if u.last() != gui.PhaseDone {
		t.Errorf("phase %v; want the current run's done", u.last())
	}
}
