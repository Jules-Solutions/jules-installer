// Package helper is her session's helper of the support gate (t31;
// platform repo docs/units/guided-installer/support-gate.md, Modes "What she
// sees" and Parts "Session helper").
//
// The gate service starts it in her session with her token
// (`jules-installer gate helper`). It talks only to the gate's pipe. With no
// active connection it shows nothing: no window, no icon, no notice. While a
// connection is active it shows the banner "Jules ist verbunden seit {zeit}"
// with "Trennen", and its heartbeat acknowledges the banner only while the
// banner is visible and topmost on her desktop. After an absence it shows
// the "Jules war verbunden" window with the times.
//
// The decisions (view.go) and the loop (loop.go) are portable and tested on
// every OS; the windows themselves are Win32 (*_windows.go).
package helper
