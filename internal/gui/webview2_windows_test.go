//go:build windows && production

package gui

import (
	"errors"
	"testing"
)

// stubWebView2 makes webview2Version answer ver and err, and records the
// folder it was asked about.
func stubWebView2(t *testing.T, ver string, err error) *string {
	t.Helper()
	asked := new(string)
	old := webview2Version
	webview2Version = func(path string) (string, error) {
		*asked = path
		return ver, err
	}
	t.Cleanup(func() { webview2Version = old })
	return asked
}

// TestCheckWebView2 (t23): the check refuses what Wails' preflight would
// answer with a box (missing, too old) or an error (unreadable), and lets
// through what Wails accepts.
func TestCheckWebView2(t *testing.T) {
	for _, c := range []struct {
		name string
		ver  string
		err  error
		ok   bool
	}{
		{"none installed", "", nil, false},
		{"one build older than Wails' minimum", "94.0.992.30", nil, false},
		{"older still", "86.0.616.0", nil, false},
		{"version unreadable", "", errors.New("registry: access denied"), false},
		{"version unparsable", "x.y", nil, false},
		{"exactly Wails' minimum", minWebView2, nil, true},
		{"a current runtime", "131.0.2903.70", nil, true},
		{"a beta channel", "132.0.2957.11 beta", nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := stubWebView2(t, c.ver, c.err)
			err := checkWebView2(`C:\fixed`)
			if *asked != `C:\fixed` {
				t.Errorf("asked about %q, want the fixed folder", *asked)
			}
			if c.ok {
				if err != nil {
					t.Errorf("checkWebView2 = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, ErrNoWebView2) || !errors.Is(err, ErrNoWindow) {
				t.Errorf("checkWebView2 = %v, want ErrNoWebView2", err)
			}
		})
	}
}
