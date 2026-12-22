package winenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What runs with administrator rights starts its programs through Command alone: nothing in these packages builds an
// exec.Cmd of its own, which would take over the environment of the process.
func TestTheElevatedPackagesStartProgramsThroughCommand(t *testing.T) {
	starts := func(dir string) (files int, found []string) {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if strings.HasSuffix(n, "_test.go") {
				continue
			}
			b, err := os.ReadFile(n)
			if err != nil {
				t.Fatal(err)
			}
			files++
			for i, line := range strings.Split(string(b), "\n") {
				if strings.Contains(line, "exec.Command") || strings.Contains(line, "exec.Cmd{") || strings.Contains(line, "os.StartProcess") {
					found = append(found, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(n), i+1, strings.TrimSpace(line)))
				}
			}
		}
		return files, found
	}
	if _, found := starts("."); len(found) == 0 {
		t.Fatal("the search does not find Command's own exec.CommandContext: it is blind")
	}
	for _, dir := range []string{"../support", "../gate"} {
		files, found := starts(dir)
		if files == 0 {
			t.Errorf("no files in %s", dir)
		}
		for _, f := range found {
			t.Errorf("not through winenv.Command: %s", f)
		}
	}
}
