package gui

import (
	"errors"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// fakeModel is a Model that is not the installer: what the Start-menu window
// hands the Host.
type fakeModel struct {
	vm   ViewModel
	err  error
	acts []string
}

func (m *fakeModel) View() (ViewModel, error) { return m.vm, nil }
func (m *fakeModel) Act(id, value string) error {
	m.acts = append(m.acts, id+"="+value)
	return m.err
}

func TestHostDrawsOnlyWhileUp(t *testing.T) {
	h := &Host{Model: &fakeModel{}}
	h.Notify(ViewModel{Page: "a"}) // before the window: nothing, no panic
	h.Quit()

	var drawn []PageID
	quits := 0
	h.up(func(vm ViewModel) { drawn = append(drawn, vm.Page) }, func() { quits++ })
	h.Notify(ViewModel{Page: "b"})
	h.Quit()
	if len(drawn) != 1 || drawn[0] != "b" || quits != 1 {
		t.Fatalf("while up: drawn %v, quits %d; want [b], 1", drawn, quits)
	}

	h.up(nil, nil) // the window has shut down
	h.Notify(ViewModel{Page: "c"})
	h.Quit()
	if len(drawn) != 1 || quits != 1 {
		t.Fatalf("after shutdown: drawn %v, quits %d; want nothing more", drawn, quits)
	}
}

func TestAppPassesClicksToAnyModel(t *testing.T) {
	m := &fakeModel{vm: ViewModel{Page: "fernwartung", Rail: []Rail{}}}
	a := &App{h: &Host{Model: m}}
	vm, err := a.View()
	if err != nil || vm.Page != "fernwartung" {
		t.Fatalf("View = %v, %v; want the model's page", vm.Page, err)
	}

	m.err = ErrNotYet
	if err := a.Act("sperren", ""); err != nil {
		t.Errorf("an action not open yet: Act = %v, want nil (ignored)", err)
	}
	other := errors.New("the gate said no")
	m.err = other
	if err := a.Act("modus", "staendig"); !errors.Is(err, other) {
		t.Errorf("Act = %v, want the model's error", err)
	}
	if len(m.acts) != 2 || m.acts[1] != "modus=staendig" {
		t.Errorf("the model got %v; want both clicks with their values", m.acts)
	}
}

func TestHostSize(t *testing.T) {
	w, h, mw, mh := (&Host{}).size()
	if w != defaultWidth || h != defaultHeight || mw != defaultMinWidth || mh != defaultMinHeight {
		t.Errorf("unset size = %d×%d min %d×%d; want the installer's", w, h, mw, mh)
	}
	w, h, mw, mh = (&Host{Width: 600, Height: 500}).size()
	if w != 600 || h != 500 || mw != 516 || mh != 430 {
		t.Errorf("600×500 = %d×%d min %d×%d; want min at 86 %%", w, h, mw, mh)
	}
}

func TestInstallerHostWiring(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Sie)
	h, ctl, err := installerHost(RunConfig{Catalog: cat, State: s})
	if err != nil {
		t.Fatal(err)
	}
	title, err := cat.For(i18n.Sie).T("fenster.titel", nil)
	if err != nil {
		t.Fatal(err)
	}
	if h.Title != title || h.InstanceID != singleInstanceID || h.DataDir != "" {
		t.Errorf("host = %q %q %q; want the catalog's title, the installer's instance, the default data folder", h.Title, h.InstanceID, h.DataDir)
	}
	if h.Text != cat.For(i18n.Sie) {
		t.Errorf("the host's texts are %+v, want the catalog in her form of address", h.Text)
	}
	if h.Model != Model(ctl) || h.Start == nil || h.BeforeClose == nil {
		t.Fatal("the controller is not the host's model, start and close")
	}

	// The controller draws through the host once the window is up.
	var drawn []PageID
	h.up(func(vm ViewModel) { drawn = append(drawn, vm.Page) }, func() {})
	h.Start()
	if len(drawn) == 0 || drawn[len(drawn)-1] != Pages[0] {
		t.Fatalf("after Start the host drew %v; want page 1 (%s)", drawn, Pages[0])
	}
	if h.BeforeClose() { // nothing running: she may close
		t.Error("close held with nothing running")
	}
}
