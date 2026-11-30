package gui

import (
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/i18n/uiscan"
)

// TestNoTextOutsideCatalog (REQ-GI-002): the window's Go code and its web page
// (index.html, app.js) hold no visible text; everything she reads comes from
// the catalog. The scanner's own deny tests are in internal/i18n/uiscan.
func TestNoTextOutsideCatalog(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	isKey := func(s string) bool { return cat.Has(i18n.Key(s)) }
	findings, err := uiscan.ScanDir(".", isKey)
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
	for _, want := range []string{"pages.go", "controller.go", "frontend/index.html", "frontend/app.js"} {
		if !files[want] {
			t.Errorf("the scan did not read %s; it read %v", want, files)
		}
	}
}
