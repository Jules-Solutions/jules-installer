package console

import (
	"errors"
	"slices"
	"testing"
)

// fakeSystem records what setup asked of the operating system.
type fakeSystem struct {
	hasConsole bool
	parent     bool            // a parent console to attach to
	usable     map[Stream]bool // streams already open (redirected)
	reopenErr  error
	calls      []string
	reopened   []Stream
}

func (f *fakeSystem) HasConsole() bool { f.calls = append(f.calls, "has"); return f.hasConsole }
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

// The console each verb gets in the GUI-subsystem release (#12 review,
// finding 9): the window none; a verb that prints its terminal's console
// when there is one, and never a new one; the terminal installer its
// terminal's console or one of its own. A redirected stream is kept, and only
// the installer takes the console's input.
func TestSetup(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         Mode
		sys          fakeSystem
		wantCalls    []string
		wantReopened []Stream
		attached     bool
		opened       bool
	}{
		{"the window", None, fakeSystem{parent: true}, nil, nil, false, false},
		{"a console build", Attach, fakeSystem{hasConsole: true, parent: true}, []string{"has"}, nil, false, false},
		{"a verb from a terminal", Attach, fakeSystem{parent: true},
			[]string{"has", "attach"}, []Stream{Stdout, Stderr}, true, false},
		{"a verb from a terminal, output redirected", Attach, fakeSystem{parent: true, usable: map[Stream]bool{Stdout: true}},
			[]string{"has", "attach"}, []Stream{Stderr}, true, false},
		{"a verb without a terminal (the gate service, the elevated phase)", Attach, fakeSystem{},
			[]string{"has", "attach"}, nil, false, false},
		{"the installer from a terminal", Own, fakeSystem{parent: true},
			[]string{"has", "attach"}, []Stream{Stdin, Stdout, Stderr}, true, false},
		{"the installer by a double-click", Own, fakeSystem{},
			[]string{"has", "attach", "alloc"}, []Stream{Stdin, Stdout, Stderr}, false, true},
	} {
		sys := tc.sys
		r, err := setup(&sys, tc.mode)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !slices.Equal(sys.calls, tc.wantCalls) || !slices.Equal(sys.reopened, tc.wantReopened) ||
			r.Attached != tc.attached || r.Opened != tc.opened || !slices.Equal(r.Reopened, tc.wantReopened) {
			t.Errorf("%s: calls %v, reopened %v, result %+v; want calls %v, reopened %v, attached %v, opened %v",
				tc.name, sys.calls, sys.reopened, r, tc.wantCalls, tc.wantReopened, tc.attached, tc.opened)
		}
	}
	boom := errors.New("no CONOUT$")
	if _, err := setup(&fakeSystem{parent: true, reopenErr: boom}, Attach); !errors.Is(err, boom) {
		t.Errorf("a failed reopen: err %v, want it returned", err)
	}
}
