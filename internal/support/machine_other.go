//go:build !windows

package support

// systemMachine: the support gate exists on Windows only; elsewhere there is no machine to set up.
func systemMachine() Machine { return nil }

func gateDirThere() (bool, error) { return false, nil }
func serviceThere() (bool, error) { return false, nil }
func entryThere() (bool, error)   { return false, nil }
