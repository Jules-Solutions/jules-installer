package main

import (
	"os"
	"runtime"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// Only the window keeps go-webview2's variables, and on Windows it is the
// default.
func TestLeaveWebView2Out(t *testing.T) {
	for _, tc := range []struct {
		args []string
		kept bool
	}{
		{nil, runtime.GOOS == "windows"},
		{[]string{"--resume"}, runtime.GOOS == "windows"},
		{[]string{"--headless"}, false},
		{[]string{"--tier", "1"}, false},
		{[]string{"--yes", "--tier", "2"}, false},
		{[]string{"gate", "run"}, false},
		{[]string{"--elevated", "plan.json"}, false},
		{[]string{"--window"}, true},
		{[]string{"gate", "window"}, true},
	} {
		for _, name := range proc.WebView2Env {
			t.Setenv(name, "0")
		}
		leaveWebView2Out(tc.args)
		for _, name := range proc.WebView2Env {
			if _, there := os.LookupEnv(name); there != tc.kept {
				t.Errorf("%q: %s is there %v, want %v", tc.args, name, there, tc.kept)
			}
		}
	}
}
