//go:build windows

package main

import (
	"bytes"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/pemanifest"
)

// consoleHelperEnv makes this test binary the terminal of TestReleaseBinaryIsWaitedFor.
const consoleHelperEnv = "JULES_SETUP_CONSOLE_HELPER"

// releaseBinary builds cmd/jules-setup the way the Windows release is built
// (.goreleaser.yaml's tags and linker flags) and checks it is a
// console-subsystem program that carries its manifest.
func releaseBinary(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "jules-setup.exe")
	args := append([]string{"build"}, releaseBuildArgs(t)...)
	build := exec.Command("go", append(args, "-o", exe, ".")...)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, out)
	}
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		t.Fatalf("not a 64-bit program (%T)", f.OptionalHeader)
	}
	if oh.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		t.Errorf("subsystem %d, want %d (console): a terminal does not wait for a GUI-subsystem program", oh.Subsystem, pe.IMAGE_SUBSYSTEM_WINDOWS_CUI)
	}
	if m, err := pemanifest.Read(exe); err != nil {
		t.Errorf("the release's manifest: %v", err)
	} else if !strings.Contains(string(m), `level="asInvoker"`) {
		t.Errorf("the release's manifest does not say asInvoker:\n%s", m)
	}
	return exe
}

// The Windows release is waited for by the shells she and Jules use, and its
// exit code arrives (the #20 review's measurement: a GUI-subsystem program
// is not waited for by `& exe` in PowerShell 5.1 or 7, and $LASTEXITCODE
// stays empty). Each shell runs with its output piped, as an SSH session runs
// it; a wrong flag exits 2, --version prints into the shell's variable. Then
// the binary starts from a terminal with a console (this test binary again,
// its console hidden): its output reaches the pipe when redirected and the
// terminal's console when not.
func TestReleaseBinaryIsWaitedFor(t *testing.T) {
	exe := releaseBinary(t)
	shells := []string{filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		shells = append(shells, pwsh)
	} else {
		t.Logf("pwsh not found: PowerShell 7 not checked here (%v)", err)
	}
	q := "'" + strings.ReplaceAll(exe, "'", "''") + "'"
	for _, sh := range shells {
		run := func(script string) (string, int) {
			c := exec.Command(sh, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
			out, err := c.Output()
			var ee *exec.ExitError
			if err != nil && !errors.As(err, &ee) {
				t.Fatalf("%s: %v", sh, err)
			}
			return string(out), c.ProcessState.ExitCode()
		}
		if out, code := run("& " + q + " --no-such-flag; exit $LASTEXITCODE"); code != 2 {
			t.Errorf("%s: `& exe --no-such-flag; exit $LASTEXITCODE` exited %d, want 2: the shell did not wait or lost the code\n%s", sh, code, out)
		}
		if out, code := run("$v = & " + q + " --version; 'got=' + $v; exit $LASTEXITCODE"); code != 0 || !strings.Contains(out, "got=jules-setup ") {
			t.Errorf("%s: `$v = & exe --version` exited %d, want 0 and the version in $v\n%s", sh, code, out)
		}
	}

	term := exec.Command(os.Args[0], "-test.run=^TestConsoleHelper$")
	term.Env = append(os.Environ(), consoleHelperEnv+"="+exe)
	term.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	out, err := term.Output()
	if err != nil {
		t.Fatalf("the terminal: %v\n%s", err, out)
	}
	report := string(out)
	if strings.Contains(report, "no-console") {
		t.Skipf("could not check: the terminal got no console here\n%s", report)
	}
	for _, want := range []string{"piped=jules-setup ", "console=found", "exit=0"} {
		if !strings.Contains(report, want) {
			t.Errorf("from the terminal: no %q\n%s", want, report)
		}
	}
}

var (
	kernel32                       = windows.NewLazySystemDLL("kernel32.dll")
	procReadConsoleOutputCharacter = kernel32.NewProc("ReadConsoleOutputCharacterW")
)

// TestConsoleHelper is not a test: started by TestReleaseBinaryIsWaitedFor
// in a console of its own, it is the terminal the release binary starts from.
func TestConsoleHelper(t *testing.T) {
	exe := os.Getenv(consoleHelperEnv)
	if exe == "" {
		t.Skip("the terminal of TestReleaseBinaryIsWaitedFor")
	}
	p, _ := windows.UTF16PtrFromString("CONOUT$")
	con, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		fmt.Println("no-console:", err)
		return
	}
	defer windows.CloseHandle(con)

	// Redirected, as `jules-setup --version > file` is: the pipe gets it.
	var piped bytes.Buffer
	c := exec.Command(exe, "--version")
	c.Stdout = &piped
	if err := c.Run(); err != nil {
		fmt.Println("piped-run:", err)
	}
	fmt.Println("piped=" + strings.TrimSpace(piped.String()))

	// From the terminal, as `jules-setup --version` typed at its prompt is:
	// it shares the terminal's console, its output on the console's handle.
	pid, h, err := syscall.StartProcess(exe, []string{exe, "--version"}, &syscall.ProcAttr{Files: []uintptr{0, uintptr(con), uintptr(con)}})
	if err != nil {
		fmt.Println("start:", err)
		return
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	if _, err := windows.WaitForSingleObject(windows.Handle(h), 30_000); err != nil {
		fmt.Println("wait:", pid, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(windows.Handle(h), &code); err != nil {
		fmt.Println("exit-code:", err)
	}
	fmt.Printf("exit=%d\n", code)
	if strings.Contains(screen(con), "jules-setup ") {
		fmt.Println("console=found")
	} else {
		fmt.Println("console=missing")
	}
}

// screen reads the text of the console's whole screen buffer.
func screen(con windows.Handle) string {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(con, &info); err != nil {
		return ""
	}
	n := uint32(info.Size.X) * uint32(info.Size.Y)
	buf := make([]uint16, n)
	var read uint32
	r, _, _ := procReadConsoleOutputCharacter.Call(uintptr(con), uintptr(unsafe.Pointer(&buf[0])), uintptr(n), 0, uintptr(unsafe.Pointer(&read)))
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:read])
}
