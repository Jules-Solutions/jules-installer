package dllpath

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/tc-hib/winres"
	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/dllpath/planted"
)

// helperEnv makes this test binary load two DLLs by their bare names and end (TestHelper): "own" as a program with this
// package does it, "open" with Windows' own search order set back. "controls" is "own" with the Common Controls instead.
const helperEnv = "JULES_DLLPATH_HELPER"

// notWindows is a DLL that Windows does not have: only what lies beside a program can answer to such a name. Wails has
// this one in code that is not in the program.
const notWindows = "webview2loader.dll"

func TestHelper(t *testing.T) {
	how := os.Getenv(helperEnv)
	if how == "" {
		t.Skip("a helper process for TestSystem32Alone")
	}
	if how == "open" {
		const defaultDirs = 0x00001000 // LOAD_LIBRARY_SEARCH_DEFAULT_DIRS: the program's folder, System32 and added ones
		if ok, _, err := kernel32.NewProc("SetDefaultDllDirectories").Call(defaultDirs); ok == 0 {
			t.Fatal(err)
		}
	}
	if how == "controls" {
		if err := syscall.NewLazyDLL("comctl32.dll").Load(); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := syscall.NewLazyDLL("uxtheme.dll").Load(); err != nil {
		t.Fatal(err)
	}
	if err := syscall.NewLazyDLL(notWindows).Load(); (err == nil) != (how == "open") {
		t.Fatalf("%s, which Windows does not have: %v", notWindows, err)
	}
}

// A DLL beside the program is not the one a bare name finds. The control in the same run: with Windows' own search
// order set back, the very same call takes it, so the watching sees what it is there to see.
func TestSystem32Alone(t *testing.T) {
	dir := t.TempDir()
	plant(t, dir, []string{"uxtheme.dll", notWindows})
	system32Alone(t, dir)
}

// system32Alone runs TestHelper from dir, where a uxtheme.dll and a notWindows lie.
func system32Alone(t *testing.T, dir string) {
	t.Helper()
	exe := filepath.Join(dir, "helper.exe")
	copyFile(t, os.Args[0], exe)
	for how, want := range map[string][]string{"own": nil, "open": {"uxtheme.dll", notWindows}} {
		r := watch(t, exe, []string{"-test.run=^TestHelper$"}, append(os.Environ(), helperEnv+"="+how), 30*time.Second, nil)
		loads := slices.ContainsFunc(r.loaded, func(p string) bool { return strings.EqualFold(filepath.Base(p), "uxtheme.dll") })
		if got := r.beside(t, dir); r.exit != 0 || !loads || !slices.Equal(got, want) {
			t.Errorf("%s: exit %d, from beside the program %q, want %q; loaded %q; output %s", how, r.exit, got, want, r.loaded, r.output)
		}
	}
}

// The control of planted.Files: a program with another manifest than ours is seen loading what lies beside it, one with a
// strict manifest is not.
func TestPlantedFiles(t *testing.T) {
	const asks = `<dependency><dependentAssembly><assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/></dependentAssembly></dependency>`
	for name, c := range map[string]struct {
		dependency string
		want       []string
	}{"another": {asks, []string{"comctl32.dll"}}, "strict": {"", nil}} {
		exe := filepath.Join(t.TempDir(), "helper.exe")
		self, err := os.Open(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		defer self.Close()
		out, err := os.Create(exe)
		if err != nil {
			t.Fatal(err)
		}
		rs := winres.ResourceSet{}
		if err := rs.Set(winres.RT_MANIFEST, winres.ID(1), winres.LCIDDefault, []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><assembly manifestVersion="1.0" xmlns="urn:schemas-microsoft-com:asm.v1"><assemblyIdentity type="win32" name="helper" version="1.0.0.0" processorArchitecture="*"/>`+c.dependency+`</assembly>`)); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(rs.WriteToEXE(out, self), out.Close()); err != nil {
			t.Fatal(err)
		}
		if err := planted.Files(exe); err != nil {
			t.Fatal(err)
		}
		r := watch(t, exe, []string{"-test.run=^TestHelper$"}, append(os.Environ(), helperEnv+"=controls"), 30*time.Second, nil)
		loads := slices.ContainsFunc(r.loaded, func(p string) bool { return strings.EqualFold(filepath.Base(p), "comctl32.dll") })
		if got := r.beside(t, filepath.Dir(exe)); r.exit != 0 || !loads || !slices.Equal(got, c.want) {
			t.Errorf("a manifest, %s: exit %d, from beside the program %q, want %q; loaded %q; output %s", name, r.exit, got, c.want, r.loaded, r.output)
		}
	}
}

// run is what a watched program did.
type run struct {
	loaded []string // the DLLs it loaded, by their full paths, in order
	exit   uint32
	ended  bool // by itself, not by watch
	output string
}

// beside names the DLLs that came from dir or a folder in it. Windows says a file's one full path; dir may be given by another name of it,
// such as C:\Users\RUNNER~1 on GitHub's machines, so it is asked the same way.
func (r run) beside(t *testing.T, dir string) []string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	full := pathOf(h)
	var out []string
	for _, p := range r.loaded {
		if len(p) > len(full) && strings.EqualFold(p[:len(full)+1], full+`\`) {
			out = append(out, strings.ToLower(filepath.Base(p)))
		}
	}
	return out
}

var (
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procWaitForDebugEvent  = kernel32.NewProc("WaitForDebugEvent")
	procContinueDebugEvent = kernel32.NewProc("ContinueDebugEvent")
)

// watch runs exe as its debugger and notes every DLL Windows loads into it, from the first on: a verb that ends at once
// is seen as well as one that stays. It ends the program after the timeout, or once until says so.
func watch(t *testing.T, exe string, args, env []string, timeout time.Duration, until func(pid uint32, loaded []string) bool) run {
	t.Helper()
	runtime.LockOSThread() // Windows gives a debugger's events only to the thread that started the program
	defer runtime.UnlockOSThread()
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd := exec.Command(exe, args...)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, filepath.Dir(exe), out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DEBUG_ONLY_THIS_PROCESS}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	const (
		evException, evCreateProcess, evExitProcess, evLoadDLL = 1, 3, 5, 6
		dbgContinue, dbgNotHandled                             = 0x00010002, 0x80010001
		breakpoint                                             = 0x80000003
	)
	var (
		r       = run{ended: true}
		event   [256]byte // DEBUG_EVENT: code, process and thread, then the union at offset 16
		stop    = time.Now().Add(timeout)
		stopped = false
	)
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(event[at:]) }
	for {
		if !stopped && (time.Now().After(stop) || until != nil && until(uint32(cmd.Process.Pid), r.loaded)) {
			stopped, r.ended = true, false
			_ = cmd.Process.Kill()
		}
		if ok, _, err := procWaitForDebugEvent.Call(uintptr(unsafe.Pointer(&event[0])), 200); ok == 0 {
			if err == windows.ERROR_SEM_TIMEOUT {
				if stopped && time.Now().After(stop.Add(30*time.Second)) {
					t.Fatalf("%s does not end", filepath.Base(exe))
				}
				continue
			}
			t.Fatalf("watching %s: %v", filepath.Base(exe), err)
		}
		status := uintptr(dbgContinue)
		file := windows.Handle(binary.LittleEndian.Uint64(event[16:]))
		switch u32(0) {
		case evLoadDLL:
			r.loaded = append(r.loaded, pathOf(file))
			_ = windows.CloseHandle(file)
		case evCreateProcess:
			_ = windows.CloseHandle(file)
		case evException:
			if u32(16) != breakpoint {
				status = dbgNotHandled // the program's own handlers get it, as without a debugger
			}
		}
		done := u32(0) == evExitProcess
		if done {
			r.exit = u32(16)
		}
		if ok, _, err := procContinueDebugEvent.Call(uintptr(u32(4)), uintptr(u32(8)), status); ok == 0 {
			t.Fatalf("watching %s: %v", filepath.Base(exe), err)
		}
		if done {
			break
		}
	}
	_ = cmd.Wait()
	if _, err := out.Seek(0, io.SeekStart); err == nil {
		b, _ := io.ReadAll(io.LimitReader(out, 4096))
		r.output = strings.TrimSpace(string(b))
	}
	return r
}

func pathOf(file windows.Handle) string {
	buf := make([]uint16, 1024)
	n, err := windows.GetFinalPathNameByHandle(file, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) > len(buf) {
		return fmt.Sprintf("? (%v)", err)
	}
	return strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
}

func system32(t *testing.T) string {
	t.Helper()
	d, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// plant puts Windows' own copy of each DLL into dir. Real ones keep the program running whichever it takes, so the only
// difference is where a DLL comes from. A name that Windows does not have gets a copy of version.dll. It returns the names
// planted.
func plant(t *testing.T, dir string, names []string) []string {
	t.Helper()
	var done []string
	for _, n := range names {
		n = strings.ToLower(n)
		if slices.Contains(done, n) {
			continue
		}
		from := filepath.Join(system32(t), n)
		if fi, err := os.Stat(from); err != nil || !fi.Mode().IsRegular() {
			from = filepath.Join(system32(t), "version.dll")
		}
		copyFile(t, from, filepath.Join(dir, n))
		done = append(done, n)
	}
	return done
}

// dllNames are the DLLs a program's file names anywhere, its libraries' lazy ones included.
func dllNames(t *testing.T, exe string) []string {
	t.Helper()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?i)[a-z0-9_-]{2,30}\.dll`).FindAll(b, -1) {
		name := strings.ToLower(string(m))
		// Go keeps strings without an end between them, so a name can have the end of another word before it.
		for i := range len(name) - len("x.dll") {
			out = append(out, name[i:])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
