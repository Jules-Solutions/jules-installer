package main

import (
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Jules-Solutions/jules-installer/internal/console"
)

// consoleMode is what the verb of args needs from a console, in the Windows
// release, which is a console-subsystem program, so a terminal waits for it
// and gets its exit code (internal/console):
//   - the window (--window, and the gate's Start-menu window): its
//     terminal's console when started from one; a console Windows opened
//     for it alone is freed before the window opens;
//   - the terminal installer (no verb, the default until the window is,
//     --headless, and --yes): the console it has, input included, so a
//     double-click or a shortcut shows it, and the programs it starts find
//     a console instead of opening one each;
//   - every other verb (the gate's status, fertig, run and guard, --version,
//     --engine-extract, --elevated, --help, a wrong flag): its terminal's
//     console; one Windows opened for it alone (the gate service, the
//     elevated phase) is freed.
func consoleMode(args []string) console.Mode {
	if len(args) > 0 && args[0] == "gate" {
		if len(args) > 1 && args[1] == "window" {
			return console.None
		}
		return console.Attach
	}
	verb := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") {
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "window":
			if on, err := strconv.ParseBool(value); !hasValue || (err == nil && on) {
				return console.None
			}
		case "tier", "local-tools-mcp":
			// options of the terminal installer itself, each with a value
			if !hasValue {
				i++
			}
		case "resume", "headless", "yes":
			// the terminal installer itself, or one of its options
		default:
			verb = true
		}
	}
	if verb {
		return console.Attach
	}
	return console.Own
}

// setupConsole gives the program the console its verb needs. Run it first in
// main, before anything keeps os.Stdout or os.Stderr.
func setupConsole(args []string) {
	r, err := console.Setup(consoleMode(args))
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
