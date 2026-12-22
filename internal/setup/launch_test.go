package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The macOS window: the shell's command is one AppleScript string, whatever the vault's name holds.
func TestTerminalScript(t *testing.T) {
	command := shellCommand(`/Users/a/It's "my" vault`, "/Users/a/.local/bin/claude")
	if want := `cd '/Users/a/It'\''s "my" vault' && '/Users/a/.local/bin/claude'`; command != want {
		t.Fatalf("shell command %s, want %s", command, want)
	}
	want := `tell application "Terminal" to do script "cd '/Users/a/It'\\''s \"my\" vault' && '/Users/a/.local/bin/claude'"`
	if got := terminalScript(command); got != want {
		t.Errorf("AppleScript %s, want %s", got, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	vault := filepath.Join(t.TempDir(), `It's "my" $HOME vault`)
	if err := os.Mkdir(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "-c", shellCommand(vault, "pwd")).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) == "" || filepath.Base(strings.TrimSpace(string(out))) != filepath.Base(vault) {
		t.Errorf("the shell runs in %q, %v; want %s", out, err, vault)
	}
}

// The Windows window opens in the vault and finds the Claude Code that was installed a minute ago. It opens a real
// window, so it runs only in CI.
func TestLaunchWindowsOpensTheVault(t *testing.T) {
	if runtime.GOOS != "windows" || os.Getenv("CI") == "" {
		t.Skip("opens a window: Windows in CI only")
	}
	bin := t.TempDir()
	vault := filepath.Join(t.TempDir(), "Jörg & Söhne, my vault")
	if err := os.Mkdir(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(bin, "claude.cmd")
	if err := os.WriteFile(claude, []byte("@echo here> here.txt\r\n@exit\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := launchWindows(vault, claude).Run(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if isFile(filepath.Join(vault, "here.txt")) {
			time.Sleep(time.Second) // the window closes: its folder can go
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("claude did not run in the vault")
		}
	}
}
