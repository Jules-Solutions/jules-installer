package gui

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// WindowBuildTags are the build tags of a Windows build with the window.
// desktop,production: without them Wails shows an English message box, so
// the window code is not compiled at all. wv2runtime.error: Wails' strategy
// for a missing or old WebView2 is its error box, never a download and
// install (wv2strategy_guard.go refuses a window build without it).
const WindowBuildTags = "desktop,production,wv2runtime.error"

// ErrNoWindow is returned by Run in a build without the window: any OS but
// Windows, or a Windows build without the tags desktop,production (with them
// and without wv2runtime.error, the build stops). The caller shows her a
// German box and ends; the terminal installer is English. ErrNoWebView2 is
// one too.
var ErrNoWindow = errors.New("gui: this build has no window (needs windows and -tags " + WindowBuildTags + ")")

// RunConfig is what the window needs.
type RunConfig struct {
	Catalog *i18n.Catalog
	State   *State
	Driver  Driver
	Log     io.Writer
	// Clipboard, when set, is bound to the window once it starts (the key
	// paste clears it after reading).
	Clipboard *Clipboard
	// Resume goes on with her earlier run (State.Earlier) at once; without it page 1 offers it.
	Resume bool
}

// WebviewDataDir is where WebView2 keeps its data. It must sit inside
// %LOCALAPPDATA%\JulesSolutions\, the one folder written before her consent
// (REQ-GI-003); WebView2's default would be %APPDATA%\<program name>.
func WebviewDataDir() (string, error) {
	base, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "JulesSolutions", "installer", "webview"), nil
}

// singleInstanceID keeps one installer window at a time.
const singleInstanceID = "b6d4e1f2-5c3a-4f7e-9a21-jules-installer"
