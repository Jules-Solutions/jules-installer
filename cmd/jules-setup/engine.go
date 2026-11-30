package main

import (
	"fmt"
	"io"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// runEngineExtract writes the embedded Windows engine to its user-scope directory
// (%LOCALAPPDATA%\JulesSolutions\installer\engine\<version>), verifies it there and prints where it is. It returns the
// process exit code: 0 when the directory matches the engine, 1 otherwise. The flag --engine-extract runs it; the
// guided program's stages call internal/engine themselves.
func runEngineExtract(stdout, stderr io.Writer) int {
	fsys, m, err := engine.Embedded()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	dir, err := engine.UserDir(version.Version, m)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	res, err := engine.Extract(fsys, m, dir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := engine.Verify(m, dir); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "engine %s\n%d files (%d written, %d kept), digest %s\n", res.Dir, len(m), res.Written, res.Kept, m.Digest())
	return 0
}
