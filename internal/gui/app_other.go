//go:build !(windows && production)

package gui

// Run is the window's stand-in in a build without it: the caller shows her a
// German box and ends (cmd/jules-setup, noWindow).
func Run(cfg RunConfig) error { return ErrNoWindow }

// Run is the window's stand-in in a build without it.
func (h *Host) Run() error { return ErrNoWindow }
