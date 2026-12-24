package setupstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Read gives the program's keys of a record the engine and the program wrote, and writes nothing: the file keeps
// its bytes. A missing file is an empty record; a file that is not a JSON object is an error and stays as it is.
func TestReadLeavesTheRecord(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-state.json")
	if err := os.WriteFile(p, []byte(engineRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(p, func(r *Record) error {
		r.Installer, r.Consent = "1.0.0+abc", consentAt(t)
		r.Stages["einverstanden"], r.Stages["programme"] = StageDone, StagePartial
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Installer != "1.0.0+abc" || r.Consent == nil || r.Consent.Support != SupportOnRequest ||
		r.Stages["einverstanden"] != StageDone || r.Stages["programme"] != StagePartial {
		t.Errorf("read %+v (consent %+v)", r, r.Consent)
	}
	after, err := os.ReadFile(p)
	if err != nil || string(after) != string(before) {
		t.Errorf("Read changed the record (%v)", err)
	}

	missing, err := Read(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || missing.Consent != nil || len(missing.Stages) != 0 || missing.Stages == nil {
		t.Errorf("missing file: %+v, %v; want an empty record with a stages map", missing, err)
	}
	bad := filepath.Join(t.TempDir(), "setup-state.json")
	if err := os.WriteFile(bad, []byte("[1,2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bad); err == nil {
		t.Error("a record that is not a JSON object read without an error")
	}
	if b, _ := os.ReadFile(bad); string(b) != "[1,2" {
		t.Error("Read moved or changed an unreadable record")
	}
}

// A consent of the wrong shape reads as none: a resumed run never starts on a consent the page did not record.
func TestReadRefusesAMalformedConsent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-state.json")
	rec := `{"consent":{"at":"yesterday","catalog":"abc","support":"auf-anfrage","leaves_pc_shown":true},"stages":{"einverstanden":"done"}}`
	if err := os.WriteFile(p, []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Consent != nil {
		t.Errorf("consent %+v read from a time that is not RFC 3339", r.Consent)
	}
	if r.Stages["einverstanden"] != StageDone {
		t.Errorf("stages %v", r.Stages)
	}
}

// An undo that began stands in the record as a key of its own with its time, every other write keeps it, and only a
// write that takes it out ends it. Whatever another version may have put there, an undo was begun.
func TestUndoMark(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-state.json")
	if err := os.WriteFile(p, []byte(engineRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.FixedZone("BKK", 7*3600))
	update := func(f func(r *Record)) string {
		t.Helper()
		if _, err := Update(p, func(r *Record) error { f(r); return nil }); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := update(func(r *Record) { r.Stages["programme"] = StageDone }); strings.Contains(got, `"undo"`) {
		t.Errorf("an undo nobody began: %s", got)
	}
	update(func(r *Record) { r.Undo = NewUndo(at) })
	update(func(r *Record) { r.Stages["profil"] = StageDone })
	r, err := Read(p)
	if err != nil || r.Undo == nil || r.Undo.Started != "2026-12-24T02:30:00Z" || !r.Undo.Time().Equal(at) || r.Stages["profil"] != StageDone {
		t.Fatalf("read %+v (undo %+v), %v", r, r.Undo, err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal([]byte(update(func(r *Record) { r.Undo = nil })), &file); err != nil || file["undo"] != nil || file["stages"] == nil {
		t.Errorf("after the undo's end: %v, %v", file, err)
	}
	for _, other := range []string{`"started"`, `{"started":"gestern"}`, `{"began":"2026-12-24T02:30:00Z"}`, `null`, `7`} {
		if err := os.WriteFile(p, []byte(`{"version":1,"undo":`+other+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if r, err := Read(p); err != nil || r.Undo == nil || !r.Undo.Time().IsZero() {
			t.Errorf("undo %s: read %+v, %v; want an undo without a time", other, r.Undo, err)
		}
	}
}
