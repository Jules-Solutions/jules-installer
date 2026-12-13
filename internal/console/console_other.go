//go:build !windows

package console

// On other systems a terminal program always runs in its terminal.
type noSystem struct{}

func osSystem() system { return noSystem{} }

func (noSystem) HasConsole() bool    { return true }
func (noSystem) Alone() bool         { return false }
func (noSystem) Free() bool          { return false }
func (noSystem) AttachParent() bool  { return false }
func (noSystem) Alloc() bool         { return false }
func (noSystem) Usable(Stream) bool  { return true }
func (noSystem) Reopen(Stream) error { return nil }
