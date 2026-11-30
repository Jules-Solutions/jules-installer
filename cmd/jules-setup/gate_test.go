package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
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
