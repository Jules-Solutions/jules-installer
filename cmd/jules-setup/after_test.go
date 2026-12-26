package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
)

// The window is the default on Windows; --headless, --yes and --tier keep the terminal; --window asks for the
// window anywhere.
func TestUseWindow(t *testing.T) {
	for _, c := range []struct {
		goos                  string
		window, headless, yes bool
		tier                  string
		want                  bool
	}{
		{"windows", false, false, false, "", true},
		{"windows", false, true, false, "", false},
		{"windows", false, false, true, "", false},
		{"windows", false, false, false, "1", false},
		{"windows", true, true, false, "", true},
		{"darwin", false, false, false, "", false},
		{"linux", true, false, false, "", true},
	} {
		if got := useWindow(c.goos, c.window, c.headless, c.yes, c.tier); got != c.want {
			t.Errorf("useWindow(%+v) = %v", c, got)
		}
	}
}

// The window gets every stage after her consent: pages 5 to 10, the state record's marks between them, one elevated
// runner for page 5's machine part, page 9 and page 10's undo, page 5's support outcome handed to page 9, page 4's
// -WhatIf pass of the steps after it, her key's item found for a resumed run, and page 10 with the run's log file.
func TestWindowConfigAfterConsent(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	logw := openRunLog(io.Discard, time.Now())
	defer logw.close()
	cfg, err := windowConfig(exeFile(t), logw)
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Driver.(*stages.Driver)
	if d.Setup == nil || d.Programmes == nil || d.JulesLocal == nil || d.Profil == nil || d.Claude == nil || d.Fertig == nil {
		t.Fatalf("stages after her consent not wired: %+v", d)
	}
	p, ok := d.Programmes.(*stages.ProgrammeStage)
	if !ok || p.Key != d.Key || p.Outcome == nil {
		t.Fatalf("page 5 %#v: want 5a's key stage and an outcome for page 9", d.Programmes)
	}
	machine, ok := p.Machine.(*stages.Relaunch)
	if !ok || machine == nil {
		t.Fatalf("page 5's machine part is %T, want the elevated runner", p.Machine)
	}
	sup, ok := d.Support.(*stages.SupportStage)
	if !ok || sup.Machine != stages.Elevated(machine) || sup.Outcome != p.Outcome || sup.Setup != d.Setup {
		t.Errorf("page 9 %#v: want the support stage with page 5's runner, outcome and the state record", d.Support)
	}
	if j, ok := d.JulesLocal.(*stages.JulesLocalStage); !ok || j.Channel() != apiURL+stages.JulesLocalPath {
		t.Errorf("page 6 %#v", d.JulesLocal)
	}
	before, _ := d.Check.Steps.(*stages.Engine)
	if after, _ := d.Consent.After.(*stages.Engine); after == nil || after != before || d.Consent.Setup != d.Setup {
		t.Error("page 4's -WhatIf pass of the steps after it does not run from the engine of pages 3 and 4")
	}
	if d.Key.Find == nil || d.Key.Stored == nil || d.Setup.FindKey == nil {
		t.Error("her key's item is not found for a resumed run, or 5a does not tell the stages where it went")
	}
	f, ok := d.Fertig.(*stages.FertigStage)
	if !ok || f.LogPath == "" || f.LogPath != logw.Path() || f.Report != nil || f.Machine != stages.Elevated(machine) {
		t.Errorf("page 10 %#v; want the log %s, no report sender and page 5's elevated runner", d.Fertig, logw.Path())
	}
	dir, _ := stages.InstallerDir()
	if !strings.HasPrefix(logw.Path(), dir) {
		t.Errorf("log at %s, outside %s", logw.Path(), dir)
	}
}

// The window's log masks what looks like a key, in the file and on stderr.
func TestRunLogMasks(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	var stderr bytes.Buffer
	logw := openRunLog(&stderr, time.Now())
	if _, err := io.WriteString(logw, "engine: X-API-Key: dck_live_secret\n"); err != nil {
		t.Fatal(err)
	}
	if err := logw.close(); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(logw.Path())
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"file": string(file), "stderr": stderr.String()} {
		if strings.Contains(got, "secret") || !strings.Contains(got, "X-API-Key: ***") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// resumeBundle writes a bundle of an earlier run to the profile folder, as page 4 of that run did.
func resumeBundle(t *testing.T) {
	t.Helper()
	pj := `{"v":1,"client":"beispiel","name":"Anna","address":"du","vault":{"mode":"clone","repo":"a/b","dir":"%USERPROFILE%\\B"},` +
		`"steps":[],"texts":"t","support":{"offer":true,"modes":["auf-anfrage","staendig"]}}`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"profile.json": pj, "clients/beispiel.psd1": "@{}"} {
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
	p, err := profile.Parse([]byte(pj))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	dir, err := stages.ProfileDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stages.Unpack(dir, &downloads.Bundle{Zip: buf.Bytes(), Sha256: hex.EncodeToString(sum[:]), Profile: p}); err != nil {
		t.Fatal(err)
	}
}

// An earlier run of hers is offered on page 1, in her form of address, with where it goes on; --resume goes on at once.
// Without one, or with one of another version of the program, the run starts as the first.
func TestEarlierRun(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv(setupstate.EnvOverride, "")
	resumeBundle(t)
	there, lookErr := false, error(nil)
	keep := supportInstalled
	supportInstalled = func() (bool, error) { return there, lookErr }
	t.Cleanup(func() { supportInstalled = keep })
	config := func() gui.RunConfig {
		t.Helper()
		cfg, err := windowConfig(exeFile(t), io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := config()
	if cfg.State.Earlier != nil || cfg.Resume || cfg.State.Address != i18n.Sie {
		t.Errorf("no record: earlier %+v, resume %v, address %q", cfg.State.Earlier, cfg.Resume, cfg.State.Address)
	}
	// Her consent as page 4 of this very program records it: the match of version and texts is the real one.
	d := cfg.Driver.(*stages.Driver)
	record := func(installer string) {
		t.Helper()
		if _, err := setupstate.Update(filepath.Join(local, "JulesSolutions", "setup-state.json"), func(r *setupstate.Record) error {
			r.Installer = installer
			r.Consent = setupstate.NewConsent(time.Now(), d.Consent.Catalog, setupstate.SupportStanding, true)
			for _, p := range []gui.PageID{gui.PageAnmelden, gui.PagePruefen, gui.PageEinverstanden} {
				r.Stages[string(p)] = setupstate.StageDone
			}
			r.Stages[string(gui.PageProgramme)] = setupstate.StageWaiting
			r.Stages[string(gui.PageJulesLocal)] = setupstate.StagePartial
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(d.Consent.Installer)
	cfg = config()
	e := cfg.State.Earlier
	if e == nil || e.Page != gui.PageJulesLocal || e.Support != setupstate.SupportStanding || e.Profile == nil {
		t.Fatalf("earlier run %+v; want page 6 with her support choice and her profile", e)
	}
	if cfg.State.Name != "Anna" || cfg.State.Address != i18n.Du || cfg.State.Consent.Given {
		t.Errorf("page 1: name %q, address %q, consent %v; want hers, and her consent only when she goes on", cfg.State.Name, cfg.State.Address, cfg.State.Consent.Given)
	}
	record("0.9.0+old")
	if cfg = config(); cfg.State.Earlier != nil || cfg.State.Address != i18n.Sie {
		t.Errorf("a consent for another version: earlier %+v", cfg.State.Earlier)
	}
	mark := func(f func(r *setupstate.Record)) *gui.Earlier {
		t.Helper()
		if _, err := setupstate.Update(filepath.Join(local, "JulesSolutions", "setup-state.json"), func(r *setupstate.Record) error { f(r); return nil }); err != nil {
			t.Fatal(err)
		}
		return config().State.Earlier
	}
	// Page 10 was reached: every version of the program leads there, and only this one goes on with what is open.
	reached := func(r *setupstate.Record) { r.Stages[string(gui.PageFertig)] = setupstate.StageDone }
	if e = mark(reached); e == nil || !e.Last || e.Page != "" || e.Undo {
		t.Errorf("finished under another version: %+v; want the last page alone", e)
	}
	record(d.Consent.Installer)
	if e = mark(reached); e == nil || !e.Last || e.Page != gui.PageJulesLocal || e.Undo {
		t.Errorf("finished under this version, page 6 open: %+v; want the last page and page 6", e)
	}
	// An undo that has not finished: that and nothing else, without a consent too.
	for name, f := range map[string]func(r *setupstate.Record){
		"with her consent": func(r *setupstate.Record) { r.Undo = setupstate.NewUndo(time.Now()) },
		"without it":       func(r *setupstate.Record) { r.Undo, r.Consent = setupstate.NewUndo(time.Now()), nil },
	} {
		if e = mark(f); e == nil || !e.Undo || e.Last || e.Page != "" || e.Profile == nil {
			t.Errorf("an undo that has not finished, %s: %+v", name, e)
		}
	}
	mark(func(r *setupstate.Record) { r.Undo = nil })
	// The program's own page 5a marks the sign-in: before her key is stored a start goes back to it.
	record(d.Consent.Installer)
	d.Key.Lost()
	if e = config().State.Earlier; e == nil || e.Page != gui.PageAnmelden {
		t.Errorf("her key is not stored: %+v; want the sign-in", e)
	}
	d.Key.Stored("op://v/i/f")
	if e = config().State.Earlier; e == nil || e.Page != gui.PageJulesLocal {
		t.Errorf("her key is stored: %+v; want page 6", e)
	}
	// Support access on her PC brings page 9 into a run in which she chose none; where the PC does not answer, her choice
	// stands in.
	for _, c := range []struct {
		there  bool
		err    error
		choice string
		want   bool
		page   gui.PageID
	}{
		{true, nil, setupstate.SupportNone, true, gui.PageFernwartung},
		{false, nil, setupstate.SupportNone, false, ""},
		{false, nil, setupstate.SupportStanding, false, gui.PageFernwartung},
		{false, errors.New("access denied"), setupstate.SupportStanding, true, gui.PageFernwartung},
		{false, errors.New("access denied"), setupstate.SupportNone, false, ""},
	} {
		there, lookErr = c.there, c.err
		e = mark(func(r *setupstate.Record) {
			r.Consent.Support = c.choice
			for _, p := range stages.AfterConsent {
				r.Stages[string(p)] = setupstate.StageDone
			}
			delete(r.Stages, string(gui.PageFernwartung))
		})
		if e == nil || e.SupportThere != c.want || e.Page != c.page || !e.Last {
			t.Errorf("there %v, %v, she chose %s: %+v; want there %v, page %q", c.there, c.err, c.choice, e, c.want, c.page)
		}
	}
	// Her window in the Start menu noted a removal, however far page 9 had come. The start goes by it; once nothing is there
	// any more it writes the same into the record, and the note goes. While something is there, or the PC does not answer,
	// the note says it alone.
	state := filepath.Join(local, "JulesSolutions", "setup-state.json")
	note := filepath.Join(local, "JulesSolutions", "setup-state.support-removed.json")
	for _, m := range []string{"", setupstate.StagePartial, setupstate.StageWaiting, setupstate.StageDone} {
		for _, pc := range []struct {
			there bool
			err   error
		}{{true, nil}, {false, nil}, {false, errors.New("access denied")}} {
			there, lookErr = pc.there, pc.err
			still := pc.there || pc.err != nil
			record(d.Consent.Installer)
			if _, err := setupstate.Update(state, func(r *setupstate.Record) error { r.Stages[string(gui.PageFernwartung)] = m; return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := setupstate.NoteRemoval(state, time.Now()); err != nil {
				t.Fatal(err)
			}
			e = config().State.Earlier
			var file struct {
				Consent struct{ Support string }
				Stages  map[string]string
			}
			if b, err := os.ReadFile(state); err != nil || json.Unmarshal(b, &file) != nil {
				t.Fatalf("the record: %v", err)
			}
			_, nerr := os.Stat(note)
			want := setupstate.SupportNone
			if still {
				want = setupstate.SupportStanding
			}
			if e == nil || e.Support != setupstate.SupportNone || file.Consent.Support != want || (nerr == nil) != still || file.Stages[string(gui.PageFernwartung)] != m {
				t.Errorf("a noted removal, there %+v, page 9 %q: the start goes on with %+v, the record itself says %+v, a note is there %v", pc, m, e, file, nerr == nil)
			}
		}
	}
	// Node.js still waits for an administrator, and since page 9 set support access up she has removed it with something
	// that left no note. The start writes that down before «Weitermachen» plans anything. Whatever else the record and the
	// PC say, her yes stays.
	for _, c := range []struct {
		there      bool
		err        error
		mark, want string
	}{
		{false, nil, setupstate.StageDone, setupstate.SupportNone},
		{true, nil, setupstate.StageDone, setupstate.SupportOnRequest},
		{false, errors.New("access denied"), setupstate.StageDone, setupstate.SupportOnRequest},
		{false, nil, setupstate.StageWaiting, setupstate.SupportOnRequest},
		{false, nil, setupstate.StagePartial, setupstate.SupportOnRequest},
	} {
		there, lookErr = c.there, c.err
		e = mark(func(r *setupstate.Record) {
			r.Consent.Support = setupstate.SupportOnRequest
			r.Stages[string(gui.PageProgramme)] = setupstate.StageWaiting
			r.Stages[string(gui.PageFernwartung)] = c.mark
		})
		rec, err := setupstate.Read(filepath.Join(local, "JulesSolutions", "setup-state.json"))
		if err != nil {
			t.Fatal(err)
		}
		if e == nil || e.Page == "" || e.Support != c.want || rec.Consent.Support != c.want || rec.Stages[string(gui.PageFernwartung)] != c.mark {
			t.Errorf("there %v, %v, page 9 %s: the start goes on with %+v, and the record says %q, page 9 %s; want %q", c.there, c.err, c.mark, e,
				rec.Consent.Support, rec.Stages[string(gui.PageFernwartung)], c.want)
		}
	}
}
