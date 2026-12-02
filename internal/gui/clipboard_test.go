package gui

import (
	"errors"
	"testing"
)

// Before the window runs the clipboard answers ErrNoClipboard; once bound it
// reads and sets through the window.
func TestClipboardBinds(t *testing.T) {
	var c Clipboard
	if _, err := c.Text(); !errors.Is(err, ErrNoClipboard) {
		t.Errorf("unbound Text: %v", err)
	}
	if err := c.SetText(""); !errors.Is(err, ErrNoClipboard) {
		t.Errorf("unbound SetText: %v", err)
	}
	held := "dck_on_the_clipboard"
	c.Bind(func() (string, error) { return held, nil }, func(s string) error { held = s; return nil })
	if got, err := c.Text(); err != nil || got != "dck_on_the_clipboard" {
		t.Errorf("Text = %q, %v", got, err)
	}
	if err := c.SetText(""); err != nil || held != "" {
		t.Errorf("SetText: %v, clipboard %q", err, held)
	}
}
