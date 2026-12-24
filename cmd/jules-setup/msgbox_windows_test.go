package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/dllpath/planted"
)

// lookEnv makes this test binary say which Common Controls the message box gets, and end.
const lookEnv = "JULES_MSGBOX_LOOK"

// The message box has the look of Windows' own, Common Controls 6, although the manifest asks for none, and it is
// Windows' DLL that brings it, whatever lies beside the program. Outside the box's call the older version answers, so the
// look comes from the call. The binary is package main with the shipped program's manifest.
func TestTheMessageBoxHasTodaysLook(t *testing.T) {
	if os.Getenv(lookEnv) != "" {
		answers := func() string {
			h, err := syscall.LoadLibrary("comctl32.dll")
			if err != nil {
				t.Fatal(err)
			}
			buf := make([]uint16, 1024)
			if _, err := windows.GetModuleFileName(windows.Handle(h), &buf[0], uint32(len(buf))); err != nil {
				t.Fatal(err)
			}
			return windows.UTF16ToString(buf)
		}
		_, _ = os.Stdout.WriteString("outside: " + answers() + "\n")
		withCommonControls(func() { _, _ = os.Stdout.WriteString("in the box: " + answers() + "\n") })
		return
	}
	exe := filepath.Join(t.TempDir(), "jules-setup.exe")
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := planted.Files(exe); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestTheMessageBoxHasTodaysLook$")
	cmd.Env = append(os.Environ(), lookEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	winsxs := `(?i): ` + regexp.QuoteMeta(os.Getenv("SystemRoot")) + `\\WinSxS\\[a-z0-9]+_microsoft\.windows\.common-controls_6595b64144ccf1df_`
	if !regexp.MustCompile("in the box" + winsxs + `6\.`).Match(out) {
		t.Errorf("the box does not get Windows' Common Controls 6: %s", out)
	}
	if regexp.MustCompile("outside"+winsxs+`6\.`).Match(out) || strings.Contains(string(out), t.Name()) { // the folder's name holds the test's
		t.Errorf("outside the box's call: %s", out)
	}
}
