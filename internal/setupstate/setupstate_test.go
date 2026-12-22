package setupstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// engineRecord is the engine's part as Common.ps1 writes it (ConvertTo-Json -Depth 32 in Windows PowerShell 5.1),
// with values whose text a re-encode would change: a large number, an escaped character, nested objects and a list.
const engineRecord = `{
    "version":  1,
    "created":  "2026-12-13",
    "toolchainInstalled":  [
                               "Git.Git",
                               "astral-sh.uv"
                           ],
    "executionPolicy":  {
                            "before":  "Undefined",
                            "set":  "RemoteSigned"
                        },
    "size":  12345678901234567890,
    "note":  "a é b"
}`

func consentAt(t *testing.T) *Consent {
	t.Helper()
	return NewConsent(time.Date(2026, 12, 13, 9, 30, 0, 0, time.FixedZone("BKK", 7*3600)), "abc123", SupportOnRequest, true)
}

// members reads a file's top-level properties, in order, as their compacted values.
func members(t *testing.T, path string) ([]string, map[string]string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := parseObject(data)
	if err != nil {
		t.Fatalf("%s is not a JSON object: %v", path, err)
	}
	var names []string
	vals := map[string]string{}
	for _, m := range ms {
		names = append(names, m.name)
		var b bytes.Buffer
		if err := json.Compact(&b, m.raw); err != nil {
			t.Fatal(err)
		}
		vals[m.name] = b.String()
	}
	return names, vals
}

// The program sets its three keys and keeps every property of the engine's record: the same value text, in the
// same place (contracts section 5: "keeps every other property as it found it").
func TestUpdateKeepsTheEnginesProperties(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-state.json")
	if err := os.WriteFile(p, []byte(engineRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	wantNames, wantVals := members(t, p)
	_, err := Update(p, func(r *Record) error {
		r.Installer = "1.0.0+abc1234"
		r.Consent = consentAt(t)
		r.Stages["anmelden"], r.Stages["pruefen"], r.Stages["einverstanden"] = StageDone, StageDone, StageDone
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	names, vals := members(t, p)
	if len(names) != len(wantNames)+3 {
		t.Fatalf("properties %v; want the engine's %v and the program's three", names, wantNames)
	}
	for i, n := range wantNames {
		if names[i] != n || vals[n] != wantVals[n] {
			t.Errorf("property %d: %s = %s; want %s = %s, as the engine wrote it", i, names[i], vals[names[i]], n, wantVals[n])
		}
	}
	if got := names[len(wantNames):]; strings.Join(got, ",") != "installer,consent,stages" {
		t.Errorf("the program's keys %v", got)
	}
	if vals["consent"] != `{"at":"2026-12-13T02:30:00Z","catalog":"abc123","support":"auf-anfrage","leaves_pc_shown":true}` {
		t.Errorf("consent %s", vals["consent"])
	}
	if vals["stages"] != `{"anmelden":"done","einverstanden":"done","pruefen":"done"}` || vals["installer"] != `"1.0.0+abc1234"` {
		t.Errorf("stages %s, installer %s", vals["stages"], vals["installer"])
	}
}

// A later write between stages adds a stage and keeps her consent as it was, its text untouched.
func TestUpdateMergesStagesAndKeepsConsent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-state.json")
	pwsh7 := `{"version":1,"consent":{"at":"2026-12-13T09:30:00.0000000+07:00","catalog":"abc123","support":"staendig","leaves_pc_shown":true},"stages":{"pruefen":"done"}}`
	if err := os.WriteFile(p, []byte(pwsh7), 0o644); err != nil {
		t.Fatal(err)
	}
	var seen time.Time
	_, err := Update(p, func(r *Record) error {
		if r.Consent == nil {
			return errors.New("no consent read")
		}
		var err error
		if seen, err = r.Consent.Time(); err != nil {
			return err
		}
		r.Stages["programme"] = StagePartial
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !seen.Equal(time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC)) {
		t.Errorf("consent time read as %v; any RFC 3339 form must be accepted", seen)
	}
	_, vals := members(t, p)
	if vals["consent"] != `{"at":"2026-12-13T09:30:00.0000000+07:00","catalog":"abc123","support":"staendig","leaves_pc_shown":true}` {
		t.Errorf("consent rewritten: %s", vals["consent"])
	}
	if vals["stages"] != `{"programme":"partial","pruefen":"done"}` { // the program writes its stages sorted by name
		t.Errorf("stages %s", vals["stages"])
	}
}

// What f empties leaves the file: her consent and the marks after a full «Rückgängig machen». The engine's properties
// and an unreadable consent f never saw stay.
func TestUpdateTakesOutWhatIsEmptied(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-state.json")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	clear := func(r *Record) error {
		r.Consent, r.Stages = nil, map[string]string{}
		return nil
	}
	write(`{"version":1,"toolchainInstalled":["Git.Git"],"installer":"1.0.0+a","consent":{"at":"2026-12-13T09:30:00Z","catalog":"abc","support":"nicht","leaves_pc_shown":true},"stages":{"programme":"done"}}`)
	if _, err := Update(p, clear); err != nil {
		t.Fatal(err)
	}
	names, vals := members(t, p)
	if !slices.Equal(names, []string{"version", "toolchainInstalled", "installer"}) || vals["toolchainInstalled"] != `["Git.Git"]` {
		t.Errorf("left: %v", vals)
	}
	write(`{"version":1,"consent":"torn"}`)
	if _, err := Update(p, clear); err != nil {
		t.Fatal(err)
	}
	if _, vals := members(t, p); vals["consent"] != `"torn"` {
		t.Errorf("a consent nobody could read went: %v", vals)
	}
}

// The write is atomic: when writing the new bytes fails part way, the record on disk is the old one, whole, and no
// temp file is left in the folder.
func TestUpdateIsAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "setup-state.json")
	if err := os.WriteFile(p, []byte(engineRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	old := writeData
	writeData = func(w io.Writer, b []byte) error {
		if _, err := w.Write(b[:len(b)/2]); err != nil {
			return err
		}
		return errors.New("disk full")
	}
	t.Cleanup(func() { writeData = old })
	_, err := Update(p, func(r *Record) error { r.Consent = consentAt(t); return nil })
	if err == nil {
		t.Fatal("a failed write returned no error")
	}
	got, rerr := os.ReadFile(p)
	if rerr != nil || string(got) != engineRecord {
		t.Errorf("after a failed write the record is %q (err %v); want the old one, whole", got, rerr)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("folder holds %v; want only the record", names)
	}
}

// A record that is not a JSON object is moved aside, never deleted, and a fresh one carries the consent.
func TestUpdateMovesAnUnreadableRecordAside(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "setup-state.json")
	torn := []byte(`{"version": 1, "toolchainInst`)
	if err := os.WriteFile(p, torn, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Update(p, func(r *Record) error { r.Consent = consentAt(t); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if res.MovedAside == "" || filepath.Dir(res.MovedAside) != dir {
		t.Fatalf("moved aside to %q; want a file beside the record", res.MovedAside)
	}
	if b, err := os.ReadFile(res.MovedAside); err != nil || !bytes.Equal(b, torn) {
		t.Errorf("the unreadable record was not kept: %q, %v", b, err)
	}
	if names, _ := members(t, p); strings.Join(names, ",") != "consent" {
		t.Errorf("fresh record holds %v", names)
	}
}

// A missing record (no engine run yet) is created with the program's keys only.
func TestUpdateCreatesTheRecord(t *testing.T) {
	p := filepath.Join(t.TempDir(), "JulesSolutions", "setup-state.json")
	if _, err := Update(p, func(r *Record) error { r.Installer = "dev+none"; return nil }); err != nil {
		t.Fatal(err)
	}
	if names, vals := members(t, p); strings.Join(names, ",") != "installer" || vals["installer"] != `"dev+none"` {
		t.Errorf("record %v %v", names, vals)
	}
}

// The consent page's three choices only, an RFC 3339 time and a catalog version; anything else is refused and
// nothing is written.
func TestUpdateRefusesABadConsent(t *testing.T) {
	for _, c := range []*Consent{
		{At: "13.12.2026 09:30", Catalog: "abc", Support: SupportNone},
		{At: "2026-12-13T09:30:00Z", Catalog: "abc", Support: "immer"},
		{At: "2026-12-13T09:30:00Z", Catalog: "", Support: SupportNone},
	} {
		p := filepath.Join(t.TempDir(), "setup-state.json")
		if _, err := Update(p, func(r *Record) error { r.Consent = c; return nil }); err == nil {
			t.Errorf("%+v accepted", *c)
		}
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%+v: a record was written", *c)
		}
	}
}

// JULES_SETUP_STATE overrides the path; without it the record is in %LOCALAPPDATA%\JulesSolutions.
func TestPath(t *testing.T) {
	t.Setenv(EnvOverride, "")
	t.Setenv("LOCALAPPDATA", filepath.Join("X", "AppData", "Local"))
	if p, err := Path(); err != nil || p != filepath.Join("X", "AppData", "Local", "JulesSolutions", "setup-state.json") {
		t.Errorf("default path %q, %v", p, err)
	}
	t.Setenv(EnvOverride, filepath.Join("T", "state.json"))
	if p, err := Path(); err != nil || p != filepath.Join("T", "state.json") {
		t.Errorf("override %q, %v", p, err)
	}
}

// The temp file of an atomic write sits in the record's own folder, so the rename is a rename on one volume and
// never a copy that a crash could tear (contracts section 5; #18 review, note 7a).
func TestUpdateWritesItsTempFileBesideTheRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "JulesSolutions", "setup-state.json")
	old := writeData
	var temp string
	writeData = func(w io.Writer, data []byte) error {
		if f, ok := w.(*os.File); ok {
			temp = f.Name()
		}
		return old(w, data)
	}
	defer func() { writeData = old }()
	if _, err := Update(path, func(r *Record) error { r.Installer = "1.0.0+abc"; return nil }); err != nil {
		t.Fatal(err)
	}
	if temp == "" || filepath.Dir(temp) != filepath.Dir(path) {
		t.Errorf("the temp file was %q; want it in %s", temp, filepath.Dir(path))
	}
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Errorf("the temp file is still there: %v", err)
	}
}
