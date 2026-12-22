package runlog

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every shape of a secret is masked; what a secret is not (a ${VAR} reference, an op:// reference, a plain word)
// stays readable.
func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		"key dck_live_ABCdef123_x-y in a line":               "key dck_*** in a line",
		"token gho_0123456789abcdefABCDEF here":              "token gho_*** here",
		"pat github_pat_11ABCDEFG0_abcdefghijk":              "pat github_pat_***",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.e30.sig": "Authorization: Bearer ***",
		`"X-API-Key": "dck_x"`:                               `"X-API-Key": "***"`,
		"X-API-Key: abcdef0123456789":                        "X-API-Key: ***",
		`'X-API-Key' = '${JULES_API_KEY}'`:                   `'X-API-Key' = '${JULES_API_KEY}'`,
		"PlatformKeyRef op://abc/def/ghi":                    "PlatformKeyRef op://abc/def/ghi",
		"engine: step 45 ended with 0":                       "engine: step 45 ended with 0",
	} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

// A secret split over two writes is masked whole: the writer waits for the line's end.
func TestWriterMasksASplitLine(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	for _, part := range []string{"the key dck_live_", "ABCdef123\nnext line\r\n", "no end"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(buf.String(), "ABCdef123") {
		t.Errorf("the split key reached the log: %q", buf.String())
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if want := "the key dck_***\nnext line\nno end\n"; buf.String() != want {
		t.Errorf("log %q, want %q", buf.String(), want)
	}
}

// The log file sits in the folder given, named by the run's UTC start, and holds the masked lines.
func TestOpen(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 13, 21, 42, 5, 0, time.FixedZone("BKK", 7*3600))
	f, err := Open(dir, at)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "log-20261213T144205Z.txt"); f.Path() != want {
		t.Errorf("path %s, want %s", f.Path(), want)
	}
	if _, err := f.Write([]byte("X-API-Key: dck_abc\nlast")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(f.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "X-API-Key: ***\nlast\n" {
		t.Errorf("file %q", b)
	}
}

// A line in UTF-16 is masked like any other.
func TestMaskUTF16(t *testing.T) {
	var line []byte
	for _, c := range []byte("X-API-Key: dck_0123456789abcdef\r\n") {
		line = append(line, c, 0)
	}
	var out strings.Builder
	w := NewWriter(&out)
	if _, err := w.Write(line); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(strings.ReplaceAll(got, "\x00", ""), "0123456789") || !strings.Contains(got, "X-API-Key: ***") {
		t.Errorf("logged %q", got)
	}
}

// Ten logs stay, the newest; no other file is touched.
func TestOpenKeepsTenLogs(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "log-of-hers.txt")
	if err := os.WriteFile(other, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for i := range 13 {
		f, err := Open(dir, at.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := filepath.Glob(filepath.Join(dir, "log-2026*.txt"))
	if err != nil || len(logs) != 10 || filepath.Base(logs[0]) != Name(at.Add(3*time.Hour)) || filepath.Base(logs[9]) != Name(at.Add(12*time.Hour)) {
		t.Errorf("logs %v, %v; want the last ten", logs, err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("another file went: %v", err)
	}
}

func TestDir(t *testing.T) {
	t.Setenv("LOCALAPPDATA", `C:\Users\anna\AppData\Local`)
	d, err := Dir()
	if err != nil || d != filepath.Join(`C:\Users\anna\AppData\Local`, "JulesSolutions", "installer") {
		t.Errorf("Dir %q, %v", d, err)
	}
	t.Setenv("LOCALAPPDATA", "")
	if _, err := Dir(); err == nil {
		t.Error("no LOCALAPPDATA: no error")
	}
}
