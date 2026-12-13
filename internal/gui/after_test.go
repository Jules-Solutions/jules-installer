package gui

import (
	"context"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// The page states t26 adds build in both variants, every text from the catalog.
func TestAfterConsentStatesBuild(t *testing.T) {
	cat := catalog(t)
	plan := &Progress{}
	ev, _, err := ParseLine(`##JS {"v":1,"step":"45","kind":"plan","id":"jules-local","text_key":"engine.45.installieren","args":{"version":"0.2.0","bin":"x"}}`)
	if err != nil {
		t.Fatal(err)
	}
	plan.Apply(ev)
	for _, addr := range i18n.Addresses {
		for _, c := range []struct {
			page PageID
			set  func(s *State)
		}{
			{PageProgramme, func(s *State) { s.Programmes.Part = "ohne_admin"; s.Programmes.Missing = []string{"node", "tailscale"} }},
			{PageProgramme, func(s *State) { s.Programmes.Part = "ohne_admin"; s.Programmes.Missing = nil }},
			{PageProfil, func(s *State) { s.Profil.Step = "github"; s.Profil.Code = "ABCD-1234" }},
			{PageProfil, func(s *State) { s.Profil.Step = "fertig"; s.MCPConnected = true }},
			{PageJulesLocal, func(s *State) { s.Phases[PageJulesLocal] = PhaseDone; s.MCPConnected = true }},
			{PageFernwartung, func(s *State) { s.Support.Step = "nicht_gebaut" }},
			{PageProgramme, func(s *State) {
				s.Programmes.Part = "admin"
				s.Programmes.AdminCancelled = true
				s.Programmes.Missing = []string{"langpfade", "node", "fernwartung", "unbekannt"}
			}},
			{PageFernwartung, func(s *State) { s.Support.Step = "nicht_gewaehlt" }},
			{PageFernwartung, func(s *State) { s.Support.Step = "admin" }},
			{PageFernwartung, func(s *State) { s.Support.Step = "spaeter" }},
			{PageFernwartung, func(s *State) { s.Support.Step = "eingerichtet" }},
			{PageFernwartung, func(s *State) {
				s.Support.Step = "fehlgeschlagen"
				s.Phases[PageFernwartung] = PhaseFailed
				s.Notes[PageFernwartung] = T("fernwartung.fehlgeschlagen")
			}},
			{PageFernwartung, func(s *State) { s.Support.Step = "entfernen" }},
			{PageFernwartung, func(s *State) { s.Support.Step = "entfernt" }},
			{PageFertig, func(s *State) { s.Undo = "liste"; s.UndoAdmin = true; s.Progress[PageFertig] = plan }},
			{PageFertig, func(s *State) { s.Undo = "liste"; s.Progress[PageFertig] = plan }},
			{PageFertig, func(s *State) { s.Undo = "laeuft"; s.Progress[PageFertig] = plan }},
			{PageFertig, func(s *State) { s.Fertig.CanDelete = true; s.NoReport = true }},
		} {
			s := richState(t, addr)
			s.Consent.Given = true
			c.set(s)
			vm, err := SceneView(cat, s, c.page)
			if err != nil {
				t.Errorf("%s/%s: %v", addr, c.page, err)
				continue
			}
			if vm.Title == "" || len(vm.Blocks) == 0 {
				t.Errorf("%s/%s: empty page", addr, c.page)
			}
		}
	}
}

func blockText(vm ViewModel) string {
	var b strings.Builder
	for _, bl := range vm.Blocks {
		for _, sp := range bl.Spans {
			b.WriteString(sp.Text)
		}
		for _, it := range bl.Items {
			for _, sp := range it {
				b.WriteString(sp.Text)
			}
		}
		for _, r := range bl.Rows {
			b.WriteString(r.Label)
		}
	}
	return b.String()
}

// Page 10: the delete question only with CanDelete; without it the download stays and «Schliessen» ends the run;
// «Bericht an Jules senden» only with a sender; the undo list is a dialog with her two choices.
func TestFertigPage(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	s.Consent.Given = true
	vm, err := SceneView(cat, s, PageFertig)
	if err != nil {
		t.Fatal(err)
	}
	if hasAction(vm, ActLoeschenJa) || !hasAction(vm, ActSchliessen) || !hasAction(vm, ActBericht) {
		t.Errorf("no installed copy: actions %+v", vm.Actions)
	}
	behalten, _ := cat.For(i18n.Du).T("fertig.installer_behalten", nil)
	if !strings.Contains(blockText(vm), behalten) {
		t.Error("page 10 does not say the download stays")
	}
	s.Fertig.CanDelete, s.NoReport = true, true
	vm, err = SceneView(cat, s, PageFertig)
	if err != nil {
		t.Fatal(err)
	}
	if !hasAction(vm, ActLoeschenJa) || !hasAction(vm, ActLoeschenNein) || hasAction(vm, ActSchliessen) || hasAction(vm, ActBericht) {
		t.Errorf("installed copy, no sender: actions %+v", vm.Actions)
	}
	s.Undo = "liste"
	vm, err = SceneView(cat, s, PageFertig)
	if err != nil {
		t.Fatal(err)
	}
	if vm.Dialog == nil || len(vm.Dialog.Actions) != 2 || vm.Dialog.Actions[1].ID != ActRueckgaengigJa || vm.Dialog.Actions[0].ID != ActRueckgaengigNein {
		t.Errorf("undo list dialog %+v", vm.Dialog)
	}
}

// Page 9 offers «Fernwartung entfernen» only while something of support may be set up; the undo list says when it
// asks for an administrator.
func TestFernwartungStatesAndRemoval(t *testing.T) {
	cat := catalog(t)
	for step, removable := range map[string]bool{
		"nicht_gebaut": false, "nicht_gewaehlt": false, "admin": false, "spaeter": false, "entfernen": false,
		"entfernt": false, "eingerichtet": true, "fehlgeschlagen": true,
	} {
		s := richState(t, i18n.Du)
		s.Consent.Given = true
		s.Support.Step = step
		vm, err := SceneView(cat, s, PageFernwartung)
		if err != nil {
			t.Fatal(err)
		}
		if hasAction(vm, ActEntfernen) != removable {
			t.Errorf("%s: «Fernwartung entfernen» offered %v, want %v", step, !removable, removable)
		}
	}
	admin, _ := cat.For(i18n.Du).T("rueckgaengig.admin", nil)
	s := richState(t, i18n.Du)
	s.Consent.Given = true
	s.Undo = "liste"
	for _, on := range []bool{false, true} {
		s.UndoAdmin = on
		vm, err := SceneView(cat, s, PageFertig)
		if err != nil || vm.Dialog == nil {
			t.Fatal(err)
		}
		if got := strings.Contains(blockText(ViewModel{Blocks: vm.Dialog.Blocks}), admin); got != on {
			t.Errorf("undo list with a machine part %v: says it asks for an administrator %v", on, got)
		}
	}
}

// Page 6 says Claude is connected only once step 50 checked her key (on page 7), never on step 45 alone.
func TestJulesLocalConnectedNote(t *testing.T) {
	cat := catalog(t)
	verbunden, _ := cat.For(i18n.Du).T("jules_local.verbunden", nil)
	s := richState(t, i18n.Du)
	s.Consent.Given = true
	s.Phases[PageJulesLocal] = PhaseDone
	vm, err := SceneView(cat, s, PageJulesLocal)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(blockText(vm), verbunden) {
		t.Error("page 6 says connected after step 45 alone")
	}
	s.MCPConnected = true
	vm, err = SceneView(cat, s, PageJulesLocal)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(blockText(vm), verbunden) {
		t.Error("page 6 does not say connected after step 50's check")
	}
}

// startDriver records the page the controller entered first.
type startDriver struct{ entered chan PageID }

func (d *startDriver) Enter(_ context.Context, p PageID, _ *Updater) error {
	d.entered <- p
	return nil
}

func (d *startDriver) Act(context.Context, PageID, string, string, *Updater) error { return nil }

// A resumed run starts on its page once her consent is in the state; without it, never past page 1 (REQ-GI-003).
func TestControllerResumes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		consent bool
		resume  PageID
		want    PageID
	}{
		{"resumed", true, PageProfil, PageProfil},
		{"no consent", false, PageProfil, PageWillkommen},
		{"not after the consent", true, PagePruefen, PageWillkommen},
		{"fresh", true, "", PageWillkommen},
	} {
		st := NewState(i18n.Sie, "")
		st.Consent.Given = tc.consent
		d := &startDriver{entered: make(chan PageID, 1)}
		c := NewController(catalog(t), st, d, Options{Resume: tc.resume})
		c.Start()
		if got := <-d.entered; got != tc.want || c.Current() != tc.want {
			t.Errorf("%s: entered %s, current %s; want %s", tc.name, got, c.Current(), tc.want)
		}
		c.Finish()
	}
}
