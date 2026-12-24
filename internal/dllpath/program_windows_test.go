//go:build production

package dllpath

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// program builds the release's Windows program into a folder of its own.
func program(t *testing.T) (exe, dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "Downloads")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(dir, "jules-setup.exe")
	build := exec.Command("go", "build", "-tags", "desktop,production,wv2runtime.error", "-o", exe, "./cmd/jules-setup")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return exe, dir
}

// This package starts before every library that could load a DLL: none of those that need syscall comes between the two.
// Go itself says the order (GODEBUG=inittrace=1).
func TestStartsBeforeTheLibraries(t *testing.T) {
	const ours = "github.com/Jules-Solutions/jules-installer/internal/dllpath"
	exe, _ := program(t)
	cmd := exec.Command(exe, "--version")
	cmd.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var order []string
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "init" {
			order = append(order, f[1])
		}
	}
	sys, at := slices.Index(order, "syscall"), slices.Index(order, ours)
	if sys < 0 || at < sys {
		t.Fatalf("syscall is number %d, this package %d in %v", sys, at, order)
	}
	library := func(p string) bool {
		first, _, _ := strings.Cut(p, "/")
		return strings.Contains(first, ".") && p != ours
	}
	if i := slices.IndexFunc(order[sys:at], library); i >= 0 {
		t.Errorf("%s starts before this package", order[sys+i])
	}
	if !slices.ContainsFunc(order[at:], library) {
		t.Errorf("no library starts after this package; the order is not what it seems: %v", order)
	}
}

// No verb of the program loads a DLL from the folder it lies in: not its libraries' start code, not the administrator
// phase, and not the window with a real WebView2. Beside it lies Windows' own copy of every DLL that the program's file
// names and of every one that a run without them loaded from System32.
//
// Built as the release is (gui.WindowBuildTags). On GitHub's machine, which is thrown away, the two verbs that open a
// window run as well, and the administrator phase with two real steps; elsewhere it is refused for want of rights.
func TestNoVerbLoadsADLLBesideTheProgram(t *testing.T) {
	exe, dir := program(t)
	onGitHub := os.Getenv("GITHUB_ACTIONS") == "true"
	steps := "[]"
	if onGitHub {
		steps = `[{"step":"00","args":{}},{"step":"10","args":{}}]`
		ownAsAdministrators(t)
	}
	plan := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(plan, []byte(steps), 0o600); err != nil {
		t.Fatal(err)
	}
	// Not t.TempDir: WebView2's processes end a moment after the window, and a folder they still write to fails the test.
	local, err := os.MkdirTemp("", "dllpath-local")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(local) })
	env := append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), "LOCALAPPDATA=") }), "LOCALAPPDATA="+local)
	verbs := []struct {
		name   string
		args   []string
		window bool
	}{
		{"the version", []string{"--version"}, false},
		{"the terminal installer, refused", []string{"--tier", "none"}, false},
		{"the administrator phase", []string{"--elevated", plan}, false},
		{"the gate's status", []string{"gate", "status"}, false},
		{"the gate's service", []string{"gate", "run"}, false},
		{"the window", []string{"--window"}, true},
		{"the support window", []string{"gate", "window"}, true},
	}
	names := append(dllNames(t, exe), "uxtheme.dll", "dwmapi.dll", "comctl32.dll", "gdiplus.dll")
	for _, planted := range []bool{false, true} {
		if planted {
			slices.Sort(names)
			names = plant(t, dir, slices.Compact(names))
			t.Logf("%d DLLs beside the program: %s", len(names), strings.Join(names, " "))
			if !slices.Contains(names, "uxtheme.dll") || !slices.Contains(names, "dwmapi.dll") {
				t.Fatal("the two DLLs that Wails is known to load by their bare names are not planted")
			}
			system32Alone(t, dir) // in this very folder the watching sees a planted DLL when one is loaded
		}
		for _, v := range verbs {
			if v.window && !onGitHub {
				continue
			}
			var until func(uint32, []string) bool
			var pages time.Time // when WebView2's process for the page was first seen
			if v.window {
				until = func(pid uint32, loaded []string) bool {
					if pages.IsZero() && webViewRuns(t, pid) {
						pages = time.Now()
					}
					return !pages.IsZero() && time.Since(pages) > 5*time.Second
				}
			}
			r := watch(t, exe, v.args, env, 3*time.Minute, until)
			for _, p := range r.loaded {
				if strings.EqualFold(filepath.Dir(p), system32(t)) {
					names = append(names, filepath.Base(p))
				}
			}
			t.Logf("planted %v, %s: %d DLLs, ended by itself %v, exit %d; %.200s", planted, v.name, len(r.loaded), r.ended, r.exit, r.output)
			if got := r.beside(t, dir); len(got) > 0 {
				t.Errorf("%s loads %s from the folder of the download", v.name, strings.Join(got, ", "))
			}
			if len(r.loaded) < 3 {
				t.Errorf("%s: only %q seen; the watching is blind", v.name, r.loaded)
			}
			// 0 or 1: the plan ran, with or without a step that found something missing on this Windows (elevate.ExitOK).
			if v.args[0] == "--elevated" && onGitHub && r.exit > 1 {
				t.Errorf("%s ended with %d before its first step: %s", v.name, r.exit, r.output)
			}
			if v.window && (pages.IsZero() || r.ended) {
				t.Errorf("%s: WebView2 came up %v, ended by itself %v (exit %d): %s", v.name, !pages.IsZero(), r.ended, r.exit, r.output)
			}
		}
	}
}

// ownAsAdministrators makes this process's programs own what they create as the Administrators group does, which is what
// Windows' prompt gives an administrator. GitHub's account is the built-in one, whose files are its own, and the
// administrator phase refuses a folder that belongs to one person.
func ownAsAdministrators(t *testing.T) {
	t.Helper()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	owner := struct{ Owner *windows.SID }{admins} // TOKEN_OWNER
	if err := windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner))); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(admins)
}

// webViewRuns: a msedgewebview2.exe runs below the program, with processes of its own, as it has once it shows a page.
func webViewRuns(t *testing.T, pid uint32) bool {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	var browser []uint32
	parents := map[uint32]int{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "msedgewebview2.exe") {
			parents[e.ParentProcessID]++
			if e.ParentProcessID == pid {
				browser = append(browser, e.ProcessID)
			}
		}
	}
	return slices.ContainsFunc(browser, func(b uint32) bool { return parents[b] >= 2 })
}
