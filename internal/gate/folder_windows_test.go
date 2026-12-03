//go:build windows

package gate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The reader on real files (in the test's own temp folder): the owner is
// read, a second hard link is counted, and a folder the user owns fails the
// root check.
func TestReadSecurity(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "state.json")
	if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := readSecurity(f)
	if err != nil {
		t.Fatal(err)
	}
	if s.IsDir || s.Reparse || s.Links != 1 || s.Owner == "" {
		t.Fatalf("file read as %+v", s)
	}
	if err := CheckGateFile(s); err != nil {
		t.Fatalf("a plain file refused: %v", err)
	}
	if err := os.Link(f, filepath.Join(dir, "planted.json")); err != nil {
		t.Skipf("no hard link on this file system: %v", err)
	}
	if s, err = readSecurity(f); err != nil || s.Links != 2 {
		t.Fatalf("after a hard link: %+v %v, want 2 links", s, err)
	}
	if err := CheckGateFile(s); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("a hard-linked state.json passed: %v", err)
	}
	d, err := readSecurity(dir)
	if err != nil || !d.IsDir || d.Reparse || len(d.Grantees) == 0 {
		t.Fatalf("folder read as %+v %v", d, err)
	}
	if trusted(d.Owner) {
		t.Skipf("the test runs as SYSTEM or with Administrators as default owner (%s)", d.Owner)
	}
	if err := CheckRoot(d); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("a folder owned by %s passed the root check: %v", d.Owner, err)
	}
}
