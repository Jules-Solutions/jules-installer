package dllpath

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	build := exec.Command("go", "build", "-o", exe, "./cmd/jules-setup")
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
// phase. Beside it lies Windows' own copy of every DLL that the program's file names and of every one that a run without
// them loaded from System32, and the files of planted.Files.
//
// Built as this release is, without the window. The administrator phase gets an empty plan; nothing in this build starts it.
func TestNoVerbLoadsADLLBesideTheProgram(t *testing.T) {
	exe, dir := program(t)
	plan := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(plan, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	env := append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), "LOCALAPPDATA=") }), "LOCALAPPDATA="+local)
	verbs := []struct {
		name string
		args []string
	}{
		{"the version", []string{"--version"}},
		{"the terminal installer, refused", []string{"--tier", "none"}},
		{"the administrator phase", []string{"--elevated", plan}},
		{"the gate's status", []string{"gate", "status"}},
		{"the gate's service", []string{"gate", "run"}},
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
			r := watch(t, exe, v.args, env, 3*time.Minute, nil)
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
		}
	}
}

// The terminal installer asks for the tools on this PC: each comes from the PATH, whatever folder the program is started in.
func TestToolsComeFromThePath(t *testing.T) {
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
		t.Errorf("not every tool came from the PATH: %s", b)
	}
}

// ofWindows are the names among them that Windows has.
func ofWindows(t *testing.T, names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		_, err := os.Stat(filepath.Join(system32(t), n))
		return err != nil
	})
}
