//go:build !windows

package setup

// programsRunningIn: only Windows refuses to replace a program that is running.
func programsRunningIn(...string) []string { return nil }
