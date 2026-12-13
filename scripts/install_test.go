//go:build windows

// Package scripts holds the tests of the download scripts; it has no code.
package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// stubEnv makes this test binary the installer install.ps1 starts: it leaves
// a process running for stubLingers, as a server it starts would, and exits
// with stubCode.
const (
	stubEnv     = "JULES_INSTALL_PS1_STUB"
	stubCode    = 3
	stubLingers = 8 * time.Second
)

func TestMain(m *testing.M) {
	if os.Getenv(stubEnv) != "" {
		child := exec.Command(os.Getenv("SystemRoot")+`\System32\PING.EXE`, "-n", "9", "127.0.0.1")
		child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		if err := child.Start(); err != nil {
			os.Exit(90)
		}
		os.Exit(stubCode)
	}
	os.Exit(m.Run())
}

// runBlock is the part of install.ps1 that starts the installer, between its
// run markers.
func runBlock(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	_, rest, ok := strings.Cut(s, "# >>> run\n")
	block, _, ok2 := strings.Cut(rest, "# <<< run\n")
	if !ok || !ok2 {
		t.Fatal("install.ps1: no run markers")
	}
	return block
}

// install.ps1 waits for the installer and for nothing else, and its exit code
// arrives: the script ends with the installer's code when it fails, and it
// does not wait for a process the installer leaves running (Start-Process
// -Wait would, measured: 7.2 s against 0.6 s). Both PowerShells.
func TestInstallScriptWaitsForTheInstallerAlone(t *testing.T) {
	script := filepath.Join(t.TempDir(), "run.ps1")
	stub := "'" + strings.ReplaceAll(os.Args[0], "'", "''") + "'"
	if err := os.WriteFile(script, []byte("$ErrorActionPreference = 'Stop'\n$exe = Get-Item -LiteralPath "+stub+"\n"+runBlock(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	shells := []string{filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		shells = append(shells, pwsh)
	} else {
		t.Logf("pwsh not found: PowerShell 7 not checked here (%v)", err)
	}
	for _, sh := range shells {
		c := exec.Command(sh, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
		c.Env = append(os.Environ(), stubEnv+"=1")
		start := time.Now()
		out, err := c.CombinedOutput()
		took := time.Since(start)
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			t.Fatalf("%s: %v", sh, err)
		}
		if code := c.ProcessState.ExitCode(); code != stubCode || !strings.Contains(string(out), "exit code 3") {
			t.Errorf("%s: the script exited %d, want the installer's %d and its message\n%s", sh, code, stubCode, out)
		}
		if took >= stubLingers-time.Second {
			t.Errorf("%s: the script took %v: it waited for what the installer left running", sh, took)
		}
	}
}
