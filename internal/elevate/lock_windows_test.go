package elevate

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// mine is an owner and a DACL that this test's account can give without being an administrator. The owner is said because
// what an administrator creates belongs to the Administrators, or to the account when the test was started from Git Bash.
func mine(t *testing.T) (sddl, sid string) {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid = u.User.Sid.String()
	return "O:" + sid + "D:P(A;;FA;;;" + sid + ")", sid
}

// The lock is one run's: a second one gets ErrRunning while the first holds it, and has it afterwards. Her side sees the
// run at work for as long. The run's own look for planted files passes over a lock that another run holds.
func TestLockIsOneRuns(t *testing.T) {
	dir := t.TempDir()
	sddl, sid := mine(t)
	if workingAt(dir) {
		t.Error("nothing is at work, and her side waits")
	}
	first, err := lockAt(dir, sddl, sddl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockAt(dir, sddl, sddl); !errors.Is(err, ErrRunning) {
		t.Errorf("a second run beside the first: %v, want ErrRunning", err)
	}
	if !workingAt(dir) {
		t.Error("a run is at work, and her side does not see it")
	}
	if err := checkTree(dir, map[string]bool{sid: true}, 2); err != nil {
		t.Errorf("the look for planted files stops at the lock of another run: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if workingAt(dir) {
		t.Error("the run has ended, and her side still waits")
	}
	// A program of hers that keeps the old note open takes nothing from the next run.
	if err := os.WriteFile(filepath.Join(dir, NoteName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(filepath.Join(dir, NoteName))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	next, err := lockAt(dir, sddl, sddl)
	if err != nil {
		t.Fatalf("the next run: %v", err)
	}
	if _, err := lockAt(dir, sddl, sddl); !errors.Is(err, ErrRunning) {
		t.Errorf("without a note the lock does not hold: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

// Her side waits only for a process that runs and is the one noted: not for one that has ended, nor for another that has
// its id by now.
func TestWorkingBelievesOnlyALiveRun(t *testing.T) {
	dir := t.TempDir()
	note := func(n runNote) bool {
		t.Helper()
		b, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, NoteName), b, 0o644); err != nil {
			t.Fatal(err)
		}
		return workingAt(dir)
	}
	started, err := startOf(windows.CurrentProcess())
	if err != nil {
		t.Fatal(err)
	}
	me := runNote{PID: windows.GetCurrentProcessId(), Started: started.Format(time.RFC3339Nano), Program: filepath.Base(os.Args[0])}
	if !note(me) {
		t.Fatal("this very process does not count as running")
	}
	with := func(f func(n *runNote)) runNote { n := me; f(&n); return n }
	child := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "exit")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(child.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	ended, err := startOf(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	for name, n := range map[string]runNote{
		"a process that has ended": {PID: uint32(child.Process.Pid), Started: ended.Format(time.RFC3339Nano), Program: "cmd.exe"},
		"another start of the id":  with(func(n *runNote) { n.Started = started.Add(-time.Second).Format(time.RFC3339Nano) }),
		"another program":          with(func(n *runNote) { n.Program = "jules-installer.exe" }),
		"no time":                  with(func(n *runNote) { n.Started = "" }),
		"no process":               with(func(n *runNote) { n.PID = 0 }),
	} {
		if note(n) {
			t.Errorf("%s: her side waits", name)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, NoteName), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if workingAt(dir) {
		t.Error("a torn note: her side waits")
	}
}
