package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The program leaves the folder it lies in, and no other.
func TestLeavesItsOwnFolder(t *testing.T) {
	own, other, home := t.TempDir(), t.TempDir(), t.TempDir()
	exe := filepath.Join(own, "jules-setup.exe")
	for from, want := range map[string]string{own: home, other: other, home: home} {
		t.Chdir(from)
		leaveFolderOf(exe, home)
		here, err := os.Stat(".")
		if err != nil {
			t.Fatal(err)
		}
		if there, err := os.Stat(want); err != nil || !os.SameFile(here, there) {
			t.Errorf("started in %s it does not stand in %s (%v)", from, want, err)
		}
	}
}
