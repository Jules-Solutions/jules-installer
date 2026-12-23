package winenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Windows PowerShell started by Command uses Windows' own modules, whatever the module path of the process says.
func TestCommandUsesWindowsOwnModules(t *testing.T) {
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
	cmd, err := Command(ctx, ps, args...)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := base(cmd), filepath.Join(sys, "WindowsPowerShell", "v1.0", "Modules", "NetSecurity"); !strings.EqualFold(got, want) {
		t.Errorf("the module comes from %s, want %s", got, want)
	}
	// Windows PowerShell can add a folder to the path it is given: it adds none to this one
	if cmd, err = Command(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", "$env:PSModulePath"); err != nil {
		t.Fatal(err)
	}
	given := ""
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, "PSModulePath="); ok {
			given = v
		}
	}
	if got := base(cmd); given == "" || got != given {
		t.Errorf("PowerShell searches %s, given was %s", got, given)
	}
}

// Command passes on no variable of the process, starts in System32, and wants a full path.
func TestCommandBuildsTheEnvironment(t *testing.T) {
	t.Setenv("SSH_SOMETHING", "from the process")
	t.Setenv("ProgramData", t.TempDir())
	t.Setenv("USERPROFILE", `C:\from the process`)
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := Command(context.Background(), filepath.Join(sys, "cmd.exe"), "/d", "/c", "set & cd")
	if err != nil {
		t.Fatal(err)
	}
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	f, err := KnownFolders()
	if err != nil {
		t.Fatal(err)
	}
	out := strings.ToLower(strings.ReplaceAll(string(b), "\r\n", "\n"))
	for _, want := range []string{"programdata=" + f.ProgramData + "\n", "temp=" + filepath.Join(filepath.Dir(sys), "Temp") + "\n", "\n" + sys + "\n"} {
		if !strings.Contains(out, strings.ToLower(want)) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "ssh_something") || strings.Contains(out, "from the process") {
		t.Errorf("a variable of the process reaches the program:\n%s", out)
	}
	if _, err := Command(context.Background(), "cmd.exe"); err == nil {
		t.Error("a program without its full path is accepted")
	}
}
