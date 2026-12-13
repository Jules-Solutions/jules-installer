package main

import (
	"io"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gate/helper"
	"github.com/Jules-Solutions/jules-installer/internal/gate/window"
)

// dispatchSubcommand runs the installed program's subcommands, which take
// the first argument instead of a flag: "gate" (the support gate's service,
// guard, her session's helper, her Start-menu window and Jules's "fertig").
// It reports whether args named one.
func dispatchSubcommand(args []string, stdout, stderr io.Writer) (code int, handled bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "gate":
		if len(args) == 2 {
			switch args[1] {
			case "helper":
				return helper.Main(stderr), true
			case "window":
				return window.Main(stderr), true
			}
		}
		return gate.Main(args[1:], stdout, stderr), true
	}
	return 0, false
}
