package stages

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// psd1 is her client file in the bundle (clients/<client>.psd1): neutral settings, no key.
const psd1 = "@{\r\n    ClientId = 'beispiel'\r\n    VaultParent = '%USERPROFILE%'\r\n    VaultName = 'Beispiel.Life'\r\n}\r\n"

const profileJSON = `{"v":1,"client":"beispiel","name":"Anna","address":"du",` +
	`"vault":{"mode":"clone","dir":"%USERPROFILE%\\Beispiel.Life","legacy_path":"C:\\Users\\anna\\Beispiel_Alt"},` +
	`"support":{"offer":true,"modes":["auf-anfrage","staendig"]}}`

// testBundle is her profile bundle as page 2 holds it in memory.
func testBundle(t *testing.T) *downloads.Bundle {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"profile.json": profileJSON, "clients/beispiel.psd1": psd1, "setup/steps/30-New-Vault.ps1": "# step 30"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := profile.Parse([]byte(profileJSON))
	if err != nil {
		t.Fatal(err)
	}
	return &downloads.Bundle{Zip: buf.Bytes(), Profile: p, Sha256: "00", Version: "1"}
}

// js is one ##JS line.
func js(step, kind, id, key string, args map[string]string) string {
	b, _ := json.Marshal(map[string]any{"v": 1, "step": step, "kind": kind, "id": id, "text_key": key, "args": args})
	return "##JS " + string(b)
}

// stepCall is one run of a step.
type stepCall struct {
	script string
	args   []string
}

// fakeSteps answers each script with its scripted lines and exit code.
type fakeSteps struct {
	mu    sync.Mutex
	out   map[string][]string
	exit  map[string]int
	calls []stepCall
}

func (f *fakeSteps) Run(_ context.Context, script string, args []string, line func(string)) (int, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, stepCall{script, append([]string(nil), args...)})
	out, exit := f.out[script], f.exit[script]
	f.mu.Unlock()
	for _, l := range out {
		line(l)
	}
	return exit, "", nil
}

// lineUpdater is a page as the stage sees it: the state, the engine lines and her choices.
type lineUpdater struct {
	*fakeUpdater
	lines []string
}

func newLineUpdater() *lineUpdater { return &lineUpdater{fakeUpdater: newUpdater()} }

func (u *lineUpdater) Line(raw string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.lines = append(u.lines, raw)
}

func (u *lineUpdater) Read(f func(st *gui.State)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f(u.st)
}

// plantRecord is step 00's record where step 00 writes it, %LOCALAPPDATA%\JulesSolutions, with LOCALAPPDATA moved
// into the test's own folder.
func plantRecord(t *testing.T) string {
	t.Helper()
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	rec := filepath.Join(local, "JulesSolutions", "preflight-20261213-091500.json")
	if err := os.MkdirAll(filepath.Dir(rec), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rec, []byte(`{"client":"beispiel"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return rec
}

// recordLine is step 00's line naming its record.
func recordLine(rec string) string {
	return js("00", "change", "bestandesaufnahme", "engine.00.record", map[string]string{"path": rec})
}

// checkLines is step 00's output: its rows, then the line naming its record (none when rec is "").
func checkLines(rec string) []string {
	lines := []string{
		"OK      Windows: Windows 11 Pro 10.0.26100 build 26100 (AMD64)",
		js("00", "check", "windows", "engine.00.windows", map[string]string{"os": "Windows 11 Pro"}),
		js("00", "note", "sac", "engine.00.sac_auswertung", map[string]string{"state": "Evaluation", "source": "registry"}),
		js("00", "note", "fernzugriff-anydesk", "engine.00.fernzugriff_programm", map[string]string{"name": "AnyDesk", "running": "True"}),
		js("00", "note", "fernzugriff-rdp", "engine.00.fernzugriff_rdp", nil),
		js("00", "note", "fernzugriff-port22", "engine.00.fernzugriff_port22", nil),
	}
	if rec != "" {
		lines = append(lines, recordLine(rec))
	}
	return lines
}

// Page 3 runs step 00 with her client file, read-only, passes every line to the page, and names the other remote
// access it found for page 4. Her client file is the only thing it writes; no report button without a sender.
func TestCheckRunsTheCheck(t *testing.T) {
	dir := t.TempDir()
	rec := plantRecord(t)
	steps := &fakeSteps{out: map[string][]string{preflightScript: checkLines(rec)}}
	c := &CheckStage{Steps: steps, Bundle: func() *downloads.Bundle { return testBundle(t) }, Dir: func() (string, error) { return dir, nil }}
	u := newLineUpdater()
	if err := c.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if u.last() != gui.PhaseDone || len(u.st.Notes) != 0 {
		t.Errorf("phase %v, notes %v; want done, no note", u.last(), u.st.Notes)
	}
	client := filepath.Join(dir, "beispiel.psd1")
	if len(steps.calls) != 1 || steps.calls[0].script != preflightScript || !slices.Equal(steps.calls[0].args, []string{"-Client", client}) {
		t.Fatalf("calls %+v; want step 00 once with -Client %s", steps.calls, client)
	}
	if b, err := os.ReadFile(client); err != nil || string(b) != psd1 {
		t.Errorf("client file %q, %v", b, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the profile folder holds %d files; want her client file only", len(entries))
	}
	if !slices.Equal(u.lines, checkLines(rec)) {
		t.Errorf("the page got %d of %d lines", len(u.lines), len(checkLines(rec)))
	}
	want := []gui.Text{
		{Key: "einverstanden.fernwartung.zugang_programm", Vars: map[string]string{"name": "AnyDesk"}},
		{Key: "einverstanden.fernwartung.zugang_rdp"},
		{Key: "einverstanden.fernwartung.zugang_port22"},
	}
	if len(u.st.Remote) != len(want) || u.st.Remote[0].Vars["name"] != "AnyDesk" || u.st.Remote[0].Key != want[0].Key ||
		u.st.Remote[1].Key != want[1].Key || u.st.Remote[2].Key != want[2].Key {
		t.Errorf("remote access %+v; want %+v", u.st.Remote, want)
	}
	if !u.st.NoReport {
		t.Error("the report button is offered without a sender")
	}
}

// The outcomes of flow.md page 3: notes go on; an obstacle she can fix fails the page with «Nochmals versuchen»; a
// script policy or Smart App Control stops it; a step Windows did not run at all, or ended midway without naming
// an obstacle, stops it too. Done only with step 00's record, written inside our folder.
func TestCheckOutcomes(t *testing.T) {
	rec := plantRecord(t)
	outside := filepath.Join(t.TempDir(), "preflight-elsewhere.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		lines []string
		exit  int
		phase gui.Phase
		note  i18n.Key
	}{
		{"notes only", []string{js("00", "note", "sac", "engine.00.sac_auswertung", nil), recordLine(rec)}, 0, gui.PhaseDone, ""},
		// #18 review, finding 4
		{"rows, then ended without a FEHLT row", []string{js("00", "check", "windows", "engine.00.windows", nil)}, 1, gui.PhaseStopped, notePruefenAbbruch},
		{"no line at all, exit 0", nil, 0, gui.PhaseFailed, notePruefenKeinBericht},
		{"rows, exit 0, no record line", []string{js("00", "check", "windows", "engine.00.windows", nil)}, 0, gui.PhaseFailed, notePruefenKeinBericht},
		{"a record named but not there", []string{recordLine(filepath.Join(filepath.Dir(rec), "preflight-gone.json"))}, 0, gui.PhaseFailed, notePruefenKeinBericht},
		{"a record outside our folder", []string{recordLine(outside)}, 0, gui.PhaseFailed, notePruefenKeinBericht},
		{"disk space", []string{js("00", "miss", "speicher", "engine.00.speicher_zu_wenig", map[string]string{"frei": "3", "noetig": "8"})}, 1, gui.PhaseFailed, notePruefenHindernis},
		{"a miss without a row", []string{js("00", "miss", "", "", nil)}, 1, gui.PhaseFailed, notePruefenHindernis},
		{"script policy", []string{js("00", "miss", "skripte-windows-powershell-5-1-lauf", "", nil), js("00", "miss", "skripte", "engine.00.skripte_gesperrt", map[string]string{"grund": "AllSigned"})}, 1, gui.PhaseStopped, notePruefenStopp},
		{"smart app control on", []string{js("00", "miss", "sac", "engine.00.sac_ein", nil)}, 1, gui.PhaseStopped, notePruefenStopp},
		{"windows did not run it", []string{"File cannot be loaded. FullyQualifiedErrorId : UnauthorizedAccess"}, 1, gui.PhaseStopped, notePruefenStart},
	} {
		steps := &fakeSteps{out: map[string][]string{preflightScript: tc.lines}, exit: map[string]int{preflightScript: tc.exit}}
		dir := t.TempDir()
		c := &CheckStage{Steps: steps, Bundle: func() *downloads.Bundle { return testBundle(t) }, Dir: func() (string, error) { return dir, nil }}
		u := newLineUpdater()
		if err := c.Enter(ctx(t), u); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if u.last() != tc.phase || u.st.Notes[gui.PagePruefen].Key != tc.note {
			t.Errorf("%s: phase %v, note %q; want %v, %q", tc.name, u.last(), u.st.Notes[gui.PagePruefen].Key, tc.phase, tc.note)
		}
	}
}

// The notes page 3 sets are in the catalog, and so are the remote access names it gives page 4.
func TestCheckTextsInCatalog(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []i18n.Key{notePruefenHindernis, notePruefenStopp, notePruefenStart, notePruefenAbbruch, notePruefenKeinBericht, notePlanFehler, noteSpeichernFehler,
		"einverstanden.fernwartung.zugang_programm", "einverstanden.fernwartung.zugang_rdp", "einverstanden.fernwartung.zugang_port22"} {
		if !cat.Has(k) {
			t.Errorf("%s is not in the catalog", k)
		}
	}
}

type fakeSender struct{ got []Report }

func (f *fakeSender) Send(_ context.Context, r Report) error { f.got = append(f.got, r); return nil }

// «Bericht an Jules senden» is offered only with a sender wired, and sends the record step 00 named with the lines
// of its run. Without a sender the action does nothing.
func TestCheckReport(t *testing.T) {
	dir := t.TempDir()
	rec := plantRecord(t)
	s := &fakeSender{}
	var read []string
	c := &CheckStage{Steps: &fakeSteps{out: map[string][]string{preflightScript: checkLines(rec)}}, Report: s,
		Bundle: func() *downloads.Bundle { return testBundle(t) }, Dir: func() (string, error) { return dir, nil },
		Read: func(p string) ([]byte, error) { read = append(read, p); return []byte(`{"client":"beispiel"}`), nil }}
	u := newLineUpdater()
	if err := c.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if u.st.NoReport {
		t.Error("a wired sender's button is not offered")
	}
	if handled, err := c.Act(ctx(t), gui.ActBericht); !handled || err != nil {
		t.Fatalf("bericht: handled %v, err %v", handled, err)
	}
	if len(s.got) != 1 || string(s.got[0].Record) != `{"client":"beispiel"}` || len(s.got[0].Log) != len(checkLines(rec)) || !slices.Equal(read, []string{rec}) {
		t.Errorf("sent %+v from %v", s.got, read)
	}
	if handled, err := (&CheckStage{}).Act(ctx(t), gui.ActBericht); !handled || err != nil {
		t.Errorf("without a sender: handled %v, err %v", handled, err)
	}
	// The report reads only inside %LOCALAPPDATA%\JulesSolutions (#18 review, finding 6): a record named
	// elsewhere is never read.
	elsewhere := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(elsewhere, []byte("not hers to send"), 0o644); err != nil {
		t.Fatal(err)
	}
	read = nil
	c2 := &CheckStage{Steps: &fakeSteps{out: map[string][]string{preflightScript: {recordLine(elsewhere)}}}, Report: s,
		Bundle: func() *downloads.Bundle { return testBundle(t) }, Dir: func() (string, error) { return dir, nil },
		Read: func(p string) ([]byte, error) { read = append(read, p); return os.ReadFile(p) }}
	if err := c2.Enter(ctx(t), newLineUpdater()); err != nil {
		t.Fatal(err)
	}
	if handled, err := c2.Act(ctx(t), gui.ActBericht); !handled || !errors.Is(err, ErrNoRecord) || len(read) != 0 {
		t.Errorf("a record outside our folder: err %v, read %v; want ErrNoRecord and nothing read", err, read)
	}
}

func planLines() map[string][]string {
	return map[string][]string{
		"10-Prepare-Windows.ps1": {
			js("10", "plan", "skriptrichtlinie", "engine.10.richtlinie_plan", map[string]string{"before": "Undefined", "effective": "Restricted"}),
			js("10", "plan", "langpfade", "engine.10.lange_pfade_admin", map[string]string{"scope": "Machine"}),
		},
		"20-Install-Toolchain.ps1": {
			js("20", "check", "pwsh", "engine.20.vorhanden", map[string]string{"name": "pwsh", "scope": "User"}),
			js("20", "plan", "git", "engine.20.installieren", map[string]string{"name": "git", "scope": "User"}),
			js("20", "plan", "node", "engine.20.installieren_admin", map[string]string{"name": "node", "scope": "Machine"}),
		},
	}
}

// Page 4 runs the user-scope steps with -WhatIf only: their PLAN lines name what will change and which part waits
// for the admin prompt, her profile names the vault alias, and nothing is written.
func TestConsentPlansWithWhatIfOnly(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "setup-state.json")
	steps := &fakeSteps{out: planLines()}
	c := &ConsentStage{Steps: steps, Bundle: func() *downloads.Bundle { return testBundle(t) },
		Dir: func() (string, error) { return dir, nil }, State: func() (string, error) { return state, nil },
		ProgramInstalled: func() bool { return true }}
	u := newLineUpdater()
	if err := c.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if u.last() != gui.PhaseDone {
		t.Fatalf("phase %v", u.last())
	}
	if len(steps.calls) != 2 {
		t.Fatalf("calls %+v; want steps 10 and 20", steps.calls)
	}
	for _, call := range steps.calls {
		if !slices.Contains(call.args, "-WhatIf") {
			t.Errorf("step %s ran without -WhatIf before her consent: %v", call.script, call.args)
		}
	}
	if !slices.Equal(u.st.PlanIDs, []string{"skriptrichtlinie", "langpfade", "git", "node"}) || !u.st.NeedAdmin {
		t.Errorf("plan %v, admin %v", u.st.PlanIDs, u.st.NeedAdmin)
	}
	if u.st.VaultAlias != `C:\Users\anna\Beispiel_Alt` {
		t.Errorf("vault alias %q", u.st.VaultAlias)
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the -WhatIf pass wrote the state record: %v", err)
	}
	// The admin prompt: from a machine-scope plan line, or because the program folder is not installed yet.
	for _, tc := range []struct {
		machine, installed, want bool
	}{{false, true, false}, {false, false, true}, {true, true, true}} {
		out := map[string][]string{"20-Install-Toolchain.ps1": {js("20", "plan", "git", "engine.20.installieren", map[string]string{"scope": "User"})}}
		if tc.machine {
			out["10-Prepare-Windows.ps1"] = []string{js("10", "plan", "langpfade", "engine.10.lange_pfade_admin", map[string]string{"scope": "Machine"})}
		}
		installed := tc.installed
		c := &ConsentStage{Steps: &fakeSteps{out: out}, Bundle: func() *downloads.Bundle { return testBundle(t) },
			Dir: func() (string, error) { return dir, nil }, ProgramInstalled: func() bool { return installed }}
		u := newLineUpdater()
		if err := c.Enter(ctx(t), u); err != nil || u.st.NeedAdmin != tc.want {
			t.Errorf("machine line %v, program installed %v: admin %v (err %v); want %v", tc.machine, tc.installed, u.st.NeedAdmin, err, tc.want)
		}
	}
	// A failed -WhatIf pass fails the page, with «Nochmals versuchen».
	fail := &ConsentStage{Steps: &fakeSteps{out: planLines(), exit: map[string]int{"20-Install-Toolchain.ps1": 1}},
		Bundle: func() *downloads.Bundle { return testBundle(t) }, Dir: func() (string, error) { return dir, nil }}
	fu := newLineUpdater()
	if err := fail.Enter(ctx(t), fu); err != nil || fu.last() != gui.PhaseFailed || fu.st.Notes[gui.PageEinverstanden].Key != notePlanFehler {
		t.Errorf("failed pass: err %v, phase %v, note %v", err, fu.last(), fu.st.Notes)
	}
}

// Her consent is recorded at her click (contracts section 5): the program's version, her consent with the time,
// the catalog she read, her support choice and the list of what leaves this computer, and pages 3 and 4 done. The
// engine's record in the same file is kept.
func TestConsentRecordsAtHerClick(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "setup-state.json")
	if err := os.WriteFile(state, []byte(`{"version":1,"created":"2026-12-01","toolchainInstalled":["Git.Git"],`+
		`"undo":{"started":"2026-12-02T08:00:00Z"},`+ // one that no start could finish: her profile was gone from her disk
		`"stages":{"anmelden":"done","programme":"done","jules_local":"waiting","fertig":"done"}}`), 0o644); err != nil { // the marks of an earlier run go, all but page 10's
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)
	c := &ConsentStage{State: func() (string, error) { return state, nil }, Catalog: "cafe01", Installer: "1.0.0+abc1234", Now: func() time.Time { return at }}
	u := newLineUpdater()
	u.st.Consent.Support = gui.SupportStanding
	if handled, err := c.Act(gui.ActEinverstanden, u, u); !handled || err != nil {
		t.Fatalf("consent: handled %v, err %v", handled, err)
	}
	var got map[string]any
	data, _ := os.ReadFile(state)
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"version": 1.0, "created": "2026-12-01", "toolchainInstalled": []any{"Git.Git"},
		"installer": "1.0.0+abc1234",
		"consent":   map[string]any{"at": "2026-12-13T09:30:00Z", "catalog": "cafe01", "support": "staendig", "leaves_pc_shown": true},
		"stages":    map[string]any{"anmelden": "partial", "pruefen": "done", "einverstanden": "done", "fertig": "done"}, // the sign-in is done with her key stored
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("record\n got %v\nwant %v", got, want)
	}
	if bytes.Contains(data, []byte("dck_")) {
		t.Error("a key prefix in the state record")
	}
	// Without a support choice the page offers, nothing is recorded.
	u.st.Consent.Support = ""
	before, _ := os.ReadFile(state)
	if _, err := c.Act(gui.ActEinverstanden, u, u); !errors.Is(err, ErrNoChoice) {
		t.Errorf("no choice: err %v", err)
	}
	if after, _ := os.ReadFile(state); !bytes.Equal(before, after) {
		t.Error("the record changed without a choice")
	}
	// The page's support values are the record's.
	if gui.SupportOnRequest != setupstate.SupportOnRequest || gui.SupportStanding != setupstate.SupportStanding || gui.SupportNone != setupstate.SupportNone {
		t.Error("the consent page's support values differ from the record's")
	}
}

// waitView polls the controller's view until ok says so.
func waitView(t *testing.T, c *gui.Controller, what string, ok func(vm gui.ViewModel) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		vm, err := c.View()
		if err != nil {
			t.Fatal(err)
		}
		if ok(vm) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	vm, _ := c.View()
	t.Fatalf("never reached %s; page %s, actions %+v", what, vm.Page, vm.Actions)
}

func action(vm gui.ViewModel, id string) (gui.Action, bool) {
	for _, a := range vm.Actions {
		if a.ID == id {
			return a, true
		}
	}
	return gui.Action{}, false
}

// weiter moves on once the page's stage is done.
func weiter(t *testing.T, c *gui.Controller, from gui.PageID) {
	t.Helper()
	waitView(t, c, string(from)+" done", func(vm gui.ViewModel) bool {
		a, ok := action(vm, gui.ActWeiter)
		return vm.Page == from && ok && !a.Disabled
	})
	if err := c.Act(gui.ActWeiter, ""); err != nil {
		t.Fatalf("weiter on %s: %v", from, err)
	}
}

// bundleProfiles answers the profile fetch with her bundle.
type bundleProfiles struct{ b *downloads.Bundle }

func (p bundleProfiles) Profile(context.Context, *secret.Secret) (*downloads.Bundle, error) {
	return p.b, nil
}

// toPage4 runs pages 1 to 4 in the controller with the driver and waits until her consent is open.
func toPage4(t *testing.T, d *Driver) *gui.Controller {
	t.Helper()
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
	waitView(t, c, "her consent open", func(vm gui.ViewModel) bool {
		a, ok := action(vm, gui.ActEinverstanden)
		return vm.Page == gui.PageEinverstanden && ok && !a.Disabled
	})
	return c
}

// Without the record of her consent there is no consent: when the record cannot be written, the controller keeps
// her consent ungiven and no page after page 4 opens.
func TestConsentNotGivenWithoutTheRecord(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-folder")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b := testBundle(t)
	steps := &fakeSteps{out: planLines()}
	steps.out[preflightScript] = checkLines(plantRecord(t))
	d := &Driver{
		SignIn:  &SignIn{Auth: &fakeAuth{}, Profiles: bundleProfiles{b}, Poll: time.Millisecond},
		Check:   &CheckStage{Steps: steps, Bundle: func() *downloads.Bundle { return b }, Dir: func() (string, error) { return dir, nil }},
		Consent: &ConsentStage{Steps: steps, Bundle: func() *downloads.Bundle { return b }, Dir: func() (string, error) { return dir, nil }, Catalog: "cafe01", ProgramInstalled: func() bool { return true }, State: func() (string, error) { return filepath.Join(blocker, "setup-state.json"), nil }},
		Next:    Unbuilt{},
	}
	c := toPage4(t, d)
	if err := c.Act(gui.ActEinverstanden, ""); err == nil {
		t.Fatal("her consent went through without its record")
	}
	if c.Consented() || c.Current() != gui.PageEinverstanden {
		t.Errorf("consented %v, at %s; want no consent, still on page 4", c.Consented(), c.Current())
	}
	// She is told, and can try again (#18 review, finding 5).
	vm, err := c.View()
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := i18n.Default()
	want, _ := cat.For(b.Profile.Address).T(noteSpeichernFehler, nil) // her profile's form of address, since page 2
	ja, ok := action(vm, gui.ActEinverstanden)
	if !ok || ja.Disabled || !strings.Contains(viewText(vm), want) {
		t.Errorf("after a failed record: button offered %v disabled %v, note shown %v", ok, ja.Disabled, strings.Contains(viewText(vm), want))
	}
}

// viewText is the page's text, its notes included.
func viewText(vm gui.ViewModel) string {
	var b strings.Builder
	for _, bl := range vm.Blocks {
		for _, sp := range bl.Spans {
			b.WriteString(sp.Text)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// «Abbrechen» on page 4 does what its text says: nothing changed, and her key is gone, revoked (it was minted for
// this run) before the page says so.
func TestAbbrechenDropsHerKey(t *testing.T) {
	dir := t.TempDir()
	b := testBundle(t)
	a := &fakeAuth{}
	steps := &fakeSteps{out: planLines()}
	steps.out[preflightScript] = checkLines(plantRecord(t))
	si := &SignIn{Auth: a, Profiles: bundleProfiles{b}, Poll: time.Millisecond}
	d := &Driver{SignIn: si,
		Check:   &CheckStage{Steps: steps, Bundle: si.Bundle, Dir: func() (string, error) { return dir, nil }},
		Consent: &ConsentStage{Steps: steps, Bundle: si.Bundle, Dir: func() (string, error) { return dir, nil }, ProgramInstalled: func() bool { return true }},
		Next:    Unbuilt{}}
	c := toPage4(t, d)
	if err := c.Act(gui.ActAbbrechen, ""); err != nil {
		t.Fatal(err)
	}
	waitView(t, c, "the page stopped", func(vm gui.ViewModel) bool { _, ok := action(vm, gui.ActSchliessen); return ok })
	settle(t, si) // the revoke runs in the background, so «Abbrechen» does not wait on jules-auth
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("revoked %q; want her minted key once", got)
	}
	if si.Key() != nil {
		t.Error("her key is still in memory after «Abbrechen»")
	}
}

// The vault alias is named only when her old path differs from her clone's folder as Windows compares paths:
// without regard to case, with either slash, with or without a trailing one (#18 review, finding 9).
func TestVaultAliasComparesAsWindows(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\anna`)
	for _, tc := range []struct{ legacy, dir, want string }{
		{`C:\Users\Anna\Beispiel.Life`, `c:/users/anna/beispiel.life/`, ""},
		{`%USERPROFILE%\Beispiel.Life`, `C:\USERS\ANNA\BEISPIEL.LIFE`, ""},
		{`C:\Users\anna\Beispiel_Alt`, `%USERPROFILE%\Beispiel.Life`, `C:\Users\anna\Beispiel_Alt`},
		{"", `C:\x`, ""},
	} {
		if got := vaultAlias(tc.legacy, tc.dir); got != tc.want {
			t.Errorf("vaultAlias(%q, %q) = %q; want %q", tc.legacy, tc.dir, got, tc.want)
		}
	}
}
