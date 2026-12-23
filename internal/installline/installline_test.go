// Package installline holds a repository check: every install line shown in
// a tracked text file names its address with https://.
package installline

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The address, split so this file does not contain it.
var address = "auth.jules.solutions" + "/install"

const scheme = "https://"

// repoRoot walks up from the test's directory to the folder holding go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's directory")
		}
		dir = parent
	}
}

// files lists the tracked files, or every file under root outside .git when git cannot.
func files(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	if out, err := cmd.Output(); err == nil {
		var list []string
		for _, name := range strings.Split(string(out), "\x00") {
			if name != "" {
				list = append(list, filepath.FromSlash(name))
			}
		}
		if len(list) > 0 {
			return list
		}
	}
	t.Log("git ls-files gave nothing; walking the tree instead")
	var list []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		list = append(list, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("found no files to check")
	}
	return list
}

func TestInstallLinesUseHTTPS(t *testing.T) {
	root := repoRoot(t)
	checked := 0
	for _, name := range files(t, root) {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue // tracked but deleted in this checkout
			}
			t.Fatalf("%s: %v", name, err)
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue // binary
		}
		checked++
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSuffix(line, "\r")
			for at := 0; ; {
				j := strings.Index(line[at:], address)
				if j < 0 {
					break
				}
				j += at
				if !strings.HasSuffix(line[:j], scheme) {
					t.Errorf("%s:%d: %s without %s: %s", filepath.ToSlash(name), i+1, address, scheme, strings.TrimSpace(line))
				}
				at = j + len(address)
			}
		}
	}
	if checked == 0 {
		t.Fatal("checked no text files")
	}
}
