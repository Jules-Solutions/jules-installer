package gate

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestStoreRoundTrip(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "state.json")}
	if _, err := s.Load(); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("missing file: %v, want ErrNoRecord", err)
	}
	c := core(ModeAufAnfrage, true, false)
	c, _ = run(t, c,
		Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")},
		Event{Kind: EvSessionEnded, At: at(20), Conn: conn("a")},
		Event{Kind: EvSessionStarted, At: at(30), Conn: conn("b")})
	c.Rec.Drift = []Drift{{Field: "rule_remote", Want: "a", Got: "b"}}
	if err := s.Save(c.Rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normTimes(got), normTimes(c.Rec)) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, c.Rec)
	}
	// No temp file is left behind.
	entries, _ := os.ReadDir(filepath.Dir(s.Path))
	if len(entries) != 1 {
		t.Fatalf("directory holds %d files, want only the record", len(entries))
	}
}

// normTimes drops monotonic clock readings so DeepEqual compares instants.
func normTimes(r Record) Record {
	r = r.clone()
	fix := func(v *Visit) {
		v.From, v.To = v.From.Round(0), v.To.Round(0)
		for i := range v.Conns {
			v.Conns[i].From, v.Conns[i].To = v.Conns[i].From.Round(0), v.Conns[i].To.Round(0)
		}
	}
	if r.Visit != nil {
		fix(r.Visit)
	}
	for i := range r.History {
		fix(&r.History[i])
	}
	return r
}

func TestStoreRefusesBadRecords(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"garbage":       "not json",
		"wrong version": `{"v":9,"mode":"auf-anfrage","history":[]}`,
		"unknown mode":  `{"v":1,"mode":"immer","history":[]}`,
	} {
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := (Store{Path: p}).Load(); err == nil || errors.Is(err, ErrNoRecord) {
			t.Errorf("%s: Load error %v, want a refusal", name, err)
		}
	}
}

// On Windows a reader holding the record open makes the rename fail for a
// moment: Save retries, and gives up with the error after its attempts.
func TestStoreRetriesReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	fails := 3
	calls := 0
	s := Store{
		Path:  path,
		sleep: func(time.Duration) {},
		replace: func(tmp, p string) error {
			calls++
			if calls <= fails {
				return errors.New("Access is denied.")
			}
			return os.Rename(tmp, p)
		},
	}
	if err := s.Save(Record{Mode: ModeAufAnfrage}); err != nil {
		t.Fatalf("Save after %d transient failures: %v", fails, err)
	}
	if calls != fails+1 {
		t.Fatalf("replace called %d times, want %d", calls, fails+1)
	}

	calls = 0
	s.replace = func(string, string) error { calls++; return errors.New("Access is denied.") }
	if err := s.Save(Record{Mode: ModeAufAnfrage}); err == nil {
		t.Fatal("Save reported success while every rename failed")
	}
	if calls != replaceAttempts {
		t.Fatalf("replace called %d times, want %d", calls, replaceAttempts)
	}
}
