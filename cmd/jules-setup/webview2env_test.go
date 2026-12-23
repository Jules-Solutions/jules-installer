package main

import (
	"os"
	"testing"
)

// Only the window keeps go-webview2's variables.
func TestLeaveWebView2Out(t *testing.T) {
	for _, tc := range []struct {
		args []string
		kept bool
	}{
		{nil, false},
		{[]string{"--tier", "1"}, false},
		{[]string{"--yes", "--tier", "2"}, false},
		{[]string{"gate", "run"}, false},
		{[]string{"--elevated", "plan.json"}, false},
		{[]string{"--window"}, true},
		{[]string{"gate", "window"}, true},
	} {
		for _, name := range webview2Env {
			t.Setenv(name, "0")
		}
		leaveWebView2Out(tc.args)
		for _, name := range webview2Env {
			if _, there := os.LookupEnv(name); there != tc.kept {
				t.Errorf("%q: %s is there %v, want %v", tc.args, name, there, tc.kept)
			}
		}
	}
}
