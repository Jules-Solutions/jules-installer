//go:build windows && production

package gui

import (
	"fmt"

	"github.com/wailsapp/go-webview2/webviewloader"
)

// This file is in the window build alone. go-webview2's init sets five
// WEBVIEW2_* variables in the process, and every program the installer starts
// would inherit them; a build without the window has no use for them
// (TestTerminalBuildLeavesWebView2Out).

// webview2Version reads the WebView2 runtime's version the way Wails'
// preflight does (wv2installer.Process): go-webview2's loader, which only
// reads the registry and the runtime's folder. "" means none is installed.
// path is a fixed runtime folder, "" the installed runtime. Tests replace it.
var webview2Version = webviewloader.GetAvailableCoreWebView2BrowserVersionString

// checkWebView2 is Wails' preflight check, done first and without Wails'
// dialog: nil when Wails would accept the runtime, ErrNoWebView2 when Wails
// would show a box (and, with its default strategy, download and install
// WebView2 before her consent).
func checkWebView2(path string) error {
	v, err := webview2Version(path)
	if err != nil {
		return fmt.Errorf("%w (reading its version: %v)", ErrNoWebView2, err)
	}
	if v == "" {
		return fmt.Errorf("%w (none is installed)", ErrNoWebView2)
	}
	c, err := webviewloader.CompareBrowserVersions(v, minWebView2)
	if err != nil {
		return fmt.Errorf("%w (version %q: %v)", ErrNoWebView2, v, err)
	}
	if c < 0 {
		return fmt.Errorf("%w (found %s)", ErrNoWebView2, v)
	}
	return nil
}
