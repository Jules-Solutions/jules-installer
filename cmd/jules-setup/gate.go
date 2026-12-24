package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gate/helper"
	"github.com/Jules-Solutions/jules-installer/internal/gate/window"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// gateWindowMain is her window and removeElevated the elevated removal; the
// tests replace both, so no window opens and no administrator is asked.
var (
	gateWindowMain = window.Main
	removeElevated = support.RemoveElevated
)

// removeSupport is «Fernwartung entfernen» in her window: the removal of
// internal/support, in the window's terms.
func removeSupport() (atBoot bool, err error) {
	res, err := removeElevated(context.Background())
	switch {
	case errors.Is(err, elevate.ErrCancelled):
		return false, fmt.Errorf("%w (%v)", window.ErrRemovalDeclined, err)
	case errors.Is(err, elevate.ErrRunning):
		return false, fmt.Errorf("%w (%v)", window.ErrRemovalBusy, err)
	}
	return support.FinishesAtBoot(res), err
}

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
				return gateWindowMain(stderr, removeSupport), true
			}
		}
		return gate.Main(args[1:], stdout, stderr), true
	}
	return 0, false
}
