package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gate/window"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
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

// "gate window" opens her Start-menu window, and its «Fernwartung entfernen»
// is internal/support's elevated removal, in the window's terms: a cancelled
// administrator prompt is a declined removal, a pending step a rest for the
// next boot, and a failure stays one.
func TestDispatchSubcommandWindow(t *testing.T) {
	oldMain, oldRemove := gateWindowMain, removeElevated
	t.Cleanup(func() { gateWindowMain, removeElevated = oldMain, oldRemove })
	state := filepath.Join(t.TempDir(), "setup-state.json") // never the record of whoever runs this
	t.Setenv(setupstate.EnvOverride, state)
	if _, err := setupstate.Update(state, func(r *setupstate.Record) error {
		r.Consent = setupstate.NewConsent(time.Now(), "cafe01", setupstate.SupportOnRequest, true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	choice := func() string {
		r, err := setupstate.Read(state)
		if err != nil || r.Consent == nil {
			t.Fatalf("the record: %+v, %v", r, err)
		}
		return r.Consent.Support
	}
	var remove window.RemoveFunc
	gateWindowMain = func(_ io.Writer, r window.RemoveFunc) int { remove = r; return 42 }
	var out, errb bytes.Buffer
	if code, handled := dispatchSubcommand([]string{"gate", "window"}, &out, &errb); !handled || code != 42 || remove == nil {
		t.Fatalf("gate window: handled %t code %d removal wired %t", handled, code, remove != nil)
	}

	// The lines of the removal are pinned in internal/support (TestFinishesAtBoot).
	var failed elevate.StepResult
	broken := errors.New("steps 7: x")
	for _, c := range []struct {
		name     string
		res      elevate.StepResult
		err      error
		atBoot   bool
		declined bool
		busy     bool
		ok       bool
	}{
		{"done", elevate.StepResult{Lines: []engine.Line{{Kind: "change"}, {Kind: "check"}}}, nil, false, false, false, true},
		{"a rest at the next boot", elevate.StepResult{Lines: []engine.Line{{Kind: "change"}, {Kind: "note", TextKey: "engine.support_entfernen.3.beim_neustart"}}}, nil, true, false, false, true},
		{"cancelled", failed, elevate.ErrCancelled, false, true, false, false},
		{"another run is at work", failed, elevate.ErrRunning, false, false, true, false},
		{"failed", failed, broken, false, false, false, false},
	} {
		if err := os.RemoveAll(strings.TrimSuffix(state, ".json") + ".support-removed.json"); err != nil {
			t.Fatal(err)
		}
		// That she does not want it any more is noted before the removal starts, and stays unless nothing ran.
		calls, during := 0, ""
		removeElevated = func(context.Context) (elevate.StepResult, error) {
			calls, during = calls+1, choice()
			return c.res, c.err
		}
		was := choice()
		atBoot, err := remove()
		after := setupstate.SupportNone
		if c.declined || c.busy {
			after = setupstate.SupportOnRequest
		}
		if was != setupstate.SupportOnRequest || during != setupstate.SupportNone || choice() != after {
			t.Errorf("%s: her choice was %q, %q while it ran, %q after it; want %q at the end", c.name, was, during, choice(), after)
		}
		if calls != 1 || atBoot != c.atBoot || (err == nil) != c.ok || errors.Is(err, window.ErrRemovalDeclined) != c.declined || errors.Is(err, window.ErrRemovalBusy) != c.busy {
			t.Errorf("%s: calls %d at boot %t err %v", c.name, calls, atBoot, err)
		}
		if c.err != nil && !c.declined && !c.busy && !errors.Is(err, c.err) {
			t.Errorf("%s: the cause is lost: %v", c.name, err)
		}
	}
}

// A record that cannot be read does not keep her from removing support access.
func TestRemovalWithoutARecord(t *testing.T) {
	old := removeElevated
	t.Cleanup(func() { removeElevated = old })
	removeElevated = func(context.Context) (elevate.StepResult, error) { return elevate.StepResult{}, elevate.ErrCancelled }
	state := filepath.Join(t.TempDir(), "setup-state.json")
	t.Setenv(setupstate.EnvOverride, state)
	if err := os.WriteFile(state, []byte("[1,2"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	if _, err := removeSupport(&errb); !errors.Is(err, window.ErrRemovalDeclined) || !strings.Contains(errb.String(), "her choice") {
		t.Errorf("%v, and it said %q; want the removal's own answer, and a line on the record", err, errb.String())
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
