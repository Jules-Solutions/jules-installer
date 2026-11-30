package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunEngineExtractWritesUnderLocalAppData(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	var out, errOut bytes.Buffer
	if code := runEngineExtract(&out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut.String())
	}
	root := filepath.Join(base, "JulesSolutions", "installer", "engine")
	if !strings.Contains(out.String(), root) {
		t.Errorf("output does not name the engine directory under %s:\n%s", root, out.String())
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("want one version directory in %s, got %v (%v)", root, entries, err)
	}
	if _, err := os.Stat(filepath.Join(root, entries[0].Name(), "steps", "00-Preflight.ps1")); err != nil {
		t.Errorf("step 00 not written: %v", err)
	}
}

func TestRunEngineExtractFailsWithoutLocalAppData(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "")
	var out, errOut bytes.Buffer
	if code := runEngineExtract(&out, &errOut); code != 1 || !strings.Contains(errOut.String(), "LOCALAPPDATA") {
		t.Errorf("exit %d, stderr %q; want 1 and a word about LOCALAPPDATA", code, errOut.String())
	}
}
