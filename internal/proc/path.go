package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Fresh is a Runner that finds a program given by name in the PATH as it is
// now, not as it was when this process started: a program an earlier step
// installed (op.exe on page 5a) is found without a restart. A bin with a
// directory runs as given.
type Fresh struct {
	Runner Runner        // nil: Exec{}
	Path   func() string // nil: CurrentPath
}

// Run implements Runner.
func (f Fresh) Run(ctx context.Context, bin string, args []string, stdin []byte) ([]byte, error) {
	r := f.Runner
	if r == nil {
		r = Exec{}
	}
	if filepath.Base(bin) == bin {
		path := f.Path
		if path == nil {
			path = CurrentPath
		}
		p, err := lookIn(bin, path())
		if err != nil {
			return nil, err
		}
		bin = p
	}
	return r.Run(ctx, bin, args, stdin)
}

// lookIn searches the directories of path, in order, for the program name.
// Relative entries are skipped: they would search the working directory.
func lookIn(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, file := range candidates(name) {
			p := filepath.Join(dir, file)
			if fi, err := os.Stat(p); err == nil && runnable(fi) {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("proc: %s is not on the PATH: %w", name, exec.ErrNotFound)
}

// LookPath finds the program name in the PATH as it is now (CurrentPath), as Fresh does before it runs one.
func LookPath(name string) (string, error) { return lookIn(name, CurrentPath()) }
