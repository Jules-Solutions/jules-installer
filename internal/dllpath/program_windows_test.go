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

	"github.com/Jules-Solutions/jules-installer/internal/dllpath/planted"
)

// onGitHub: this is GitHub's machine, which is thrown away afterwards.
var onGitHub = os.Getenv("GITHUB_ACTIONS") == "true"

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
// names and of every one that a run without them loaded from System32, and the files of planted.Files.
//
// Built as the release is (gui.WindowBuildTags). On GitHub's machine, which is thrown away, the two verbs that open a
// window run as well, and the administrator phase with two real steps; elsewhere it is refused for want of rights.
func TestNoVerbLoadsADLLBesideTheProgram(t *testing.T) {
	exe, dir := program(t)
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
	names := append(dllNames(t, exe), "uxtheme.dll", "dwmapi.dll", "comctl32.dll", "gdiplus.dll", notWindows)
	for _, beside := range []bool{false, true} {
		if beside {
			slices.Sort(names)
			names = plant(t, dir, slices.Compact(names))
			t.Logf("%d DLLs beside the program, those of Windows: %s", len(names), strings.Join(ofWindows(t, names), " "))
			if !slices.Contains(names, "uxtheme.dll") || !slices.Contains(names, "dwmapi.dll") {
				t.Fatal("the two DLLs that Wails is known to load by their bare names are not planted")
			}
			system32Alone(t, dir) // in this very folder the watching sees a planted DLL when one is loaded
			if err := planted.Files(exe); err != nil {
				t.Fatal(err)
			}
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
			t.Logf("files beside it %v, %s: %d DLLs, ended by itself %v, exit %d; %.200s", beside, v.name, len(r.loaded), r.ended, r.exit, r.output)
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

// The program itself, double-clicked in Downloads: the terminal installer asks for the tools on this PC, among them two that
// npm installed, which call "node". The node.exe beside the program does not run; the one in the PATH does.
func TestNoToolFromTheFolderOfTheDownload(t *testing.T) {
	exe, dir := program(t)
	bin, home := t.TempDir(), t.TempDir()
	src := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(src, []byte(`package main

import (
	"fmt"
	"os"
)

func main() {
	me, _ := os.Executable()
	f, err := os.OpenFile(os.Getenv("NODE_RAN"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintln(f, me)
		f.Close()
	}
	fmt.Println("v1.2.3")
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{bin, dir} {
		if out, err := exec.Command("go", "build", "-o", filepath.Join(to, "node.exe"), src).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, tool := range []string{"claude.cmd", "pnpm.cmd"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("@node\r\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(home, ".config", "jules", "config.toml")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("[auth]\napi_key = \"dck_not_a_key\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(home, "ran.txt")
	cmd := exec.Command(exe, "--yes", "--tier", "2")
	cmd.Dir = dir
	cmd.Env = []string{"USERPROFILE=" + home, "LOCALAPPDATA=" + filepath.Join(home, "Local"), "APPDATA=" + filepath.Join(home, "Roaming"), "TEMP=" + home, "TMP=" + home,
		"SystemRoot=" + os.Getenv("SystemRoot"), "ComSpec=" + filepath.Join(system32(t), "cmd.exe"), "PATHEXT=.COM;.EXE;.BAT;.CMD", "PATH=" + bin + ";" + system32(t),
		"JULES_NO_UPDATE=1", "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NODE_RAN=" + ran} // it reaches no server
	out, err := cmd.CombinedOutput()
	if !strings.Contains(string(out), "Audit:") {
		t.Fatalf("the program did not ask for the tools: %v: %s", err, out)
	}
	b, err := os.ReadFile(ran)
	if err != nil {
		t.Fatalf("no node.exe ran: %v: %s", err, out)
	}
	t.Logf("these ran:\n%s", b)
	// node itself, and through pnpm; through claude.cmd only on a PC that has no claude.exe of its own, as GitHub's
	if n := strings.Count(string(b), "\n"); n < 2 || onGitHub && n < 3 {
		t.Errorf("a node.exe ran %d times", n)
	}
	if beside := strings.ToLower(filepath.Base(dir) + `\node.exe`); strings.Contains(strings.ToLower(string(b)), beside) {
		t.Errorf("the node.exe from the folder of the download ran: %s", b)
	}
}

// ofWindows are the names among them that Windows has.
func ofWindows(t *testing.T, names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		_, err := os.Stat(filepath.Join(system32(t), n))
		return err != nil
	})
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
