//go:build windows

package setup

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

func shortPath(t *testing.T, path string) string {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(buf[:n])
}

// TestMain: started as a copy of itself with this variable set, the test binary only waits for its input to close.
func TestMain(m *testing.M) {
	if os.Getenv("JULES_TEST_WAIT") == "1" {
		_, _ = os.Stdout.Write([]byte("up"))
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A real process, running from a file below the folder and from the file itself, is found; when it has ended, or runs
// from elsewhere, it is not.
func TestProgramsRunningIn(t *testing.T) {
	tool, elsewhere := t.TempDir(), t.TempDir()
	exe := filepath.Join(tool, "Scripts", "python.exe")
	if err := os.Mkdir(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, self, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := programsRunningIn(tool, exe); len(got) != 0 {
		t.Fatalf("before the start: %v", got)
	}
	// Started by its short path where the disk has short names, as from a profile like C:\Users\RUNNER~1.
	short := shortPath(t, exe)
	t.Logf("started as %s", short)
	cmd := exec.Command(short)
	cmd.Env = append(os.Environ(), "JULES_TEST_WAIT=1")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(out, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"the folder": tool, "the program": exe, "the folder's short path": shortPath(t, tool)} {
		if got := programsRunningIn(elsewhere, path); !slices.Equal(got, []string{"python.exe"}) {
			t.Errorf("%s: %v, want python.exe", name, got)
		}
	}
	if got := programsRunningIn(elsewhere, tool+"-other", filepath.Join(tool, "Scr")); len(got) != 0 {
		t.Errorf("other folders: %v", got)
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := programsRunningIn(tool, exe); len(got) != 0 {
		t.Errorf("after the end: %v", got)
	}
}
