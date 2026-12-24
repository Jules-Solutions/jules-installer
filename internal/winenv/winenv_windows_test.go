package winenv

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/winenv/winenvtest"
)

// Windows PowerShell started by Command uses Windows' own modules, whatever the module path of the process says.
func TestCommandUsesWindowsOwnModules(t *testing.T) {
	winenvtest.Elevated(t)
	dir := t.TempDir()
	own := filepath.Join(dir, "NetSecurity")
	if err := os.Mkdir(own, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "NetSecurity.psm1"), []byte("# another module of the same name\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PSModulePath", dir+";"+os.Getenv("PSModulePath"))
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	ps := filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe")
	args := []string{"-NoProfile", "-NonInteractive", "-Command", "Import-Module NetSecurity; (Get-Module NetSecurity).ModuleBase"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	base := func(cmd *exec.Cmd) string {
		t.Helper()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// the control: with the environment of the process, the other one is found
	if got := base(exec.CommandContext(ctx, ps, args...)); !strings.EqualFold(filepath.Base(filepath.Dir(got)), filepath.Base(dir)) {
		t.Fatalf("the process's own module path does not lead to %s, but to %s: this test is blind", dir, got)
	}
	cmd, done, err := Command(ctx, ps, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if got, want := base(cmd), filepath.Join(sys, "WindowsPowerShell", "v1.0", "Modules", "NetSecurity"); !strings.EqualFold(got, want) {
		t.Errorf("the module comes from %s, want %s", got, want)
	}
	// Windows PowerShell can add a folder to the path it is given: it adds none to this one
	cmd, done2, err := Command(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", "$env:PSModulePath")
	if err != nil {
		t.Fatal(err)
	}
	defer done2()
	given := variable(cmd, "PSModulePath")
	if got := base(cmd); given == "" || got != given {
		t.Errorf("PowerShell searches %s, given was %s", got, given)
	}
}

// On every PC, the module path stays as it is given: Windows PowerShell's own rule, asked for a PC whose machine-wide
// value is the same as ours but for the backslash at the end, for an ordinary one, and for one without a value.
func TestModulePathIsLeftAlone(t *testing.T) {
	f, err := KnownFolders()
	if err != nil {
		t.Fatal(err)
	}
	ours := variable(&exec.Cmd{Env: f.Build(nil, f.System)}, "PSModulePath")
	same, ok := strings.CutSuffix(ours, `\`)
	if !ok {
		t.Fatalf("%s has no backslash at its end", ours)
	}
	a, b, _ := strings.Cut(same, ";")
	path := func(given, machine string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, filepath.Join(f.System, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command",
			`[Management.Automation.ModuleIntrinsics]::GetModulePath('`+given+`', '`+machine+`', 'C:\account\Modules')`).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// the control: without the backslash, the account's folder is added on such a PC
	if got := path(same, same); !strings.Contains(got, `C:\account\Modules`) {
		t.Fatalf("PowerShell makes %s of the machine's own value: this test is blind", got)
	}
	for _, machine := range []string{same, b + ";" + a, ""} {
		if got := path(ours, machine); got != ours {
			t.Errorf("the machine has %q: PowerShell makes %s of %s", machine, got, ours)
		}
	}
}

// variable is the value of name in the environment cmd was given.
func variable(cmd *exec.Cmd, name string) string {
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// strangers reads p's owner and permissions from Windows, and returns whom they let in besides SYSTEM and the
// Administrators.
func strangers(t *testing.T, p string) (others []string, sddl string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	sddl = sd.String()
	who := regexp.MustCompile(`O:(BA|SY|S-[0-9-]+|[A-Z]{2})|\(A;[^)]*;([^;)]+)\)`).FindAllStringSubmatch(sddl, -1)
	if len(who) < 2 {
		t.Fatalf("%s: no owner or no permission in %q", p, sddl)
	}
	for _, m := range who {
		if w := m[1] + m[2]; w != "BA" && w != "SY" {
			others = append(others, w)
		}
	}
	return others, sddl
}

// Every program gets a temporary folder of its own, which only the Administrators and SYSTEM open. The program can
// write there, and the folder is gone when done has run.
func TestCommandsTemporaryFolder(t *testing.T) {
	winenvtest.Elevated(t)
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	// the control: the reader names the others where there are some
	if others, sddl := strangers(t, sys); len(others) == 0 {
		t.Fatalf("nobody but the Administrators and SYSTEM is in %s: this test is blind", sddl)
	}
	seen := map[string]bool{}
	for range 2 {
		cmd, done, err := Command(context.Background(), filepath.Join(sys, "cmd.exe"), "/d", "/c", "cd /d %TEMP% && echo x>written && cd")
		if err != nil {
			t.Fatal(err)
		}
		tmp := variable(cmd, "TEMP")
		if tmp == "" || tmp != variable(cmd, "TMP") || seen[tmp] {
			t.Fatalf("TEMP %q, TMP %q, earlier %v: want one new folder", tmp, variable(cmd, "TMP"), seen)
		}
		seen[tmp] = true
		others, sddl := strangers(t, tmp)
		if len(others) > 0 || !strings.HasPrefix(sddl, "O:BA") || !strings.Contains(sddl, "D:P") {
			t.Errorf("%s lets in %v: %s", tmp, others, sddl)
		}
		if out, err := cmd.CombinedOutput(); err != nil || !strings.EqualFold(strings.TrimSpace(string(out)), tmp) {
			t.Errorf("the program in %s: %v %s", tmp, err, out)
		}
		if _, err := os.Stat(filepath.Join(tmp, "written")); err != nil {
			t.Errorf("the program could not write there: %v", err)
		}
		done()
		if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there: %v", tmp, err)
		}
	}
}

// Command passes on no variable of the process, starts in System32, and wants a full path.
func TestCommandBuildsTheEnvironment(t *testing.T) {
	winenvtest.Elevated(t)
	t.Setenv("SSH_SOMETHING", "from the process")
	t.Setenv("ProgramData", t.TempDir())
	t.Setenv("USERPROFILE", `C:\from the process`)
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmd, done, err := Command(context.Background(), filepath.Join(sys, "cmd.exe"), "/d", "/c", "set & cd")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	f, err := KnownFolders()
	if err != nil {
		t.Fatal(err)
	}
	out := strings.ToLower(strings.ReplaceAll(string(b), "\r\n", "\n"))
	for _, want := range []string{"programdata=" + f.ProgramData + "\n", "temp=" + filepath.Join(filepath.Dir(sys), "Temp") + `\jules-`, "\n" + sys + "\n"} {
		if !strings.Contains(out, strings.ToLower(want)) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "ssh_something") || strings.Contains(out, "from the process") {
		t.Errorf("a variable of the process reaches the program:\n%s", out)
	}
	if _, _, err := Command(context.Background(), "cmd.exe"); err == nil {
		t.Error("a program without its full path is accepted")
	}
}
