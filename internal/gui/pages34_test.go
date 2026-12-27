package gui

import (
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func hasAction(vm ViewModel, id string) bool {
	for _, a := range vm.Actions {
		if a.ID == id {
			return true
		}
	}
	return false
}

func listRows(vm ViewModel) []Row {
	for _, b := range vm.Blocks {
		if b.Kind == BlockList {
			return b.Rows
		}
	}
	return nil
}

// Page 3 shows step 00's own lines, one row per id through the catalog (not the preview's prepared rows), says
// «Bereit» with notes once done, and offers «Bericht an Jules senden» only when a sender is wired.
func TestPruefenShowsTheStepsLines(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	s.Check = []CheckRow{{Label: T("pruefen.zeile.ram"), Value: T("pruefen.internet_ok"), Tone: ToneOK}} // the preview's
	pr := &Progress{}
	for _, l := range []string{
		`##JS {"v":1,"step":"00","kind":"check","id":"windows","text_key":"engine.00.windows","args":{"os":"Windows 11 Pro"}}`,
		`##JS {"v":1,"step":"00","kind":"note","id":"sac","text_key":"engine.00.sac_auswertung"}`,
	} {
		ev, _, err := ParseLine(l)
		if err != nil {
			t.Fatal(err)
		}
		pr.Apply(ev)
	}
	s.Progress[PagePruefen] = pr
	s.Phases[PagePruefen] = PhaseDone
	s.NoReport = true
	vm, err := SceneView(cat, s, PagePruefen)
	if err != nil {
		t.Fatal(err)
	}
	rows := listRows(vm)
	if len(rows) != 2 || rows[0].Label != "Windows" || rows[1].Label != "Intelligente App-Steuerung" || rows[1].Tone != ToneNote {
		t.Errorf("rows %+v; want step 00's two lines", rows)
	}
	if text := flatten(vm); !strings.Contains(text, "Bereit. Lies die Hinweise") {
		t.Errorf("no «Bereit» with notes: %s", text)
	}
	if hasAction(vm, ActBericht) {
		t.Error("«Bericht an Jules senden» is offered without a sender")
	}
	s.NoReport = false
	if vm, _ := SceneView(cat, s, PagePruefen); !hasAction(vm, ActBericht) {
		t.Error("«Bericht an Jules senden» is not offered with a sender")
	}
}

// Page 4 names the found remote access through the catalog, and a plan row id without a name in the catalog
// never breaks the page or shows as an id.
func TestEinverstandenNamesPlanAndRemote(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	s.Phases[PageEinverstanden] = PhaseDone
	s.PlanIDs = []string{"git", "winget-quellen", "kein-name-dafuer"}
	s.Remote = []Text{{Key: "einverstanden.fernwartung.zugang_programm", Vars: map[string]string{"name": "AnyDesk"}}, T("einverstanden.fernwartung.zugang_rdp")}
	vm, err := SceneView(cat, s, PageEinverstanden)
	if err != nil {
		t.Fatalf("page 4 does not build with an unnamed plan row: %v", err)
	}
	text := flatten(vm)
	if !strings.Contains(text, "AnyDesk, Remotedesktop von Windows") {
		t.Errorf("remote access not named: %s", text)
	}
	if strings.Contains(text, "kein-name-dafuer") {
		t.Error("a plan row id shows on the page")
	}
	if !strings.Contains(text, "Git") {
		t.Errorf("the planned programs are not named: %s", text)
	}
	// A failed -WhatIf pass offers «Nochmals versuchen» beside «Abbrechen».
	s.Phases[PageEinverstanden] = PhaseFailed
	if vm, _ := SceneView(cat, s, PageEinverstanden); !hasAction(vm, ActNochmals) {
		t.Error("no «Nochmals versuchen» after a failed pass")
	}
}

// Page 4 names jules-local once, however many rows the engine plans for it, and the copy of the old cache file by a name of
// its own.
func TestEinverstandenNamesTheCopyOfTheOldCache(t *testing.T) {
	s := richState(t, i18n.Sie)
	s.Phases[PageEinverstanden] = PhaseDone
	s.PlanIDs = []string{"jules-local", "jules-local-download", "jules-local-speicher", "jules-local-konfiguration"}
	vm, err := SceneView(catalog(t), s, PageEinverstanden)
	if err != nil {
		t.Fatal(err)
	}
	text := flatten(vm)
	for _, name := range []string{"Lokale Werkzeuge von Jules Solutions", "Kopie des alten Speichers der lokalen Werkzeuge"} {
		if strings.Count(text, name) != 1 {
			t.Errorf("page 4 has %q %d times, want once: %s", name, strings.Count(text, name), text)
		}
	}
}

// Page 4's list of what leaves this computer names the report only while «Bericht an Jules senden» is offered
// (#18 review, finding 6).
func TestEinverstandenNamesTheReportOnlyWithItsButton(t *testing.T) {
	cat := catalog(t)
	s := richState(t, i18n.Du)
	s.Phases[PageEinverstanden] = PhaseDone
	bericht, err := cat.For(i18n.Du).T("einverstanden.verlaesst.bericht", nil)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(bericht, "«")
	for _, noReport := range []bool{true, false} {
		s.NoReport = noReport
		vm, err := SceneView(cat, s, PageEinverstanden)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(flatten(vm), first); got == noReport {
			t.Errorf("NoReport %v: the report is named %v", noReport, got)
		}
	}
}
