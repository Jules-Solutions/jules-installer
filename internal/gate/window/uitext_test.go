package window

import (
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/i18n/uiscan"
)

// TestNoTextOutsideCatalog (REQ-GI-002): the window's Go code holds no visible
// text; everything she reads comes from the catalog. Log lines go through
// package log and errors, which the scanner leaves alone.
func TestNoTextOutsideCatalog(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	findings, err := uiscan.ScanDir(".", func(s string) bool { return cat.Has(i18n.Key(s)) })
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		t.Errorf("visible text outside the catalog: %s", f)
	}
	// Control: the scan read the window's files at all.
	files, err := uiscan.Files(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"window.go", "session.go"} {
		if !files[want] {
			t.Errorf("the scan did not read %s; it read %v", want, files)
		}
	}
}
