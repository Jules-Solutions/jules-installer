package helper

import (
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/i18n/uiscan"
)

// notShown are literals the scanner reads as prose that she never reads: the
// font family the banner and the notice draw with.
var notShown = map[string]bool{"Segoe UI": true}

// TestNoTextOutsideCatalog (REQ-GI-002): the helper's Go code holds no visible
// text (the Windows files are scanned on every system); everything she reads
// comes from the catalog. Log lines go through package log and errors, which
// the scanner leaves alone.
func TestNoTextOutsideCatalog(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	findings, err := uiscan.ScanDir(".", func(s string) bool { return cat.Has(i18n.Key(s)) || notShown[s] })
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		t.Errorf("visible text outside the catalog: %s", f)
	}
	// Control: the scan read the helper's files, the Windows ones included.
	files, err := uiscan.Files(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"view.go", "loop.go", "display_windows.go", "main_windows.go", "win32_windows.go"} {
		if !files[want] {
			t.Errorf("the scan did not read %s; it read %v", want, files)
		}
	}
}
