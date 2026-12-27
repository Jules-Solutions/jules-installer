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
			{PageFernwartung, func(s *State) {
				s.Support.Step = "fehlgeschlagen"
				s.Phases[PageFernwartung] = PhaseFailed
				s.Notes[PageFernwartung] = T("fernwartung.fehlgeschlagen_leer")
			}},
			{PageFernwartung, func(s *State) { s.Support.Step = "abgewaehlt" }},
			{PageFernwartung, func(s *State) { s.Support.Step = "von_frueher" }},
			{PageProgramme, func(s *State) {
				s.Programmes = Programmes{Part: "admin", AdminFailed: true, Missing: []string{"langpfade", "node"}}
				s.Phases[PageProgramme] = PhaseFailed
				s.Notes[PageProgramme] = T("common.admin_belegt")
			}},
			{PageProgramme, func(s *State) {
				s.Phases[PageProgramme] = PhaseRunning
				s.Notes[PageProgramme] = T("common.admin_arbeitet")
			}},
			{PageFernwartung, func(s *State) {
				s.Support.Step = "wartet"
				s.Phases[PageFernwartung] = PhaseRunning
				s.Notes[PageFernwartung] = T("common.admin_arbeitet")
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
		"": false, "wartet": false, "nicht_gebaut": false, "nicht_gewaehlt": false, "admin": false, "spaeter": false, "entfernen": false,
		"entfernt": false, "abgelehnt": false, "eingerichtet": true, "fehlgeschlagen": true, "abgewaehlt": true, "von_frueher": true,
	} {
		s := richState(t, i18n.Du)
		s.Consent.Given = true
		s.Support.Step, s.SupportThere = step, true
		vm, err := SceneView(cat, s, PageFernwartung)
		if err != nil {
			t.Fatal(err)
		}
		if hasAction(vm, ActEntfernen) != removable {
			t.Errorf("%s: «Fernwartung entfernen» offered %v, want %v", step, !removable, removable)
		}
	}
	// A setup that failed and left nothing has nothing to remove; and whether it left something or not, she can try again
	// or go on. Once she has gone on, only «Weiter» is left.
	for _, there := range []bool{true, false} {
		s := richState(t, i18n.Du)
		s.Consent.Given = true
		s.Support.Step, s.SupportThere, s.Phases[PageFernwartung] = "fehlgeschlagen", there, PhaseFailed
		vm, err := SceneView(cat, s, PageFernwartung)
		if err != nil {
			t.Fatal(err)
		}
		if hasAction(vm, ActEntfernen) != there || !hasAction(vm, ActNochmals) || !hasAction(vm, ActSpaeter) || canGoOn(vm) {
			t.Errorf("failed, a part left %v: %+v", there, vm.Actions)
		}
		s.Phases[PageFernwartung] = PhaseDone
		if vm, err = SceneView(cat, s, PageFernwartung); err != nil || hasAction(vm, ActSpaeter) || hasAction(vm, ActNochmals) || !canGoOn(vm) {
			t.Errorf("failed, later, a part left %v: %v, %+v", there, err, vm.Actions)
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

// canGoOn: «Weiter» is there and can be clicked.
func canGoOn(vm ViewModel) bool {
	return slices.ContainsFunc(vm.Actions, func(a Action) bool { return a.ID == ActWeiter && !a.Disabled })
}

// Page 5 after an administrator's part that did not finish: the page names what is missing, and beside «Nochmals
// versuchen» is a way on. Once she has taken it, only «Weiter» is left.
func TestAdminPartFailedHasAWayOn(t *testing.T) {
	cat := catalog(t)
	for _, c := range []struct {
		missing []string
		want    string
	}{
		{[]string{"node", "langpfade"}, "Es fehlt noch: Node.js, Lange Dateipfade."},
		{nil, "Es fehlt noch: die Einstellungen für den ganzen Laptop."},
	} {
		s := richState(t, i18n.Du)
		s.Consent.Given = true
		s.Programmes, s.Phases[PageProgramme] = Programmes{Part: "admin", AdminFailed: true, Missing: c.missing}, PhaseFailed
		s.Notes[PageProgramme] = T("programme.admin_fehler")
		vm, err := SceneView(cat, s, PageProgramme)
		if err != nil {
			t.Fatal(err)
		}
		// First what happened, once, then what is missing; and nothing any more of a prompt that waits for her «Ja».
		text, failed := blockText(vm), "Der Teil mit Administrator ist nicht fertig geworden."
		if i := strings.Index(text, failed); i < 0 || i > strings.Index(text, c.want) || strings.Count(text, failed) != 1 || strings.Contains(text, "Jetzt fragt Windows") {
			t.Errorf("failed, %v missing: %q", c.missing, text)
		}
		if !strings.Contains(blockText(vm), c.want) || !hasAction(vm, ActNochmals) || !hasAction(vm, ActSpaeter) || canGoOn(vm) {
			t.Errorf("failed, %v missing: %q, %+v", c.missing, blockText(vm), vm.Actions)
		}
		s.Programmes.AdminFailed, s.Programmes.AdminCancelled, s.Phases[PageProgramme] = false, true, PhaseDone
		delete(s.Notes, PageProgramme)
		if vm, err = SceneView(cat, s, PageProgramme); err != nil || hasAction(vm, ActSpaeter) || hasAction(vm, ActNochmals) || !canGoOn(vm) {
			t.Errorf("later, %v missing: %v, %+v", c.missing, err, vm.Actions)
		}
	}
	// While the page still waits for her answer to the prompt she cancelled, «Später» is the way on, as before.
	s := richState(t, i18n.Du)
	s.Consent.Given = true
	s.Programmes, s.Phases[PageProgramme] = Programmes{Part: "admin", AdminCancelled: true, Missing: []string{"node"}}, PhaseWaiting
	if vm, err := SceneView(cat, s, PageProgramme); err != nil || !hasAction(vm, ActSpaeter) || canGoOn(vm) {
		t.Errorf("cancelled: %v, %+v", err, vm.Actions)
	}
}

// What an undo has left is named as its list named it, each name once; a step without a name by its number, the machine
// part without its record as what it is.
func TestUndoNamesWhatIsLeft(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	s.Consent.Given = true
	s.Undo, s.UndoOpen = "teilweise", true
	s.UndoFailed = []UndoPart{{Step: "support-entfernen", Row: "fernwartung"}, {Step: "20", Row: "node"},
		{Step: "20", Row: "node"}, {Step: "60"}, {}}
	vm, err := SceneView(cat, s, PageFertig)
	if err != nil {
		t.Fatal(err)
	}
	want := "Geblieben ist: Fernwartung, Node.js, Schritt 60, die Einstellungen für den ganzen Laptop."
	if !strings.Contains(blockText(vm), want) {
		t.Errorf("page 10 says %q, want %q", blockText(vm), want)
	}
}

// When the next undo takes the rest, page 10 says how to get there, Claude Code closed first, and its button is the page's
// first. Otherwise Jules is the way.
func TestUndoSaysHowItGoesOn(t *testing.T) {
	cat := catalog(t)
	for _, again := range []bool{true, false} {
		s := richState(t, i18n.Sie)
		s.Consent.Given = true
		s.Undo, s.UndoOpen, s.UndoAgain = "teilweise", true, again
		s.UndoFailed = []UndoPart{{Step: "45", Row: "jules-local"}, {Step: "20", Row: "uv"}}
		vm, err := SceneView(cat, s, PageFertig)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(vm.Actions, func(a Action) bool { return a.ID == ActRueckgaengig })
		if i < 0 || vm.Actions[i].Disabled || vm.Actions[i].Primary != again {
			t.Fatalf("another try %v: the buttons %+v", again, vm.Actions)
		}
		text := blockText(vm)
		if !strings.Contains(text, "Geblieben ist: Lokale Werkzeuge von Jules Solutions, ") || strings.Contains(text, "Schliessen Sie Claude Code und klicken Sie nochmals") != again {
			t.Errorf("another try %v: page 10 says %q", again, text)
		}
		// The list can be long, so what she has to do stands before it.
		if again && strings.Index(text, "Schliessen Sie Claude Code") > strings.Index(text, "Geblieben ist: ") {
			t.Errorf("page 10 says what to do only after the list: %q", text)
		}
	}
}

// Page 10 says what is true: everything is set up only when no part waits for Jules or an administrator; the Start-menu
// entry is named only when the support is there; and once she reverts, nothing of what is gone is promised. An undo that
// has not finished is said with the time it began, and its button is then the page's first.
func TestFertigSaysWhatIsTrue(t *testing.T) {
	cat := catalog(t)
	keys := map[string]i18n.Key{"all": "fertig.text", "open": "fertig.text_offen", "entry": "fertig.hilfe", "help": "fertig.hilfe_ohne_fernwartung",
		"start": "fertig.starten", "undone": "rueckgaengig.fertig", "keep": "fertig.installer_behalten", "unfinished": "rueckgaengig.offen",
		"unfinished, no time": "rueckgaengig.offen_ohne_zeit", "seeking": "rueckgaengig.sucht", "her work": "rueckgaengig.arbeit_bleibt", "revert": "fertig.rueckgaengig"}
	pending := func(s *State) { s.UndoOpen, s.UndoSince = true, "24.12.2026, 09:30" }
	for _, c := range []struct {
		name string
		set  func(s *State)
		want []string
	}{
		{"everything is set up", func(*State) {}, []string{"all", "entry", "keep", "revert", "start"}},
		{"without support", func(s *State) { s.Fertig.Help = false }, []string{"all", "help", "keep", "revert", "start"}},
		{"a part waits", func(s *State) { s.Fertig.Open = true }, []string{"entry", "keep", "open", "revert", "start"}},
		{"support waits", func(s *State) { s.Fertig.Open, s.Fertig.Help = true, false }, []string{"help", "keep", "open", "revert", "start"}},
		{"the undo's list is being made", func(s *State) { s.Undo = "sucht" }, []string{"all", "entry", "keep", "revert", "seeking", "start"}},
		{"the undo's list", func(s *State) { s.Undo = "liste" }, []string{"all", "entry", "keep", "revert", "start"}},
		{"the undo runs", func(s *State) { s.Undo = "laeuft"; pending(s) }, []string{"help", "keep"}},
		{"undone in part", func(s *State) { s.Undo = "teilweise"; pending(s) }, []string{"help", "keep"}},
		{"undone in part, her work stays", func(s *State) { s.Undo, s.UndoKept = "teilweise", true; pending(s) }, []string{"help", "her work", "keep"}},
		{"undone", func(s *State) { s.Undo = "fertig" }, []string{"help", "undone"}},
		{"undone, her work stays", func(s *State) { s.Undo, s.UndoKept = "fertig", true }, []string{"help", "her work", "undone"}},
		{"a start after an undo that did not finish", pending, []string{"help", "keep", "unfinished"}},
		{"such a start, its list is being made", func(s *State) { s.Undo = "sucht"; pending(s) }, []string{"help", "keep", "seeking", "unfinished"}},
		{"such a start without a time", func(s *State) { s.UndoOpen = true }, []string{"help", "keep", "unfinished, no time"}},
	} {
		s := richState(t, i18n.Du)
		s.Consent.Given, s.Consent.Support, s.Fertig.Shortcut, s.Fertig.Folder = true, SupportOnRequest, "Beispiel", `C:\Users\anna\Beispiel`
		s.Programmes, s.Support, s.Undo, s.Fertig.Help = Programmes{Part: "done"}, SupportStage{}, "", true
		c.set(s)
		vm, err := SceneView(cat, s, PageFertig)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for name, k := range keys {
			vars := map[string]string{"verknuepfung": s.Fertig.Shortcut, "zeit": s.UndoSince, "ordner": s.Fertig.Folder}
			for v := range vars {
				if !slices.Contains(cat.Placeholders(k), v) {
					delete(vars, v)
				}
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
		where, err := cat.For(i18n.Du).T("fertig.wo", map[string]string{"ordner": s.Fertig.Folder})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(blockText(vm), where) != slices.Contains(c.want, "revert") {
			t.Errorf("%s: page 10 says where her workspace is: %v", c.name, strings.Contains(blockText(vm), where))
		}
		// «Rückgängig machen»: not after it is done, not to click while it runs or its list is being made, and the page's
		// one main button when an undo is to be finished. The list's own button is there only with the whole list.
		var undo *Action
		main := 0
		for i, a := range vm.Actions {
			if a.ID == ActRueckgaengig {
				undo = &vm.Actions[i]
			}
			if a.Primary {
				main++
			}
		}
		if (undo != nil) != (s.Undo != "fertig") || main != 1 {
			t.Fatalf("%s: «Rückgängig machen» %+v, %d main buttons", c.name, undo, main)
		}
		if undo != nil && (undo.Disabled != (s.Undo == "sucht" || s.Undo == "laeuft") ||
			undo.Primary != (s.UndoOpen && (s.Undo == "" || s.Undo == "sucht"))) {
			t.Errorf("%s: «Rückgängig machen» %+v", c.name, *undo)
		}
		if (vm.Dialog != nil) != (s.Undo == "liste") {
			t.Errorf("%s: the list's dialog is there: %v", c.name, vm.Dialog != nil)
		}
	}
}

// Page 8: a server that is not connected yet is no reason to call Jules while the program goes on looking; only the end
// of its time is. The page says before that 1Password will ask.
func TestClaudePageWhileItLooks(t *testing.T) {
	cat := catalog(t)
	text := func(k i18n.Key, vars map[string]string) string {
		s, err := cat.For(i18n.Du).T(k, vars)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	server := map[string]string{"server": "JS-MCP"}
	notYet, call := text("claude.noch_nicht", server), text("claude.nicht_verbunden", server)
	for phase, want := range map[Phase]string{PhaseRunning: notYet, PhaseFailed: call} {
		s := richState(t, i18n.Du)
		s.Consent.Given = true
		s.Phases[PageClaude], s.Servers = phase, []Server{{Name: "JS-MCP", Checked: true}}
		vm, err := SceneView(cat, s, PageClaude)
		if err != nil {
			t.Fatal(err)
		}
		var rows []string
		for _, b := range vm.Blocks {
			for _, r := range b.Rows {
				rows = append(rows, r.Label)
			}
		}
		if !slices.Equal(rows, []string{want}) {
			t.Errorf("phase %s: page 8 says %q, want %q", phase, rows, want)
		}
		if !strings.Contains(blockText(vm), text("claude.1password", nil)) {
			t.Errorf("phase %s: page 8 does not say that 1Password will ask", phase)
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
	finished := func(p PageID) *Earlier { e := earlier(p); e.Last = true; return e }
	undo := func(p PageID) *Earlier { e := finished(p); e.Undo = true; return e }
	for _, tc := range []struct {
		name    string
		earlier *Earlier
		resume  bool
		want    PageID
	}{
		{"--resume", earlier(PageProfil), true, PageProfil},
		{"--resume with nothing to go on with", nil, true, PageWillkommen},
		{"--resume to a page before the consent", earlier(PagePruefen), true, PageWillkommen},
		{"--resume before her key was stored", earlier(PageAnmelden), true, PageAnmelden},
		{"--resume after a finished run, a part waits", finished(PageProgramme), true, PageProgramme},
		{"--resume after a finished run", finished(""), true, PageFertig},
		{"a plain start after a finished run", finished(""), false, PageWillkommen},
		{"--resume after an undo that did not finish", undo(PageProgramme), true, PageFertig},
		{"a plain start after one", undo(""), false, PageFertig},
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
		if got := <-d.entered; got != tc.want || c.Current() != tc.want || st.Consent.Given != (indexOf(tc.want) > consentIndex) {
			t.Errorf("%s: entered %s, current %s, consent %v; want %s", tc.name, got, c.Current(), st.Consent.Given, tc.want)
		}
		c.Finish()
	}
}

// Page 1 with an earlier run: «Weitermachen» goes on where it stopped, with the consent and the support choice she gave;
// «Von vorne beginnen» goes to page 2 and asks for her consent again. A finished run offers page 10 at once, and
// «Weitermachen» beside it when a part waits. A run without her key goes on at the sign-in.
func TestWelcomeOffersAnEarlierRun(t *testing.T) {
	begin := func(page PageID, last bool) (*Controller, *State, *startDriver) {
		st := NewState(i18n.Du, "Anna")
		st.Earlier = &Earlier{Page: page, Last: last, Support: SupportNone, Profile: &profile.Profile{Client: "beispiel", Name: "Anna", Address: i18n.Du}}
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
			id := a.ID + "=" + a.Label
			if a.Primary {
				id += "!"
			}
			ids = append(ids, id)
		}
		return words.String(), ids
	}

	c, st, d := begin(PageProfil, false)
	if words, ids := texts(c); !strings.Contains(words, "noch nicht fertig") || !slices.Equal(ids, []string{"los=Von vorne beginnen", "weitermachen=Weitermachen!"}) {
		t.Errorf("page 1 says %q with %v", words, ids)
	}
	if err := c.Act(ActWeitermachen, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageProfil || c.Current() != PageProfil || !st.Consent.Given || st.Consent.Support != SupportNone {
		t.Errorf("«Weitermachen»: page %s, consent %+v", got, st.Consent)
	}
	c.Finish()

	c, st, d = begin(PageProfil, false)
	if err := c.Act(ActLetzteSeite, ""); !errors.Is(err, ErrNotYet) {
		t.Errorf("the last page of a run that never reached it: %v", err)
	}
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

	c, st, d = begin("", true)
	if words, ids := texts(c); !strings.Contains(words, "schon eingerichtet") || !slices.Equal(ids, []string{"los=Von vorne beginnen", "letzte_seite=Zur letzten Seite!"}) {
		t.Errorf("a finished run: page 1 says %q with %v", words, ids)
	}
	if err := c.Act(ActWeitermachen, ""); !errors.Is(err, ErrNotYet) {
		t.Errorf("«Weitermachen» with nothing left: %v", err)
	}
	if err := c.Act(ActLetzteSeite, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageFertig || !st.Consent.Given {
		t.Errorf("a finished run goes to %s, consent %v", got, st.Consent.Given)
	}
	c.Finish()

	c, _, d = begin(PageProgramme, true)
	if words, ids := texts(c); !strings.Contains(words, "der noch wartet") || !slices.Equal(ids, []string{"los=Von vorne beginnen", "weitermachen=Weitermachen", "letzte_seite=Zur letzten Seite!"}) {
		t.Errorf("a finished run with a part that waits: page 1 says %q with %v", words, ids)
	}
	if err := c.Act(ActWeitermachen, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageProgramme {
		t.Errorf("«Weitermachen» goes to %s", got)
	}
	c.Finish()

	c, st, d = begin(PageAnmelden, false)
	if words, ids := texts(c); !strings.Contains(words, "nochmals an") || !slices.Equal(ids, []string{"weitermachen=Weitermachen!"}) {
		t.Errorf("a run without her key: page 1 says %q with %v", words, ids)
	}
	if err := c.Act(ActWeitermachen, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-d.entered; got != PageAnmelden || st.Consent.Given {
		t.Errorf("a run without her key goes to %s, consent %v; want the sign-in, and page 4 asks again", got, st.Consent.Given)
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
