package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// npm installs Claude Code as claude.cmd, with no claude.exe beside it. v0.4.0 offered that way itself.
func TestClaudeFromNpmIsFound(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("USERPROFILE", t.TempDir()) // no ~/.local/bin
	t.Setenv("PATH", dir)
	if p, err := proc.LookPath("claude"); err == nil {
		t.Skipf("this PC has a claude.exe, which goes first: %s", p)
	}
	if p, err := FindClaude(); err == nil {
		t.Fatalf("without npm's file: %s", p)
	}
	cmd := filepath.Join(dir, "claude.cmd")
	if err := os.WriteFile(cmd, []byte("@echo 2.1.355 (Claude Code)\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p, err := FindClaude(); err != nil || !strings.EqualFold(p, cmd) {
		t.Errorf("FindClaude = %q, %v; want %s", p, err, cmd)
	}
	t.Setenv("PATH", dir+";"+filepath.Join(os.Getenv("SystemRoot"), "System32")) // cmd.exe runs it
	if c := CheckClaude(); c.Status != StatusPass || !strings.HasPrefix(c.Version, "2.1.355") {
		t.Errorf("the check says %+v", c)
	}
}
