package setupstate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Her Start-menu window notes a removal, and Read says «nicht einrichten» from then on: also when the engine writes the
// record back as it had read it before, which is why the note is a file of its own. A removal that did not run is taken
// back; a later consent counts, and makes the note go.
func TestNoteRemoval(t *testing.T) {
	yes := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "setup-state.json")
	note := filepath.Join(filepath.Dir(path), "setup-state.support-removed.json")
	consent := func(at time.Time, choice string) {
		t.Helper()
		if _, err := Update(path, func(r *Record) error { r.Consent = NewConsent(at, "cafe01", choice, true); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(at time.Time) func() error {
		t.Helper()
		takeBack, err := NoteRemoval(path, at)
		if err != nil {
			t.Fatal(err)
		}
		return takeBack
	}
	check := func(when, want string, noted bool) {
		t.Helper()
		r, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		_, serr := os.Stat(note)
		if r.Consent == nil || r.Consent.Support != want || (serr == nil) != noted {
			t.Errorf("%s: consent %+v, a note %v; want %s, %v", when, r.Consent, serr == nil, want, noted)
		}
	}
	if err := os.WriteFile(path, []byte(engineRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	consent(yes, SupportOnRequest)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	takeBack := remove(yes.Add(time.Minute))
	check("noted", SupportNone, true)
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("the note changed the record (%v)", err)
	}
	if err := os.WriteFile(path, before, 0o644); err != nil { // the engine's step ends
		t.Fatal(err)
	}
	check("the engine wrote the record", SupportNone, true)
	if _, err := Update(path, func(r *Record) error { r.Stages["claude"] = StageDone; return nil }); err != nil {
		t.Fatal(err)
	}
	check("the program marked a page", SupportNone, true)

	second := remove(yes.Add(2 * time.Minute)) // nothing to note: she does not want it already
	if err := second(); err != nil {
		t.Fatal(err)
	}
	check("a second removal taken back", SupportNone, true)
	if err := takeBack(); err != nil {
		t.Fatal(err)
	}
	check("taken back", SupportOnRequest, false)

	remove(yes.Add(3 * time.Minute))
	consent(yes.Add(4*time.Minute), SupportStanding)
	check("a later consent", SupportStanding, false)
	old := remove(yes.Add(time.Minute)) // a clock set back: her newer yes stands
	check("a note before her consent", SupportStanding, true)
	if err := old(); err != nil {
		t.Fatal(err)
	}

	takeBack = remove(yes.Add(5 * time.Minute))
	if _, err := Update(path, func(r *Record) error { r.Consent.Support = SupportNone; return nil }); err != nil { // the installer
		t.Fatal(err)
	}
	check("the record says it itself", SupportNone, false)
	if err := takeBack(); err != nil {
		t.Errorf("taken back after the installer took it over: %v", err)
	}
	check("taken back too late", SupportNone, false)
	consent(yes.Add(6*time.Minute), SupportOnRequest)

	remove(yes.Add(7 * time.Minute))
	if _, err := Update(path, func(r *Record) error { r.Consent = nil; return nil }); err != nil { // «Rückgängig machen»
		t.Fatal(err)
	}
	if _, err := os.Stat(note); err == nil {
		t.Error("the note outlives her consent")
	}
}

// Her window may write its note at any moment, also between Update's look and its clean-up. So where Update found no note
// it takes none away; an older one goes, and one that does not read.
func TestUpdateTakesOnlyANoteItHasRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup-state.json")
	yes := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	taken := 0
	removeFile = func(p string) error { taken++; return os.Remove(p) }
	t.Cleanup(func() { removeFile = os.Remove })
	mark := func() {
		t.Helper()
		if _, err := Update(path, func(r *Record) error { r.Stages["claude"] = StageDone; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Update(path, func(r *Record) error { r.Consent = NewConsent(yes, "cafe01", SupportOnRequest, true); return nil }); err != nil {
		t.Fatal(err)
	}
	mark()
	if taken != 0 {
		t.Error("there was no note, and Update took one away: hers, if her window writes it just then")
	}
	for name, write := range map[string]func() error{
		"an older one":           func() error { _, err := NoteRemoval(path, yes.Add(-time.Minute)); return err },
		"one that does not read": func() error { return os.WriteFile(removalPath(path), []byte("{"), 0o644) },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
		mark()
		if _, err := os.Stat(removalPath(path)); err == nil {
			t.Errorf("%s is still there", name)
		}
	}
	if taken != 2 {
		t.Errorf("%d notes taken away, want 2", taken)
	}
}

// Where nothing says that she chose support access, no file is made, and no folder.
func TestNoteRemovalWithoutAConsent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "JulesSolutions")
	path := filepath.Join(dir, "setup-state.json")
	takeBack, err := NoteRemoval(path, time.Now())
	if err != nil || takeBack() != nil {
		t.Fatalf("no record: %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a folder was made")
	}
	if _, err := Update(path, func(r *Record) error { r.Consent = NewConsent(time.Now(), "cafe01", SupportNone, true); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := NoteRemoval(path, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if fs, err := os.ReadDir(dir); err != nil || len(fs) != 1 {
		t.Errorf("files %v (%v), want the record alone", fs, err)
	}
	if err := os.WriteFile(path, []byte("[1,2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if takeBack, err := NoteRemoval(path, time.Now()); err == nil || takeBack() != nil {
		t.Errorf("a record that does not read: %v", err)
	}
}

// A note that does not read says nothing: her consent stands.
func TestNoteThatDoesNotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup-state.json")
	for _, text := range []string{"", "{", `{"at":"yesterday"}`, `{"at":7}`, `[]`} {
		if _, err := Update(path, func(r *Record) error { r.Consent = consentAt(t); return nil }); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(removalPath(path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if r, err := Read(path); err != nil || r.Consent == nil || r.Consent.Support != SupportOnRequest {
			t.Errorf("note %q: %+v, %v", text, r.Consent, err)
		}
	}
}
