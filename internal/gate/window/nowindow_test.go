//go:build !(windows && production)

package window

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

// Without the window build, "gate window" says so and exits unavailable. In
// a window build Main would open her real window and wait for her to close
// it, so this file is not in that build.
func TestMainWithoutTheWindow(t *testing.T) {
	var errb bytes.Buffer
	if code := Main(&errb, nil); code != gate.ExitUnavailable || !strings.Contains(errb.String(), "gate window: "+gui.ErrNoWindow.Error()) {
		t.Fatalf("Main = %d, stderr %q", code, errb.String())
	}
}
