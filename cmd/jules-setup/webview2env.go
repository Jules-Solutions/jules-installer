package main

import (
	"os"
	"runtime"

	"github.com/Jules-Solutions/jules-installer/internal/console"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// leaveWebView2Out takes them away again for every verb but the window. The
// terminal installer opens Claude Code with its own environment, and every
// program started there would inherit them (#20 second review, finding 7). The
// window needs them; the programs it starts do not get them (proc.Environ).
func leaveWebView2Out(args []string) {
	if consoleMode(runtime.GOOS, args) == console.None {
		return
	}
	for _, name := range proc.WebView2Env {
		_ = os.Unsetenv(name)
	}
}
