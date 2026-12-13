// Package console gives the Windows release binary a console where a verb
// needs one.
//
// The Windows release is a GUI-subsystem program (-H windowsgui): a
// double-click on it, or the Start-menu entry that opens the window, opens
// no console window. Windows then gives the program no console of its own,
// so a verb that prints (the gate's status, --yes, --version) would print
// nowhere. Setup attaches such a verb to the console of the terminal it was
// started from, when there is one, and only then. The terminal installer
// (the default until the window is) gets a console of its own when it has
// none to attach to, so a double-click still shows it. A stream already
// redirected (to a file or a pipe) is kept as it is.
//
// The trade-off of a GUI-subsystem program: a terminal does not wait for it.
// Its prompt returns at once, and the verb's output follows below it.
package console

import (
	"log"
	"os"
)

// Mode is what a verb needs from a console.
type Mode int

const (
	// None: the window, the gate's window; nothing is attached or opened.
	None Mode = iota
	// Attach: a verb that prints. Its output goes to the console of the
	// terminal it was started from, when there is one; without one (the gate
	// service, the elevated phase, a double-click) it gets none.
	Attach
	// Own: the terminal installer, which reads and draws. It takes the
	// console of its terminal, or opens one of its own.
	Own
)

func (m Mode) String() string {
	switch m {
	case None:
		return "none"
	case Attach:
		return "attach"
	case Own:
		return "own"
	}
	return "unknown"
}

// Stream is one of the three standard streams.
type Stream int

const (
	Stdin Stream = iota
	Stdout
	Stderr
)

// system is the operating system's side, behind an interface for tests.
type system interface {
	// HasConsole: the program has a console already (a console-subsystem
	// build, or one started with a console).
	HasConsole() bool
	// AttachParent attaches the program to its parent's console and reports
	// whether it had one to attach to.
	AttachParent() bool
	// Alloc opens a console of the program's own.
	Alloc() bool
	// Usable: the stream's handle is open (a console, file or pipe), so a
	// redirected stream is kept.
	Usable(s Stream) bool
	// Reopen points the stream at the console (CONIN$ or CONOUT$).
	Reopen(s Stream) error
}

// Result is what Setup did, for the program's log.
type Result struct {
	Attached bool     // the parent's console
	Opened   bool     // a console of its own
	Reopened []Stream // the streams pointed at the console
}

// setup is Setup's decision, on any system.
func setup(sys system, m Mode) (Result, error) {
	var r Result
	if m == None || sys.HasConsole() {
		return r, nil
	}
	r.Attached = sys.AttachParent()
	if !r.Attached && m == Own {
		r.Opened = sys.Alloc()
	}
	if !r.Attached && !r.Opened {
		return r, nil
	}
	streams := []Stream{Stdout, Stderr}
	if m == Own {
		streams = []Stream{Stdin, Stdout, Stderr} // only the installer reads: a verb never takes her shell's input
	}
	for _, s := range streams {
		if sys.Usable(s) {
			continue
		}
		if err := sys.Reopen(s); err != nil {
			return r, err
		}
		r.Reopened = append(r.Reopened, s)
	}
	log.SetOutput(os.Stderr)
	return r, nil
}

// Setup gives the program the console its verb needs (a no-op on other
// systems, where a terminal program always has its terminal). Call it first
// in main, before anything keeps os.Stdout or os.Stderr.
func Setup(m Mode) (Result, error) { return setup(osSystem(), m) }
