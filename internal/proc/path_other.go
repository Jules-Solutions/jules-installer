//go:build !windows

package proc

import (
	"io/fs"
	"os"
)

// CurrentPath is this process's PATH: outside Windows nothing installs into
// a running session's PATH behind its back.
func CurrentPath() string { return os.Getenv("PATH") }

func candidates(name string) []string { return []string{name} }

func runnable(fi fs.FileInfo) bool { return fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 }
