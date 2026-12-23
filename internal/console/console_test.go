package console

import (
	"errors"
	"slices"
	"testing"
)

// fakeSystem records what setup asked of the operating system.
type fakeSystem struct {
	hasConsole bool
	alone      bool            // the only process on its console
	parent     bool            // a parent console to attach to
	usable     map[Stream]bool // streams already open (redirected)
	reopenErr  error
	calls      []string
	reopened   []Stream
}

func (f *fakeSystem) HasConsole() bool { f.calls = append(f.calls, "has"); return f.hasConsole }
func (f *fakeSystem) Alone() bool      { f.calls = append(f.calls, "alone"); return f.alone }
func (f *fakeSystem) Free() bool       { f.calls = append(f.calls, "free"); return true }
func (f *fakeSystem) AttachParent() bool {
	f.calls = append(f.calls, "attach")
	return f.parent
}
func (f *fakeSystem) Alloc() bool          { f.calls = append(f.calls, "alloc"); return true }
func (f *fakeSystem) Usable(s Stream) bool { return f.usable[s] }
func (f *fakeSystem) Reopen(s Stream) error {
	if f.reopenErr != nil {
		return f.reopenErr
	}
	f.reopened = append(f.reopened, s)
	return nil
}

// The console each verb gets in the console-subsystem release (#12 review,
// finding 9, and the #20 review's measurement): a console the program shares
// with its terminal is kept, so the terminal waits for it and shows its
// output; a console Windows opened for it alone (a double-click, a Start-menu
// entry, a scheduled start) is freed before the window opens, except by the
// terminal installer, which draws in it. Started without a console, a verb
// that prints attaches to its terminal's when there is one and never opens
// one; the installer opens one. A redirected stream is kept, and only the
// installer takes the console's input.
func TestSetup(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         Mode
		sys          fakeSystem
		wantCalls    []string
		wantReopened []Stream
		freed        bool
		attached     bool
		opened       bool
	}{
		{"the window from a terminal", None, fakeSystem{hasConsole: true}, []string{"has", "alone"}, nil, false, false, false},
		{"the window by a double-click or the Start menu", None, fakeSystem{hasConsole: true, alone: true},
			[]string{"has", "alone", "free"}, nil, true, false, false},
		{"a verb from a terminal", Attach, fakeSystem{hasConsole: true}, []string{"has", "alone"}, nil, false, false, false},
		{"a verb Windows opened a console for (the gate service, the elevated phase)", Attach, fakeSystem{hasConsole: true, alone: true},
			[]string{"has", "alone", "free"}, nil, true, false, false},
		{"the installer from a terminal", Own, fakeSystem{hasConsole: true}, []string{"has"}, nil, false, false, false},
		{"the installer by a double-click: it draws in that console", Own, fakeSystem{hasConsole: true, alone: true},
			[]string{"has"}, nil, false, false, false},
		{"the window, started detached", None, fakeSystem{parent: true}, []string{"has"}, nil, false, false, false},
		{"a verb started detached from a terminal", Attach, fakeSystem{parent: true},
			[]string{"has", "attach"}, []Stream{Stdout, Stderr}, false, true, false},
		{"a verb started detached, output redirected", Attach, fakeSystem{parent: true, usable: map[Stream]bool{Stdout: true}},
			[]string{"has", "attach"}, []Stream{Stderr}, false, true, false},
		{"a verb started detached, no terminal", Attach, fakeSystem{},
			[]string{"has", "attach"}, nil, false, false, false},
		{"the installer started detached from a terminal", Own, fakeSystem{parent: true},
			[]string{"has", "attach"}, []Stream{Stdin, Stdout, Stderr}, false, true, false},
		{"the installer started detached, no terminal", Own, fakeSystem{},
			[]string{"has", "attach", "alloc"}, []Stream{Stdin, Stdout, Stderr}, false, false, true},
	} {
		sys := tc.sys
		r, err := setup(&sys, tc.mode)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !slices.Equal(sys.calls, tc.wantCalls) || !slices.Equal(sys.reopened, tc.wantReopened) ||
			r.Freed != tc.freed || r.Attached != tc.attached || r.Opened != tc.opened || !slices.Equal(r.Reopened, tc.wantReopened) {
			t.Errorf("%s: calls %v, reopened %v, result %+v; want calls %v, reopened %v, freed %v, attached %v, opened %v",
				tc.name, sys.calls, sys.reopened, r, tc.wantCalls, tc.wantReopened, tc.freed, tc.attached, tc.opened)
		}
	}
	boom := errors.New("no CONOUT$")
	if _, err := setup(&fakeSystem{parent: true, reopenErr: boom}, Attach); !errors.Is(err, boom) {
		t.Errorf("a failed reopen: err %v, want it returned", err)
	}
}
