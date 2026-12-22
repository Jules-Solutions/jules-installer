//go:build windows

package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The public link started from PowerShell 7: its module folders reach the Windows PowerShell that installs uv. That
// installer's first call is Get-ExecutionPolicy.
func TestWindowsPowerShellFindsItsModules(t *testing.T) {
	ps7 := filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "Modules")
	if _, err := os.Stat(ps7); err != nil {
		t.Skip("PowerShell 7 is not installed")
	}
	env := append(withoutPSModulePath(os.Environ()), "PSMODULEPATH="+ps7)
	run := func(env []string) (string, error) {
		cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "(Get-ExecutionPolicy).ToString()")
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run(env); err == nil {
		t.Fatalf("the control passed with PowerShell 7's modules (%q): this test proves nothing here", out)
	}
	if out, err := run(withoutPSModulePath(env)); err != nil || out != "Bypass" {
		t.Errorf("Get-ExecutionPolicy = %q, %v; want Bypass", out, err)
	}
	// The installers' own way: uv's and Claude Code's.
	t.Setenv("PSMODULEPATH", ps7)
	if err := runWebInstaller("powershell", []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "Get-ExecutionPolicy"}); err != nil {
		t.Errorf("runWebInstaller hands PowerShell 7's modules on: %v", err)
	}
}
