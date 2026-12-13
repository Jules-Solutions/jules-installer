// Package console keeps the console the Windows release binary's verb needs,
// and lets go of one nobody reads.
//
// The Windows release is a console-subsystem program, so a terminal waits
// for it and gets its exit code: PowerShell 5.1 and 7, cmd and an SSH
// session alike. A GUI-subsystem program is not waited for there: `& exe`
// returns at once with $LASTEXITCODE empty, unless its output is piped
// (measured for the #20 review). The cost of the console subsystem: a
// double-click on it, a Start-menu entry or a scheduled start makes Windows
// open a console window for it alone. Setup frees such a console at once,
// before the window opens, for every verb but the terminal installer, which
// draws in it. A console the program shares with its terminal is kept.
//
// Started without any console (detached, or under a manifest policy that
// gives it none), a verb that prints attaches to its parent's console when
// there is one, and the terminal installer opens one of its own. A stream
// already redirected (to a file or a pipe) is kept as it is.
package console

import (
	"log"
	"os"
)

// Mode is what a verb needs from a console.
type Mode int

const (
	// None: the window, the gate's window. From a terminal it keeps the
	// terminal's console (the terminal waits for it and shows its log); a
	// console Windows opened for it alone is freed; it never opens one.
	None Mode = iota
	// Attach: a verb that prints. Its output goes to the console of the
	// terminal it was started from; a console Windows opened for it alone
	// (the gate service, the elevated phase, a double-click) is freed.
	Attach
	// Own: the terminal installer, which reads and draws. It keeps the
	// console it has, its terminal's or the one Windows opened for it, and
	// opens one of its own when it was started without.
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
	// HasConsole: the program has a console (Windows gives a
	// console-subsystem program one unless it is started detached).
	HasConsole() bool
	// Alone: the program is the only process on its console, so Windows
	// opened it for the program and no terminal reads it.
	Alone() bool
	// Free lets go of the program's console; a console with no process left
	// on it closes.
	Free() bool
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
	Freed    bool     // the console Windows opened for it alone
	Attached bool     // the parent's console
	Opened   bool     // a console of its own
	Reopened []Stream // the streams pointed at the console
}

// setup is Setup's decision, on any system.
func setup(sys system, m Mode) (Result, error) {
	var r Result
	if sys.HasConsole() {
		if m != Own && sys.Alone() {
			r.Freed = sys.Free()
		}
		return r, nil
	}
	if m == None {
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

// Setup gives the program the console its verb needs and frees one nobody
// reads (a no-op on other systems, where a terminal program always has its
// terminal). Call it first in main, before anything keeps os.Stdout or
// os.Stderr, and before the window opens.
func Setup(m Mode) (Result, error) { return setup(osSystem(), m) }
