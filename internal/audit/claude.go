// Package audit — claude.go checks for Claude Code CLI.
package audit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// FindClaude is the path of Claude Code: in the PATH as it is now, or where its own installer puts it. The PATH of this
// process, and of the terminal that started it, is older than a Claude Code installed a minute ago.
func FindClaude() (string, error) {
	if p, err := proc.LookPath("claude"); err == nil {
		return p, nil
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name = "claude.exe"
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	// Installed through npm it is a claude.cmd on Windows, which proc.LookPath leaves out.
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	return "", errors.New("Claude Code is not installed. Get it at https://claude.ai/download")
}

// CheckClaude verifies Claude Code is installed. This is a critical
// dependency — the entire platform is operated through Claude Code.
func CheckClaude() Check {
	claude, err := FindClaude()
	var out []byte
	if err == nil {
		out, err = exec.Command(claude, "--version").Output()
	}
	if err != nil {
		return Check{
			Name:   "Claude Code",
			Status: StatusFail,
			Detail: "not found — install at https://claude.ai/download",
		}
	}

	version := strings.TrimSpace(string(out))
	// Output may be "claude 1.0.33" or just a version string.
	version = strings.TrimPrefix(version, "claude ")

	return Check{Name: "Claude Code", Status: StatusPass, Version: version}
}
