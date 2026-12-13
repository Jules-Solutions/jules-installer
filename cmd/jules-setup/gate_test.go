package main

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

func TestDispatchSubcommandGate(t *testing.T) {
	var out, errb bytes.Buffer
	code, handled := dispatchSubcommand([]string{"gate"}, &out, &errb)
	if !handled || code != gate.ExitUsage || !strings.Contains(errb.String(), "usage: jules-installer gate") {
		t.Fatalf("gate without a command: handled %t code %d stderr %q", handled, code, errb.String())
	}
}

// Everything that is not a subcommand goes on to the installer's flags.
func TestDispatchSubcommandLeavesFlags(t *testing.T) {
	for _, args := range [][]string{nil, {"--tier", "1"}, {"--yes"}, {"-version"}, {"gateway"}} {
		var out, errb bytes.Buffer
		if _, handled := dispatchSubcommand(args, &out, &errb); handled {
			t.Errorf("dispatchSubcommand(%v) took arguments that belong to the installer", args)
		}
		if out.Len()+errb.Len() != 0 {
			t.Errorf("dispatchSubcommand(%v) printed output", args)
		}
	}
}

// "gate window" opens her Start-menu window. A test build has no window
// (it needs -tags desktop,production), so the window says so; without the
// route the gate would print its usage instead.
func TestDispatchSubcommandWindow(t *testing.T) {
	var out, errb bytes.Buffer
	code, handled := dispatchSubcommand([]string{"gate", "window"}, &out, &errb)
	if !handled || code != gate.ExitUnavailable || !strings.Contains(errb.String(), "gate window: "+gui.ErrNoWindow.Error()) {
		t.Fatalf("gate window: handled %t code %d stderr %q", handled, code, errb.String())
	}
}

// "gate helper" goes to her helper, which exists on Windows only; on
// Windows it would start her banner's windows, so this runs elsewhere.
func TestDispatchSubcommandHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows the helper starts its windows: internal/gate/helper tests them")
	}
	var out, errb bytes.Buffer
	code, handled := dispatchSubcommand([]string{"gate", "helper"}, &out, &errb)
	if !handled || code != gate.ExitUnavailable || !strings.Contains(errb.String(), "gate helper") {
		t.Fatalf("gate helper: handled %t code %d stderr %q", handled, code, errb.String())
	}
}
