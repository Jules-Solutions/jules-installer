package stages

import "github.com/Jules-Solutions/jules-installer/internal/proc"

// lookFresh finds a program in the PATH as it is now: a program an earlier stage installed is found without a
// restart of the installer.
func lookFresh(name string) (string, error) { return proc.LookPath(name) }
