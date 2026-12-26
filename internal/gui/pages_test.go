package gui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
)

func catalog(t *testing.T) *i18n.Catalog {
	t.Helper()
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const exampleProfile = `{"v":1,"client":"anna","name":"Anna","address":"du",
 "vault":{"mode":"clone","repo":"Jules-Solutions/Beispiel.Life","dir":"%USERPROFILE%\\Beispiel.Life","size_hint":"4 GB"},
 "extras":["obsidian","index"],"support":{"offer":true,"modes":["auf-anfrage","staendig"],"tailnet":"tail000000"}}`

func richState(t *testing.T, addr i18n.Address) *State {
	t.Helper()
	p, err := profile.Parse([]byte(exampleProfile))
	if err != nil {
		t.Fatal(err)
	}
	p.Address = addr
	s := NewState(addr, "")
	s.ApplyProfile(p)
	s.Check = []CheckRow{
		{Label: T("pruefen.zeile.admin"), Value: T("pruefen.admin_nein"), Tone: ToneNote},
		{Label: T("pruefen.zeile.speicher"), Value: Text{Key: "pruefen.speicher_ok", Vars: map[string]string{"frei": "200 GB"}}, Tone: ToneOK},
	}
	s.PlanIDs = []string{"git", "uv", "node"}
	s.NeedAdmin = true
	s.VaultAlias = `C:\Users\anna\Beispiel_Alt`
	s.Remote = []Text{{Key: "einverstanden.fernwartung.zugang_programm", Vars: map[string]string{"name": "AnyDesk"}}}
	s.Servers = []Server{{Name: "JS-MCP", Checked: true, Connected: true}, {Name: "jules-local", Checked: true}}
	s.Programmes.AdminCancelled = true
	s.Programmes.Missing = []string{"tailscale", "openssh"}
	s.Fertig = FertigInfo{Folder: `C:\Users\Anna\Beispiel.Life`, Shortcut: "Beispiel.Life", LogPath: `C:\log.txt`}
	pr := &Progress{}
	ev, _, err := ParseLine(`##JS {"v":1,"step":"20","kind":"change","id":"git","text_key":"engine.20.installiert"}`)
	if err != nil {
		t.Fatal(err)
	}
	pr.Apply(ev)
	s.Progress[PageProgramme] = pr
	return s
}

// Every page builds in both forms of address, in each sub-state the pages
// know, and every text on it resolves from the catalog.
func TestEveryPageBuildsInBothVariants(t *testing.T) {
	cat := catalog(t)
	subStates := map[PageID][]func(s *State){
		PageAnmelden: {
			func(s *State) { s.SignIn.Step = "" },
			func(s *State) {
				s.SignIn.Step = "code"
				s.SignIn.URL = "https://auth.jules.solutions/device"
				s.SignIn.Code = "ABCD-1234"
			},
			func(s *State) { s.SignIn.Step = "paste" },
			func(s *State) { s.SignIn.Step = "profile" },
			func(s *State) { s.SignIn.Step = "done" },
			func(s *State) { s.SignIn.Error = "anmelden.zu_viele"; s.SignIn.RetryAfter = "30" },
			func(s *State) { s.SignIn.Error = "anmelden.nicht_freigegeben" },
			func(s *State) { s.SignIn.Error = "anmelden.freigabe_warten" },
			func(s *State) { s.SignIn.Step = "profil_warten" },
		},
		PageEinverstanden: {
			func(s *State) { s.Consent.Support = SupportOnRequest },
			func(s *State) { s.Consent.Support = SupportStanding },
			func(s *State) { s.Consent.Support = SupportNone },
			func(s *State) { s.Phases[PageEinverstanden] = PhaseStopped },
		},
		PageProgramme: {
			func(s *State) { s.Programmes.Part = "1p"; s.Programmes.OnePassword = "installieren" },
			func(s *State) { s.Programmes.Part = "1p"; s.Programmes.OnePassword = "anleitung" },
			func(s *State) { s.Programmes.Part = "1p"; s.Programmes.OnePassword = "hello" },
			func(s *State) { s.Programmes.Part = "1p"; s.Programmes.OnePassword = "fertig" },
			func(s *State) { s.Programmes.Part = "user" },
			func(s *State) { s.Programmes.Part = "admin" },
			func(s *State) { s.Programmes.Part = "done" },
		},
		PageProfil: {
			func(s *State) { s.Profil.Step = "zwei_geraete"; s.Profil.OriginDate = "29.11.2026" },
			func(s *State) { s.Profil.Step = "github" },
			func(s *State) { s.Profil.Step = "klon" },
			func(s *State) { s.Profil.Step = "umgebung" },
			func(s *State) { s.Profil.Step = "einrichtung" },
			func(s *State) { s.Profil.Step = "fertig" },
		},
		PageFernwartung: {
			func(s *State) { s.Support.Step = "tailscale" },
			func(s *State) { s.Support.Step = "falsches_netz" },
			func(s *State) { s.Support.Step = "teilen"; s.Support.Tailnet = "tail000000" },
			func(s *State) { s.Support.Step = "test" },
			func(s *State) { s.Support.Step = "ok"; s.Support.Since = "21:42" },
		},
	}
	for _, addr := range i18n.Addresses {
		for _, page := range Pages {
			variants := subStates[page]
			if len(variants) == 0 {
				variants = []func(*State){func(*State) {}}
			}
			for i, set := range variants {
				s := richState(t, addr)
				set(s)
				vm, err := SceneView(cat, s, page)
				if err != nil {
					t.Errorf("%s/%s #%d: %v", addr, page, i, err)
					continue
				}
				if vm.Title == "" || vm.StepLabel == "" || len(vm.Blocks) == 0 {
					t.Errorf("%s/%s #%d: empty page: %+v", addr, page, i, vm)
				}
				for _, r := range vm.Rail {
					if r.Label == "" {
						t.Errorf("%s/%s: rail entry %s without a label", addr, page, r.Page)
					}
				}
			}
		}
	}
}

// The form of address reaches the page: du and Sie texts differ where the
// catalog differs.
func TestPagesFollowTheAddress(t *testing.T) {
	cat := catalog(t)
	du, err := SceneView(cat, richState(t, i18n.Du), PageEinverstanden)
	if err != nil {
		t.Fatal(err)
	}
	sie, err := SceneView(cat, richState(t, i18n.Sie), PageEinverstanden)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flatten(du), "Dein Konto bei Jules Solutions") || strings.Contains(flatten(du), "Ihr Konto bei Jules Solutions") {
		t.Errorf("du page does not use du")
	}
	if !strings.Contains(flatten(sie), "Ihr Konto bei Jules Solutions") || strings.Contains(flatten(sie), "Dein Konto bei Jules Solutions") {
		t.Errorf("Sie page does not use Sie")
	}
}

// The consent page offers "ständig" only when her profile offers it.
func TestStandingOnlyWhenOffered(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	vm, err := SceneView(cat, s, PageEinverstanden)
	if err != nil {
		t.Fatal(err)
	}
	if !hasOption(vm, SupportStanding) {
		t.Errorf("profile offers ständig, the page does not show it")
	}
	s.Profile.Support.Modes = []string{profile.ModeOnRequest}
	vm, err = SceneView(cat, s, PageEinverstanden)
	if err != nil {
		t.Fatal(err)
	}
	if hasOption(vm, SupportStanding) {
		t.Errorf("profile does not offer ständig, the page shows it")
	}
}

func hasOption(vm ViewModel, id string) bool {
	for _, b := range vm.Blocks {
		for _, o := range b.Options {
			if o.ID == id {
				return true
			}
		}
	}
	return false
}

func flatten(vm ViewModel) string {
	var b strings.Builder
	b.WriteString(vm.Title)
	for _, bl := range vm.Blocks {
		for _, s := range bl.Spans {
			b.WriteString(s.Text)
		}
		for _, it := range bl.Items {
			for _, s := range it {
				b.WriteString(s.Text)
			}
		}
	}
	return b.String()
}

// fakeDriver finishes every stage at once and records her consent.
type fakeDriver struct {
	mu        sync.Mutex
	entered   []PageID
	consented bool
}

func (d *fakeDriver) Enter(ctx context.Context, page PageID, u *Updater) error {
	d.mu.Lock()
	d.entered = append(d.entered, page)
	d.mu.Unlock()
	return nil
}

func (d *fakeDriver) Act(ctx context.Context, page PageID, action, value string, u *Updater) error {
	if action == ActEinverstanden {
		d.mu.Lock()
		d.consented = true
		d.mu.Unlock()
	}
	return nil
}

func waitPhase(t *testing.T, c *Controller, page PageID, want Phase) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := c.st.Phases[page]
		c.mu.Unlock()
		if got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("page %s never reached phase %q", page, want)
}

// The deny side of the consent gate: nothing after page 4 is reachable before
// her consent, by "Weiter" or by any jump.
func TestNoPageAfterConsentBeforeConsent(t *testing.T) {
	cat := catalog(t)
	d := &fakeDriver{}
	s := richState(t, i18n.Du)
	c := NewController(cat, s, d, Options{})
	c.Start()
	if err := c.Act(ActLos, ""); err != nil {
		t.Fatal(err)
	}
	for _, p := range []PageID{PageAnmelden, PagePruefen, PageEinverstanden} {
		waitPhase(t, c, p, PhaseDone)
		if c.Current() != p {
			t.Fatalf("at %s, want %s", c.Current(), p)
		}
		if p != PageEinverstanden {
			if err := c.Act(ActWeiter, ""); err != nil {
				t.Fatalf("weiter on %s: %v", p, err)
			}
		}
	}
	// On the consent page "Weiter" is not the way on, and a direct jump is refused.
	if err := c.Act(ActWeiter, ""); err == nil && c.Current() != PageEinverstanden {
		t.Fatalf("Weiter left the consent page without consent: now %s", c.Current())
	}
	if err := c.goTo(indexOf(PageProgramme)); !errors.Is(err, ErrNotYet) {
		t.Fatalf("jump past the consent page: err = %v, want ErrNotYet", err)
	}
	if c.Current() != PageEinverstanden {
		t.Fatalf("now at %s", c.Current())
	}
	d.mu.Lock()
	for _, p := range d.entered {
		if indexOf(p) > consentIndex {
			t.Errorf("stage %s ran before consent", p)
		}
	}
	d.mu.Unlock()
	// The permit side: her consent opens page 5, and the driver recorded it first.
	if err := c.Act(ActEinverstanden, ""); err != nil {
		t.Fatal(err)
	}
	if c.Current() != PageProgramme {
		t.Fatalf("after consent at %s, want %s", c.Current(), PageProgramme)
	}
	d.mu.Lock()
	if !d.consented {
		t.Error("consent page passed without the driver recording her consent")
	}
	d.mu.Unlock()
}

// "Weiter" waits for the page's stage; "Zurück" exists only before consent.
func TestWeiterWaitsAndBackStopsAtConsent(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	c := NewController(cat, s, nil, Options{}) // no driver: stages never finish
	c.Start()
	if err := c.Act(ActLos, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Act(ActWeiter, ""); !errors.Is(err, ErrNotYet) {
		t.Fatalf("Weiter before the stage is done: err = %v", err)
	}
	vm, _ := c.View()
	if a := find(vm.Actions, ActWeiter); a == nil || !a.Disabled {
		t.Errorf("Weiter should be shown disabled: %+v", vm.Actions)
	}
	if err := c.Act(ActZurueck, ""); err != nil {
		t.Fatalf("Zurück on page 2: %v", err)
	}
	if c.Current() != PageWillkommen {
		t.Fatalf("Zurück went to %s", c.Current())
	}
	// After her consent, no page offers Zurück.
	s.Consent.Given = true
	c.mu.Lock()
	c.cur = indexOf(PageProgramme)
	c.mu.Unlock()
	vm, _ = c.View()
	if find(vm.Actions, ActZurueck) != nil {
		t.Error("Zurück offered after consent")
	}
	if err := c.Act(ActZurueck, ""); !errors.Is(err, ErrNotYet) {
		t.Errorf("Zurück after consent: err = %v", err)
	}
}

func find(as []Action, id string) *Action {
	for i := range as {
		if as[i].ID == id {
			return &as[i]
		}
	}
	return nil
}

// Page 9 belongs to her run if she chose support, or if it is there from an earlier run.
func TestSupportPageOnlyWhenChosen(t *testing.T) {
	cat := catalog(t)
	for _, tc := range []struct {
		choice string
		there  bool
		steps  int
		next   PageID
	}{
		{SupportOnRequest, false, 10, PageFernwartung},
		{SupportNone, false, 9, PageFertig},
		{SupportNone, true, 10, PageFernwartung},
	} {
		s := richState(t, i18n.Du)
		s.Consent.Support, s.SupportThere, s.Support = tc.choice, tc.there, SupportStage{}
		s.Consent.Given = true
		c := NewController(cat, s, nil, Options{})
		c.cur = indexOf(PageClaude)
		vm, err := c.View()
		if err != nil {
			t.Fatal(err)
		}
		if vm.Steps != tc.steps {
			t.Errorf("%s: %d steps, want %d", tc.choice, vm.Steps, tc.steps)
		}
		s.Phases[PageClaude] = PhaseDone
		if err := c.Act(ActWeiter, ""); err != nil {
			t.Fatal(err)
		}
		if c.Current() != tc.next {
			t.Errorf("%s: after Claude at %s, want %s", tc.choice, c.Current(), tc.next)
		}
		if !tc.there {
			continue
		}
		// She removes it there: the page stays in her run, and the count of the steps holds, here and on page 10.
		s.Support.Step, s.SupportThere, s.Phases[PageFernwartung] = "entfernt", false, PhaseDone
		if vm, err = c.View(); err != nil || vm.Step != 9 || vm.Steps != 10 {
			t.Errorf("removed: step %d of %d, %v", vm.Step, vm.Steps, err)
		}
		if err := c.Act(ActWeiter, ""); err != nil {
			t.Fatal(err)
		}
		if vm, err = c.View(); err != nil || c.Current() != PageFertig || vm.Step != 10 || vm.Steps != 10 {
			t.Errorf("after it: %s, step %d of %d, %v", c.Current(), vm.Step, vm.Steps, err)
		}
	}
	// An earlier run that is taken up brings with it what is on her PC.
	s := richState(t, i18n.Du)
	s.Consent = Consent{Support: SupportOnRequest, Optional: map[string]bool{}}
	s.Earlier = &Earlier{Page: PageClaude, Support: SupportNone, SupportThere: true, Profile: s.Profile}
	c := NewController(cat, s, nil, Options{Resume: true})
	c.Start()
	if vm, err := c.View(); err != nil || c.Current() != PageClaude || vm.Steps != 10 {
		t.Errorf("an earlier run with support on her PC: %s of %d steps, %v", c.Current(), vm.Steps, err)
	}
}

// A support mode the profile does not offer cannot be chosen.
func TestChoiceRefusesUnofferedMode(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	s.Profile.Support.Modes = []string{profile.ModeOnRequest}
	c := NewController(cat, s, nil, Options{})
	c.cur = indexOf(PageEinverstanden)
	if err := c.Act(ActWahl, SupportStanding); err == nil {
		t.Error("ständig chosen although the profile does not offer it")
	}
	if err := c.Act(ActWahl, SupportNone); err != nil || s.Consent.Support != SupportNone {
		t.Errorf("nicht einrichten: err %v, support %q", err, s.Consent.Support)
	}
}

// Closing while a stage runs asks first; the second answer decides.
func TestCloseAsksWhileRunning(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	quit := false
	c := NewController(cat, s, nil, Options{Quit: func() { quit = true }})
	s.Phases[PagePruefen] = PhaseRunning
	c.cur = indexOf(PagePruefen)
	if !c.BeforeClose() {
		t.Fatal("close while running was not held")
	}
	vm, _ := c.View()
	if vm.Dialog == nil || len(vm.Dialog.Actions) != 2 {
		t.Fatalf("no close question: %+v", vm.Dialog)
	}
	if err := c.Act(ActSchliessenJa, ""); err != nil || !quit {
		t.Fatalf("schliessen_ja: err %v, quit %v", err, quit)
	}
}

func TestRich(t *testing.T) {
	got := Rich("**Der Zugang ist zu.** Er geht erst auf, wenn du **Jules hereinlassen** klickst.")
	want := []Span{{"Der Zugang ist zu.", true}, {" Er geht erst auf, wenn du ", false}, {"Jules hereinlassen", true}, {" klickst.", false}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("span %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWebviewDataDirInsideJulesSolutions(t *testing.T) {
	dir, err := WebviewDataDir()
	if err != nil {
		t.Skipf("no user cache dir here: %v", err)
	}
	norm := strings.ReplaceAll(dir, "\\", "/")
	if !strings.HasSuffix(norm, "/JulesSolutions/installer/webview") {
		t.Errorf("WebView2 data dir %q is outside JulesSolutions/installer", dir)
	}
}

// Page 2 offers the key paste beside the browser wait and after a refusal;
// the paste field leads back to the browser and has no second retry; once
// the browser wait has ended, the page no longer says it waits.
func TestAnmeldenOffersThePaste(t *testing.T) {
	cat := catalog(t)
	v := cat.For(i18n.Du)
	waits, err := v.T("anmelden.konto_warten", nil)
	if err != nil {
		t.Fatal(err)
	}
	reopen, err := v.T("anmelden.erneut_oeffnen", nil)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	build := func(set func(s *State)) (map[string]int, bool) {
		s := NewState(i18n.Du, "Anna")
		set(s)
		vm, err := SceneView(cat, s, PageAnmelden)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]int{}
		clear(labels)
		for _, a := range vm.Actions {
			ids[a.ID]++
			labels[a.ID] = a.Label
		}
		saysWaiting := false
		for _, b := range vm.Blocks {
			var text strings.Builder
			for _, sp := range b.Spans {
				text.WriteString(sp.Text)
			}
			if text.String() == waits {
				saysWaiting = true
			}
		}
		return ids, saysWaiting
	}
	ids, waiting := build(func(s *State) {})
	if ids[ActEinfuegen] != 1 || ids[ActBrowser] != 1 || !waiting {
		t.Errorf("browser wait: actions %v, says waiting %v", ids, waiting)
	}
	// contracts section 4: «Anmeldung erneut öffnen» reopens the same sign-in.
	if labels[ActBrowser] != reopen {
		t.Errorf("browser wait: the reopen button reads %q, want %q", labels[ActBrowser], reopen)
	}
	ids, waiting = build(func(s *State) { s.SignIn.Error = "anmelden.freigabe_warten" })
	if ids[ActEinfuegen] != 1 || ids[ActNochmals] != 1 || ids[ActBrowser] != 0 || waiting {
		t.Errorf("after a refusal: actions %v, says waiting %v", ids, waiting)
	}
	ids, _ = build(func(s *State) { s.SignIn.Step = "paste"; s.SignIn.Error = "anmelden.schluessel_fehler" })
	if ids[ActNochmals] != 1 || ids[ActEinfuegen] != 0 || labels[ActNochmals] != reopen {
		t.Errorf("paste field: actions %v (%q), want one way back to a fresh sign-in", ids, labels[ActNochmals])
	}
	ids, _ = build(func(s *State) { s.SignIn.Step = "done"; s.Phases[PageAnmelden] = PhaseDone })
	if ids[ActEinfuegen] != 0 || ids[ActNochmals] != 0 {
		t.Errorf("done: actions %v", ids)
	}
}
