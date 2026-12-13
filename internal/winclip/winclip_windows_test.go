//go:build windows

package winclip

import (
	"os"
	"testing"
)

var (
	procCountClipboardFormats = user32.NewProc("CountClipboardFormats")
)

// Empty leaves the clipboard with no format at all. It runs on the CI runner
// only: on a developer's PC it would empty their clipboard.
func TestEmptyLeavesNothing(t *testing.T) {
	if os.Getenv("CI") != "true" {
		t.Skip("empties the clipboard: runs on CI only")
	}
	if err := Empty(); err != nil {
		t.Skipf("could not check: %v (no clipboard on this runner)", err)
	}
	if n, _, _ := procCountClipboardFormats.Call(); n != 0 {
		t.Errorf("the clipboard holds %d formats after Empty; want none", n)
	}
}
