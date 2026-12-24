package main

import (
	"os"

	"github.com/Jules-Solutions/jules-installer/internal/console"
)

// webview2Env are the variables that go-webview2 sets in the process as soon
// as the program starts, whatever the verb. They keep a PC's own settings out
// of the window.
var webview2Env = []string{
	"WEBVIEW2_PIPE_FOR_SCRIPT_DEBUGGER",
	"WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
	"WEBVIEW2_RELEASE_CHANNEL_PREFERENCE",
	"WEBVIEW2_BROWSER_EXECUTABLE_FOLDER",
	"WEBVIEW2_USER_DATA_FOLDER",
}

// leaveWebView2Out takes them away again for every verb but the window. The
// terminal installer opens Claude Code with its own environment, and every
// program started there would inherit them (#20 second review, finding 7).
func leaveWebView2Out(args []string) {
	if consoleMode(args) == console.None {
		return
	}
	for _, name := range webview2Env {
		_ = os.Unsetenv(name)
	}
}
