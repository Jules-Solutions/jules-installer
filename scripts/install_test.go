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

// shells are the PowerShells of this PC.
func shells(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		return append(out, pwsh)
	} else {
		t.Logf("pwsh not found: PowerShell 7 not checked here (%v)", err)
	}
	return out
}

// run starts a PowerShell with args, and stdin as its input.
func run(t *testing.T, stdin, sh string, args ...string) (out string, code int, took time.Duration) {
	t.Helper()
	c := exec.Command(sh, append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"}, args...)...)
	c.Env = append(os.Environ(), stubEnv+"=1", "TEMP="+t.TempDir())
	c.Stdin = strings.NewReader(stdin)
	start := time.Now()
	b, err := c.CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatalf("%s: %v", sh, err)
	}
	return string(b), c.ProcessState.ExitCode(), time.Since(start)
}

// script writes the lines to a file and returns its path, quoted for PowerShell.
func script(t *testing.T, lines string) (path, quoted string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "run.ps1")
	if err := os.WriteFile(path, []byte("$ErrorActionPreference = 'Stop'\n"+lines), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

func stubRun(t *testing.T) string {
	return "$exe = Get-Item -LiteralPath '" + strings.ReplaceAll(os.Args[0], "'", "''") + "'\n" + runBlock(t)
}

// install.ps1 waits for the installer and for nothing else, and its exit code
// arrives: the script ends with the installer's code when it fails, and it
// does not wait for a process the installer leaves running (Start-Process
// -Wait would, measured: 7.2 s against 0.6 s). Both PowerShells.
func TestInstallScriptWaitsForTheInstallerAlone(t *testing.T) {
	file, _ := script(t, stubRun(t))
	for _, sh := range shells(t) {
		out, code, took := run(t, "", sh, "-File", file)
		if code != stubCode || !strings.Contains(out, "exit code 3") {
			t.Errorf("%s: the script exited %d, want the installer's %d and its message\n%s", sh, code, stubCode, out)
		}
		if took >= stubLingers-time.Second {
			t.Errorf("%s: the script took %v: it waited for what the installer left running", sh, took)
		}
	}
}

// The public link runs the script as `irm ... | iex`, in the user's own
// PowerShell (#20 second review, finding 1a). A failure leaves that window
// open with the message in it, whether the download or the installer failed;
// and an unattended `powershell -Command "irm ... | iex"` ends with 1.
func TestAFailedRunLeavesTheWindowOpen(t *testing.T) {
	whole, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ lines, message string }{
		"the installer fails": {stubRun(t), "exit code 3"},
		"the download fails":  {"function gh { }\nfunction Invoke-RestMethod { throw 'no network here' }\n" + string(whole), "no network here"},
	} {
		file, quoted := script(t, c.lines)
		for _, sh := range shells(t) {
			const open = "the window is still open"
			// -Command - takes its input line by line, as a prompt does
			out, _, _ := run(t, "Get-Content -Raw "+quoted+" | iex\nWrite-Host '"+open+"'\n", sh, "-Command", "-")
			if !strings.Contains(out, c.message) || !strings.Contains(out, open) {
				t.Errorf("%s, %s: at the prompt, want %q and then %q\n%s", sh, name, c.message, open, out)
			}
			if out, code, _ := run(t, "", sh, "-Command", "Get-Content -Raw "+quoted+" | iex"); code != 1 || !strings.Contains(out, c.message) {
				t.Errorf("%s, %s: unattended, exit %d, want 1 and %q\n%s", sh, name, code, c.message, out)
			}
			if out, code, _ := run(t, "", sh, "-File", file); code == 0 || !strings.Contains(out, c.message) {
				t.Errorf("%s, %s: as a file, exit %d, want a failure and %q\n%s", sh, name, code, c.message, out)
			}
		}
	}
}
