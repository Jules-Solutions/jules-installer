package guidemo

import (
	"context"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Every scene builds in both forms of address: the screenshots cover every page.
func TestScenesBuild(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range i18n.Addresses {
		for _, p := range gui.Pages {
			if _, err := gui.SceneView(cat, Scene(p, a), p); err != nil {
				t.Errorf("%s/%s: %v", a, p, err)
			}
		}
	}
}

// A replayed run reaches page 10, and every replayed engine line resolves
// from the catalog (no row falls back to its id).
func TestReplayReachesTheEnd(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	st := gui.NewState(i18n.Du, "Anna")
	c := gui.NewController(cat, st, &Driver{Addr: i18n.Du, Pause: time.Millisecond}, gui.Options{})
	c.Start()
	if err := c.Act(gui.ActLos, ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for c.Current() != gui.PageFertig {
		if time.Now().After(deadline) {
			t.Fatalf("stuck on %s", c.Current())
		}
		vm, err := c.View()
		if err != nil {
			t.Fatal(err)
		}
		next := gui.ActWeiter
		if vm.Page == gui.PageEinverstanden {
			next = gui.ActEinverstanden
		}
		_ = c.Act(next, "") // not open yet while the stage runs; try again
		time.Sleep(2 * time.Millisecond)
	}
	for _, p := range []gui.PageID{gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil} {
		pr := st.Progress[p]
		if pr == nil || pr.Len() == 0 {
			t.Errorf("%s: no engine rows", p)
			continue
		}
		if _, unknown := pr.Rows(cat.For(i18n.Du)); len(unknown) > 0 {
			t.Errorf("%s: engine keys not in the catalog: %v", p, unknown)
		}
	}
	_ = context.Background()
}
