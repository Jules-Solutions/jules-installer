package elevate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Lock implements Env.
func (systemEnv) Lock(dataDir, userSID string) (io.Closer, error) {
	const admins = "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)"
	return lockAt(dataDir, admins, fmt.Sprintf("%s(A;;%s;;;%s)", admins, readExecute, userSID))
}

type heldLock struct {
	file *os.File
	note string
}

// lockAt takes the lock in dir and leaves the note beside it. The lock's file stays there between two runs, empty: were
// it deleted, a handle that a program of hers keeps on it could hold its name, and no run could ever take it again.
func lockAt(dir, lockSDDL, noteSDDL string) (io.Closer, error) {
	f, err := createSecured(filepath.Join(dir, LockName), lockSDDL, windows.OPEN_ALWAYS)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, fmt.Errorf("the lock: %w", err)
	}
	l := &heldLock{file: f, note: filepath.Join(dir, NoteName)}
	l.tell(noteSDDL)
	return l, nil
}

// Close ends the run for everybody: the note first, so that her side never waits for a lock that is free.
func (l *heldLock) Close() error {
	_ = os.Remove(l.note)
	return l.file.Close()
}

// tell writes the note. It may fail, for one because a program of hers holds the old one open: the lock holds without it.
func (l *heldLock) tell(sddl string) {
	started, err := startOf(windows.CurrentProcess())
	if err != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	b, err := json.Marshal(runNote{PID: windows.GetCurrentProcessId(), Started: started.Format(time.RFC3339Nano), Program: filepath.Base(exe)})
	if err != nil {
		return
	}
	_ = os.Remove(l.note) // an old one keeps its old rights
	f, err := createSecured(l.note, sddl, windows.CREATE_NEW)
	if err != nil {
		return
	}
	_, _ = f.Write(b)
	_ = f.Close()
}

// createSecured opens p for this process alone, and creates it with sddl if it is not there.
func createSecured(p, sddl string, how uint32) (*os.File, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, sa, how,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), p), nil
}

// Working reports whether an elevated run is at work, by its note.
func Working() bool {
	dir, err := DefaultDataDir()
	return err == nil && workingAt(dir)
}

// workingAt: the note in dir names a process that still runs. A run that was killed, or cut off with the power, leaves
// its note; its process is gone, or the id is another program's by now, or another start's.
func workingAt(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, NoteName))
	if err != nil {
		return false
	}
	var n runNote
	if json.Unmarshal(b, &n) != nil || n.PID == 0 {
		return false
	}
	noted, err := time.Parse(time.RFC3339Nano, n.Started)
	if err != nil {
		return false
	}
	if name, ok := programOf(n.PID); !ok || !strings.EqualFold(name, n.Program) {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, n.PID)
	if err != nil {
		return true // another administrator's process does not answer her; its id and its name are the run's
	}
	defer windows.CloseHandle(h)
	const stillActive = 259
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != stillActive {
		return false
	}
	started, err := startOf(h)
	return err == nil && started.Equal(noted)
}

func startOf(process windows.Handle) (time.Time, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return time.Time{}, err
	}
	return time.Unix(0, created.Nanoseconds()).UTC(), nil
}

// programOf is the file name of the running process pid; Windows tells it to everybody.
func programOf(pid uint32) (string, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == pid {
			return windows.UTF16ToString(e.ExeFile[:]), true
		}
	}
	return "", false
}
