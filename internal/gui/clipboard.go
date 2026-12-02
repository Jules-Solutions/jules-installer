package gui

import (
	"errors"
	"sync"
)

// ErrNoClipboard: the window is not running yet, so her clipboard cannot be
// reached.
var ErrNoClipboard = errors.New("gui: no clipboard before the window runs")

// Clipboard is her clipboard, reached through the running window. The
// program makes one, hands it to the stages that need it, and Run binds it
// to the window when the window starts. Before that every call answers
// ErrNoClipboard.
type Clipboard struct {
	mu  sync.Mutex
	get func() (string, error)
	set func(string) error
}

// Bind connects the clipboard to the window's runtime. Run calls it; a
// test or another host may too.
func (c *Clipboard) Bind(get func() (string, error), set func(string) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.get, c.set = get, set
}

func (c *Clipboard) funcs() (func() (string, error), func(string) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.get, c.set
}

// Text reads her clipboard.
func (c *Clipboard) Text() (string, error) {
	get, _ := c.funcs()
	if get == nil {
		return "", ErrNoClipboard
	}
	return get()
}

// SetText replaces her clipboard's text.
func (c *Clipboard) SetText(s string) error {
	_, set := c.funcs()
	if set == nil {
		return ErrNoClipboard
	}
	return set(s)
}
