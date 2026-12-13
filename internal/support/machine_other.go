//go:build !windows

package support

// systemMachine: the support gate exists on Windows only; elsewhere there is no machine to set up.
func systemMachine() Machine { return nil }
