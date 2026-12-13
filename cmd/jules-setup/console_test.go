package main

import (
	"flag"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/console"
)

// Each verb gets the console it needs in the GUI-subsystem release (#12
// review, finding 9): the window none; the terminal installer its own; every
// other verb its terminal's, never a new one.
func TestConsoleMode(t *testing.T) {
	window := "--" + flag.Lookup("window").Name // the flag as main defines it
	for _, tc := range []struct {
		args []string
		want console.Mode
	}{
		{nil, console.Own},
		{[]string{"--resume"}, console.Own},
		{[]string{"--tier", "1"}, console.Own},
		{[]string{"--tier=2", "--local-tools-mcp", "true", "--resume"}, console.Own},
		{[]string{"--headless"}, console.Own},
		{[]string{window}, console.None},
		{[]string{"-window"}, console.None},
		{[]string{"--window=true"}, console.None},
		{[]string{"--window=false"}, console.Own},
		{[]string{"gate", "window"}, console.None},
		{[]string{"gate", "status"}, console.Attach},
		{[]string{"gate", "run"}, console.Attach},
		{[]string{"gate", "guard"}, console.Attach},
		{[]string{"gate"}, console.Attach},
		{[]string{"--yes", "--tier", "1"}, console.Attach},
		{[]string{"--tier", "1", "--yes"}, console.Attach},
		{[]string{"--version"}, console.Attach},
		{[]string{"-v"}, console.Attach},
		{[]string{"--engine-extract"}, console.Attach},
		{[]string{"--elevated"}, console.Attach},
		{[]string{"-h"}, console.Attach},
		{[]string{"--no-such-flag"}, console.Attach},
	} {
		if got := consoleMode(tc.args); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.args, got, tc.want)
		}
	}
}
