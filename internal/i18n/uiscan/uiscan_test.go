package uiscan

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func isKey(s string) bool { return s == "willkommen.titel" }

// The deny side: an English literal in each kind of file is found.
func TestScanFindsTextOutsideCatalog(t *testing.T) {
	var got []Finding
	for _, name := range []string{"page.go.txt", "page.html", "page.js"} {
		p := filepath.Join("testdata", "dirty", name)
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		switch filepath.Ext(name) {
		case ".txt":
			f, err := ScanGo(p, src, isKey)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, f...)
		case ".html":
			f, err := ScanHTML(p, src)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, f...)
		case ".js":
			got = append(got, ScanJS(p, src)...)
		}
	}
	var texts []string
	for _, f := range got {
		texts = append(texts, f.Text)
	}
	sort.Strings(texts)
	want := []string{
		"Click here to continue",   // Go literal
		"Install now",              // HTML text node
		"Next",                     // Go literal, one capitalised word
		"Please wait",              // JS literal
		"Your settings were saved", // JS template literal
		"close the window",         // HTML title attribute
	}
	sort.Strings(want)
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("findings:\n got  %q\n want %q", texts, want)
	}
}

// The permit side: catalog keys, log and error strings, identifiers, struct
// tags, comments and markup without text are not findings.
func TestScanCleanFiles(t *testing.T) {
	for _, name := range []string{"page.go.txt", "page.html", "page.js"} {
		p := filepath.Join("testdata", "clean", name)
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var f []Finding
		switch filepath.Ext(name) {
		case ".txt":
			f, err = ScanGo(p, src, isKey)
		case ".html":
			f, err = ScanHTML(p, src)
		case ".js":
			f = ScanJS(p, src)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range f {
			t.Errorf("clean file flagged: %s", x)
		}
	}
}

// ScanDir reads .go, .html and .js files, and skips tests and testdata.
func TestScanDirWalk(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("ui.go", "package ui\nvar s = \"Hello there\"\n")
	write("ui_test.go", "package ui\nvar s2 = \"Ignored in tests\"\n")
	write("frontend/index.html", "<p>Visible words</p>")
	write("frontend/app.js", "const a = 'Shown to her';")
	write("frontend/notes.txt", "Not scanned at all")
	write("testdata/x.go", "package x\nvar s = \"Fixture text\"\n")
	got, err := ScanDir(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, f := range got {
		texts = append(texts, f.Text)
	}
	sort.Strings(texts)
	if strings.Join(texts, "|") != "Hello there|Shown to her|Visible words" {
		t.Errorf("ScanDir found %q", texts)
	}
}

func TestIsProse(t *testing.T) {
	for s, want := range map[string]bool{
		"Hallo Anna":      true,
		"Weiter":           true,
		"weiter":           false,
		"view":             false,
		"is-active":        false,
		"willkommen.titel": false,
		"%s: %v":           false,
		"OK":               false,
		"#page .title":     false,
	} {
		if got := IsProse(s); got != want {
			t.Errorf("IsProse(%q) = %v, want %v", s, got, want)
		}
	}
}
