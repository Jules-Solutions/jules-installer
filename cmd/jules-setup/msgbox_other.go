//go:build !windows

package main

// messageBox has no native box to show off Windows; noWindow has written the
// text to the log writer already.
func messageBox(title, text string) error { return nil }
