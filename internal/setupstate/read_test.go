package setupstate

import (
	"os"
	"path/filepath"
	"testing"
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
