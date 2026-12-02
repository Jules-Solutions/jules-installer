//go:build !(windows && production)

package gui

// Run is the window's stand-in in a build without it: the caller falls back
// to the terminal.
func Run(cfg RunConfig) error { return ErrNoWindow }

// Run is the window's stand-in in a build without it.
func (h *Host) Run() error { return ErrNoWindow }
