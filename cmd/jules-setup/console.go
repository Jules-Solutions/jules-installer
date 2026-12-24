package main

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Jules-Solutions/jules-installer/internal/console"
)

// consoleMode is what the verb of args needs from a console, in the Windows
// release, which is a console-subsystem program, so a terminal waits for it
// and gets its exit code (internal/console):
//   - the window (the default on Windows, --window, and the gate's
//     Start-menu window): its terminal's console when started from one; a
//     console Windows opened for it alone is freed before the window opens;
//   - the terminal installer (--headless, --yes and --tier; the default on
//     every other system): the console it has, input included, so a
//     double-click or a shortcut shows it, and the programs it starts find
//     a console instead of opening one each;
//   - every other verb (the gate's status, fertig, run and guard, --version,
//     --engine-extract, --elevated, --help, a wrong flag): its terminal's
//     console; one Windows opened for it alone (the gate service, the
//     elevated phase) is freed.
//
// Whether a start opens the window is main's own question, so useWindow
// answers it here too.
func consoleMode(goos string, args []string) console.Mode {
	if len(args) > 0 && args[0] == "gate" {
		if len(args) > 1 && args[1] == "window" {
			return console.None
		}
		return console.Attach
	}
	var window, headless, yes, verb bool
	tier := ""
	// on reads a yes-or-no flag as the flag package does; a value it refuses ends the program with a message, for the
	// terminal that started it.
	on := func(value string, hasValue bool) bool {
		if !hasValue {
			return true
		}
		v, err := strconv.ParseBool(value)
		verb = verb || err != nil
		return v && err == nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") {
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "window":
			window = on(value, hasValue)
		case "headless":
			headless = on(value, hasValue)
		case "yes":
			yes = on(value, hasValue)
		case "resume":
			on(value, hasValue)
		case "tier", "local-tools-mcp":
			// options of the terminal installer, each with a value
			if !hasValue {
				if i++; i < len(args) {
					value = args[i]
				}
			}
			if name == "tier" {
				tier = value
			}
		default:
			verb = true
		}
	}
	switch {
	case window:
		return console.None
	case verb:
		return console.Attach
	case useWindow(goos, window, headless, yes, tier):
		return console.None
	}
	return console.Own
}

// setupConsole gives the program the console its verb needs. Run it first in
// main, before anything keeps os.Stdout or os.Stderr.
func setupConsole(args []string) {
	r, err := console.Setup(consoleMode(runtime.GOOS, args))
	if err != nil {
		return // nowhere to say it: the streams stay as Windows gave them
	}
	for _, s := range r.Reopened {
		if s == console.Stdout {
			// lipgloss measured the stream it had at start; the terminal
			// installer draws on the console it has now.
			lipgloss.SetDefaultRenderer(lipgloss.NewRenderer(os.Stdout))
		}
	}
}
