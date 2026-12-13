//go:build windows

package main

import (
	"bytes"
	"debug/pe"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// consoleHelperEnv makes this test binary the terminal of TestReleaseBinaryOutput.
const consoleHelperEnv = "JULES_SETUP_CONSOLE_HELPER"

// The Windows release is a GUI-subsystem program (#12 review, finding 9), and
// a verb that prints keeps its output: started from a terminal it writes to
// that terminal's console, and started with its output redirected it writes
// there and nowhere else. The binary is built the way the release is
// (-H windowsgui) and started from a terminal with a console of its own (this
// test binary again, its console hidden).
func TestReleaseBinaryOutput(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "jules-setup-gui.exe")
	build := exec.Command("go", "build", "-ldflags=-H=windowsgui", "-o", exe, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build -H windowsgui: %v\n%s", err, out)
	}
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	f.Close()
	if !ok || oh.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatalf("the binary is not a GUI-subsystem program (%T)", f.OptionalHeader)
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
	if !strings.Contains(report, "piped=jules-setup ") {
		t.Errorf("redirected: the output did not reach the pipe\n%s", report)
	}
	if !strings.Contains(report, "console=found") {
		t.Errorf("from the terminal: the output did not reach its console\n%s", report)
	}
}

var (
	kernel32                       = windows.NewLazySystemDLL("kernel32.dll")
	procReadConsoleOutputCharacter = kernel32.NewProc("ReadConsoleOutputCharacterW")
)

// TestConsoleHelper is not a test: started by TestReleaseBinaryOutput in a
// console of its own, it is the terminal the release binary starts from.
func TestConsoleHelper(t *testing.T) {
	exe := os.Getenv(consoleHelperEnv)
	if exe == "" {
		t.Skip("the terminal of TestReleaseBinaryOutput")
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

	// From the terminal, as `jules-setup --version` typed at its prompt is: no
	// standard handles, so the program must find the terminal's console.
	pid, h, err := syscall.StartProcess(exe, []string{exe, "--version"}, &syscall.ProcAttr{Files: []uintptr{0, 0, 0}})
	if err != nil {
		fmt.Println("start:", err)
		return
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	if _, err := windows.WaitForSingleObject(windows.Handle(h), 30_000); err != nil {
		fmt.Println("wait:", pid, err)
	}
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
