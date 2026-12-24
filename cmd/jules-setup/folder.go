package main

import (
	"os"
	"path/filepath"
)

// leaveOwnFolder is among main's first acts, for every verb: after a double-click the program stands in the folder it lies in, Downloads, and so
// would every program it starts. It goes to her home folder. Started from a terminal in another folder, it stays there.
func leaveOwnFolder() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	leaveFolderOf(exe, home)
}

func leaveFolderOf(exe, home string) {
	own, err := os.Stat(filepath.Dir(exe))
	if err != nil {
		return
	}
	here, err := os.Stat(".")
	if err != nil || !os.SameFile(own, here) {
		return
	}
	_ = os.Chdir(home) // where it cannot, a program is still not looked for here (internal/dllpath)
}
