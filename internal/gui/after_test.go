package gui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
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
// «Bericht an Jules senden» only with a sender; the undo list is a dialog with her two choices. What an undo leaves,
// her key's item in 1Password by its name, stands in the dialog before she agrees and on the page after it (#21
// review, finding 8).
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
		t.Fatalf("undo list dialog %+v", vm.Dialog)
	}
	s.Fertig.KeyItem = "Eintrag-7"
	stays, err := cat.For(i18n.Du).T("rueckgaengig.bleibt", map[string]string{"eintrag": s.Fertig.KeyItem})
	if err != nil {
		t.Fatal(err)
	}
	program, err := cat.For(i18n.Du).T("rueckgaengig.bleibt_programm", nil) // only when there is a copy of the program
	if err != nil {
		t.Fatal(err)
	}
	for undo, want := range map[string][2]bool{"": {false, false}, "liste": {true, false}, "laeuft": {false, false}, "fertig": {false, true}} {
		for _, copied := range []bool{false, true} {
			s.Undo, s.Fertig.ProgramCopy = undo, copied
			if vm, err = SceneView(cat, s, PageFertig); err != nil {
				t.Fatal(err)
			}
			dialog, page := "", blockText(vm)
			if vm.Dialog != nil {
				dialog = blockText(ViewModel{Blocks: vm.Dialog.Blocks})
			}
			if got := [2]bool{strings.Contains(dialog, stays), strings.Contains(page, stays)}; got != want {
				t.Errorf("undo %q: what stays is in the dialog and on the page %v; want %v", undo, got, want)
			}
			if got := [2]bool{strings.Contains(dialog, program), strings.Contains(page, program)}; got != [2]bool{want[0] && copied, want[1] && copied} {
				t.Errorf("undo %q, a copy of the program %v: named in the dialog and on the page %v", undo, copied, got)
			}
		}
	}
}

// Page 9 offers «Fernwartung entfernen» only while something of support may be set up; the undo list says when it
// asks for an administrator.
func TestFernwartungStatesAndRemoval(t *testing.T) {
	cat := catalog(t)
	for step, removable := range map[string]bool{
		"nicht_gebaut": false, "nicht_gewaehlt": false, "admin": false, "spaeter": false, "entfernen": false,
		"entfernt": false, "abgelehnt": false, "eingerichtet": true, "fehlgeschlagen": true,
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
	// Removed: the page names the rest Windows deletes at its next start only when there is one.
	rest, _ := cat.For(i18n.Du).T("gate.fenster.entfernt_neustart", nil)
	for _, on := range []bool{false, true} {
		s := richState(t, i18n.Du)
		s.Consent.Given = true
		s.Support.Step, s.Support.AtBoot = "entfernt", on
		vm, err := SceneView(cat, s, PageFernwartung)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(blockText(vm), rest); got != on {
			t.Errorf("removed with a rest %v: the page names it %v", on, got)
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

// Page 10 says only what is true: «Alles ist eingerichtet» when nothing waits, the Start-menu entry «Jules Fernwartung»
// only when it is there, and after «Rückgängig machen» that it is reverted, in place of how to start what is gone.
func TestFertigSaysWhatIsTrue(t *testing.T) {
	cat := catalog(t)
	keys := map[string]i18n.Key{"all": "fertig.text", "open": "fertig.text_offen", "entry": "fertig.hilfe", "help": "fertig.hilfe_ohne_fernwartung",
		"start": "fertig.starten", "undone": "rueckgaengig.fertig", "keep": "fertig.installer_behalten"}
	for _, c := range []struct {
		name string
		set  func(s *State)
		want []string
	}{
		{"everything is set up", func(s *State) { s.Support.Step = "eingerichtet" }, []string{"all", "entry", "keep", "start"}},
		{"a resumed run on page 10", func(*State) {}, []string{"all", "entry", "keep", "start"}},
		{"support not chosen", func(s *State) { s.Consent.Support, s.Support.Step = SupportNone, "nicht_gewaehlt" }, []string{"all", "help", "keep", "start"}},
		{"support removed on page 9", func(s *State) { s.Support.Step = "entfernt" }, []string{"all", "help", "keep", "start"}},
		{"support refused", func(s *State) { s.Support.Step = "abgelehnt" }, []string{"help", "keep", "open", "start"}},
		{"support not in this build", func(s *State) { s.Support.Step = "nicht_gebaut" }, []string{"help", "keep", "open", "start"}},
		{"the prompt cancelled", func(s *State) { s.Programmes.AdminCancelled, s.Support.Step = true, "spaeter" }, []string{"help", "keep", "open", "start"}},
		{"programs wait for an administrator", func(s *State) { s.Programmes.Part, s.Support.Step = "ohne_admin", "eingerichtet" }, []string{"entry", "keep", "open", "start"}},
		{"the undo's list", func(s *State) { s.Undo, s.Support.Step = "liste", "eingerichtet" }, []string{"all", "entry", "keep", "start"}},
		{"the undo runs", func(s *State) { s.Undo, s.Support.Step = "laeuft", "eingerichtet" }, []string{"help", "keep"}},
		{"undone in part", func(s *State) { s.Undo, s.Support.Step = "teilweise", "eingerichtet" }, []string{"help", "keep"}},
		{"undone", func(s *State) { s.Undo, s.Support.Step = "fertig", "eingerichtet" }, []string{"help", "undone"}},
	} {
		s := richState(t, i18n.Du)
		s.Consent.Given, s.Consent.Support, s.Fertig.Shortcut = true, SupportOnRequest, "Beispiel"
		s.Programmes = Programmes{Part: "done"}
		c.set(s)
		vm, err := SceneView(cat, s, PageFertig)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for name, k := range keys {
			vars := map[string]string{}
			if k == "fertig.starten" {
				vars["verknuepfung"] = s.Fertig.Shortcut
			}
			text, err := cat.For(i18n.Du).T(k, vars)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(blockText(vm), text) {
				got = append(got, name)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: page 10 says %v, want %v", c.name, got, c.want)
		}
		if hasAction(vm, ActRueckgaengig) != (s.Undo != "fertig") {
			t.Errorf("%s: «Rückgängig machen» offered %v", c.name, hasAction(vm, ActRueckgaengig))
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
	earlier := func(p PageID) *Earlier {
		return &Earlier{Page: p, Support: SupportStanding, Profile: &profile.Profile{Client: "beispiel", Name: "Anna", Address: i18n.Du,
			Support: profile.Support{Offer: true, Modes: []string{SupportOnRequest, SupportStanding}}}}
	}
	for _, tc := range []struct {
		name    string
		earlier *Earlier
		resume  bool
		want    PageID
	}{
		{"--resume", earlier(PageProfil), true, PageProfil},
		{"--resume with nothing to go on with", nil, true, PageWillkommen},
		{"--resume to a page before the consent", earlier(PagePruefen), true, PageWillkommen},
		{"a plain start offers it", earlier(PageProfil), false, PageWillkommen},
		{"a plain start", nil, false, PageWillkommen},
	} {
		st := NewState(i18n.Sie, "")
		st.Earlier = tc.earlier
		d := &startDriver{entered: make(chan PageID, 1)}
		// Through the host the program opens: that is where --resume can get lost on the way to the controller.
		h, c, err := installerHost(RunConfig{Catalog: catalog(t), State: st, Driver: d, Resume: tc.resume})
		if err != nil {
			t.Fatal(err)
		}
		h.Start()
		if got := <-d.entered; got != tc.want || c.Current() != tc.want || st.Consent.Given != (tc.want == PageProfil) {
			t.Errorf("%s: entered %s, current %s, consent %v; want %s", tc.name, got, c.Current(), st.Consent.Given, tc.want)
		}
		c.Finish()
	}
}

// Page 1 with an earlier run: «Weitermachen» goes on where it stopped, with the consent and the support choice she gave;
// «Von vorne beginnen» goes to page 2 and asks for her consent again. A finished run leads to page 10.
func TestWelcomeOffersAnEarlierRun(t *testing.T) {
	begin := func(page PageID) (*Controller, *State, *startDriver) {
		st := NewState(i18n.Du, "Anna")
		st.Earlier = &Earlier{Page: page, Support: SupportNone, Profile: &profile.Profile{Client: "beispiel", Name: "Anna", Address: i18n.Du}}
		d := &startDriver{entered: make(chan PageID, 4)}
		c := NewController(catalog(t), st, d, Options{})
		c.Start()
		<-d.entered
		return c, st, d
	}
	texts := func(c *Controller) (string, []string) {
		vm, err := c.View()
		if err != nil {
			t.Fatal(err)
		}
		var words strings.Builder
		for _, b := range vm.Blocks {
			for _, s := range b.Spans {
				words.WriteString(s.Text)
			}
		}
		var ids []string
		for _, a := range vm.Actions {
			ids = append(ids, a.ID+"="+a.Label)
		}
		return words.String(), ids
	}

	c, st, d := begin(PageProfil)
	if words, ids := texts(c); !strings.Contains(words, "noch nicht fertig") || !slices.Equal(ids, []string{"los=Von vorne beginnen", "weitermachen=Weitermachen"}) {
		t.Errorf("page 1 says %q with %v", words, ids)
	}
	if err := c.Act(ActWeitermachen, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageProfil || c.Current() != PageProfil || !st.Consent.Given || st.Consent.Support != SupportNone {
		t.Errorf("«Weitermachen»: page %s, consent %+v", got, st.Consent)
	}
	c.Finish()

	c, st, d = begin(PageProfil)
	if err := c.Act(ActLos, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageAnmelden || st.Consent.Given || st.Earlier != nil {
		t.Errorf("«Von vorne beginnen»: page %s, consent %v", got, st.Consent.Given)
	}
	if err := c.Act(ActWeitermachen, ""); !errors.Is(err, ErrNotYet) {
		t.Errorf("«Weitermachen» on page 2: %v", err)
	}
	c.Finish()

	c, _, d = begin(PageFertig)
	if words, ids := texts(c); !strings.Contains(words, "schon eingerichtet") || !slices.Contains(ids, "weitermachen=Zur letzten Seite") {
		t.Errorf("a finished run: page 1 says %q with %v", words, ids)
	}
	if err := c.Act(ActWeitermachen, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageFertig {
		t.Errorf("a finished run goes to %s", got)
	}
	c.Finish()
}

// Without an earlier run page 1 is as it was, and «Weitermachen» does nothing.
func TestWelcomeWithoutAnEarlierRun(t *testing.T) {
	c := NewController(catalog(t), NewState(i18n.Sie, ""), nil, Options{})
	if err := c.Act(ActWeitermachen, ""); !errors.Is(err, ErrNotYet) || c.Current() != PageWillkommen {
		t.Errorf("«Weitermachen»: %v, page %s", err, c.Current())
	}
}
