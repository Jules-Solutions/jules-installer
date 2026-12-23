//go:build windows && production && !wv2runtime.error

// This file is compiled only into a window build without the tag
// wv2runtime.error, and there it stops the build.
//
// Wails v2.17.1 picks by build tag what happens when WebView2 is missing or
// too old (internal/wv2installer): with no tag, it asks in a box and then
// downloads and installs WebView2, before her consent. With wv2runtime.error
// it shows its error box, in her German (wailsMessages), and stops. Build the
// window with -tags desktop,production,wv2runtime.error (WindowBuildTags).

package gui

var _ = windowBuildNeedsTag_wv2runtime_error
