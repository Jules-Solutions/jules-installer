// Package setup — launch.go handles launching Claude Code in the vault directory.
package setup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/audit"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// LaunchClaudeCode opens a new terminal window with Claude Code running in vaultPath.
// Returns an error if the launch fails, in which case the caller should display
// the manual command as a fallback.
func LaunchClaudeCode(vaultPath string) error {
	claude, err := audit.FindClaude()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "windows":
		return launchWindows(vaultPath, claude).Start()
	case "darwin":
		return launchMacOS(vaultPath, claude)
	default:
		return launchLinux(vaultPath, claude)
	}
}

// ManualLaunchInstructions returns the instructions the user should follow
// if the automatic launch failed.
func ManualLaunchInstructions(vaultPath string) string {
	return fmt.Sprintf("To start Claude Code manually:\n  cd %s\n  claude", vaultPath)
}

// launchWindows opens a new cmd.exe window in vaultPath that runs claude; /k keeps the window open after claude exits.
// The folder and the PATH go in as the new window's own, never through cmd's command line, whose quoting breaks them.
func launchWindows(vaultPath, claude string) *exec.Cmd {
	cmd := exec.Command("cmd", "/d", "/c", "start", "Claude Code", "cmd", "/k", "claude")
	cmd.Dir = vaultPath
	cmd.Env = append(withoutEnv(os.Environ(), "PATH"), "PATH="+filepath.Dir(claude)+string(os.PathListSeparator)+proc.CurrentPath())
	return cmd
}

// withoutEnv is env without the variable name, in any spelling.
func withoutEnv(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !strings.EqualFold(k, name) {
			out = append(out, kv)
		}
	}
	return out
}

// shellCommand starts claude in vaultPath, for a POSIX shell.
func shellCommand(vaultPath, claude string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	return "cd " + quote(vaultPath) + " && " + quote(claude)
}

// terminalScript asks macOS's Terminal to run command in a new window.
func terminalScript(command string) string {
	return `tell application "Terminal" to do script "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(command) + `"`
}

// launchMacOS opens the default Terminal.app, changes to vaultPath, and runs claude.
func launchMacOS(vaultPath, claude string) error {
	// Use osascript to tell Terminal to open a new window running our command.
	cmd := exec.Command("osascript", "-e", terminalScript(shellCommand(vaultPath, claude)))
	if err := cmd.Start(); err != nil {
		// Fallback: try open -a Terminal (opens Terminal at default dir, no command).
		return exec.Command("open", "-a", "Terminal", vaultPath).Start()
	}
	return nil
}

// launchLinux tries common terminal emulators in preference order.
// Each is tried with an -e flag (or equivalent) to run claude in the vault dir.
func launchLinux(vaultPath, claude string) error {
	type termSpec struct {
		bin  string
		args []string
	}

	// Build the shell command: cd into vault and run claude.
	shellCmd := shellCommand(vaultPath, claude)

	terminals := []termSpec{
		// GNOME Terminal
		{"gnome-terminal", []string{"--working-directory=" + vaultPath, "--", "bash", "-c", shellCmd + "; exec bash"}},
		// KDE Konsole
		{"konsole", []string{"--workdir", vaultPath, "-e", "bash", "-c", shellCmd + "; exec bash"}},
		// xfce4-terminal
		{"xfce4-terminal", []string{"--working-directory=" + vaultPath, "-x", "bash", "-c", shellCmd + "; exec bash"}},
		// xterm (widely available fallback)
		{"xterm", []string{"-e", "bash", "-c", shellCmd + "; exec bash"}},
		// kitty
		{"kitty", []string{"bash", "-c", shellCmd + "; exec bash"}},
		// alacritty
		{"alacritty", []string{"--working-directory", vaultPath, "-e", "bash", "-c", shellCmd + "; exec bash"}},
		// wezterm
		{"wezterm", []string{"start", "--cwd", vaultPath, "bash", "-c", shellCmd}},
	}

	for _, t := range terminals {
		if _, err := exec.LookPath(t.bin); err != nil {
			continue // not installed
		}
		cmd := exec.Command(t.bin, t.args...)
		if err := cmd.Start(); err == nil {
			return nil
		}
	}

	return fmt.Errorf("no supported terminal emulator found (tried gnome-terminal, konsole, xfce4-terminal, xterm, kitty, alacritty, wezterm)")
}
