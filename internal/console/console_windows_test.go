//go:build windows

package console

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// helperEnv makes this test binary one of the processes of TestFreesOnlyAConsoleOpenedForItAlone.
const helperEnv = "JULES_CONSOLE_HELPER"

// On Windows itself: a program alone on a console Windows opened for it (a
// double-click, a Start-menu entry) frees it, unless it is the terminal
// installer; a program sharing its terminal's console keeps it. The first
// helper is started with a console of its own (hidden), as Explorer starts
// the program; it starts the second in its console, as a terminal does.
func TestFreesOnlyAConsoleOpenedForItAlone(t *testing.T) {
	first := exec.Command(os.Args[0], "-test.run=^TestConsoleHelper$")
	first.Env = append(os.Environ(), helperEnv+"=alone")
	first.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	out, err := first.Output()
	report := string(out)
	if err != nil {
		t.Fatalf("the helper: %v\n%s", err, report)
	}
	if strings.Contains(report, "no-console") {
		t.Skipf("could not check: the helper got no console of its own here\n%s", report)
	}
	for _, want := range []string{
		"shared: before=2 freed=false after=2", // the program started from a terminal keeps the terminal's console
		"own alone: before=1 freed=false after=1",
		"attach alone: before=1 freed=true after=0",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("no %q in\n%s", want, report)
		}
	}
}

// TestConsoleHelper is not a test: the processes of TestFreesOnlyAConsoleOpenedForItAlone.
func TestConsoleHelper(t *testing.T) {
	switch os.Getenv(helperEnv) {
	case "":
		t.Skip("a process of TestFreesOnlyAConsoleOpenedForItAlone")
	case "shared":
		before := processes()
		r, err := Setup(Attach)
		fmt.Printf("shared: before=%d freed=%v after=%d err=%v\n", before, r.Freed, processes(), err)
		return
	}
	if processes() != 1 {
		fmt.Printf("no-console: %d processes on the helper's console\n", processes())
		return
	}
	// A terminal: the second process runs in this console, its output piped back.
	second := exec.Command(os.Args[0], "-test.run=^TestConsoleHelper$")
	second.Env = append(os.Environ(), helperEnv+"=shared")
	out, err := second.Output()
	fmt.Print(string(out))
	if err != nil {
		fmt.Println("shared-run:", err)
	}
	for _, m := range []Mode{Own, Attach} {
		before := processes()
		r, err := Setup(m)
		fmt.Printf("%s alone: before=%d freed=%v after=%d err=%v\n", m, before, r.Freed, processes(), err)
	}
}
