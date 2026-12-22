// Package audit detects the user's development environment before installation.
package audit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Status values for a Check result.
const (
	StatusPass = "pass"
	StatusFail = "fail"
	StatusWarn = "warn"
	StatusSkip = "skip"
)

// Check holds the result of a single environment check.
type Check struct {
	Name    string // Human-readable check name (e.g. "Git")
	Status  string // One of: pass, fail, warn, skip
	Version string // Detected version string, empty if not found
	Detail  string // Additional detail or error message
}

// Installable returns true if there's an install function for this check
// and it needs installing (status is fail or warn).
func (c Check) Installable() bool {
	if c.Status == StatusPass || c.Status == StatusSkip {
		return false
	}
	_, ok := installers[c.Name]
	return ok
}

// Tier-aware severity.
//
// Tier 1 (full local install) treats Python/uv/Docker as critical — without
// them, jules-local won't install and the full runtime won't work.
//
// Tier 2 (remote MCP only) only needs Claude Code to be functional; Python,
// Docker, Node, Git, SSH, and editors are all nice-to-have. A missing tool
// should be visible in the audit but NOT flagged as a hard fail, and we
// shouldn't offer to auto-install it for a user who explicitly chose the
// minimal path.

// tier2Critical is the set of check names that a Tier 2 user genuinely needs.
// Anything not in this set gets demoted from fail → warn for Tier 2 display.
var tier2Critical = map[string]bool{
	"Platform":    true, // metadata, always pass
	"Claude Code": true, // THE consumer of the MCP config we're about to write
	"Disk Space":  true, // sanity check — ~/.claude.json still needs to be writable
}

// StatusForTier returns the effective status for display purposes, adjusted
// for the onboarding tier. Pass Tier == "" to fall back to raw status.
func (c Check) StatusForTier(tier string) string {
	// Tier 1 or unset → raw status
	if tier != "tier2" {
		return c.Status
	}
	// Tier 2 — non-critical fails become warns.
	if c.Status == StatusFail && !tier2Critical[c.Name] {
		return StatusWarn
	}
	return c.Status
}

// InstallableForTier returns true only if the check is (a) installable AND
// (b) matters for the given tier. Tier 2 users don't get offered a Python
// install they don't need.
func (c Check) InstallableForTier(tier string) bool {
	if !c.Installable() {
		return false
	}
	if tier == "tier2" && !tier2Critical[c.Name] {
		return false
	}
	return true
}

// CountInstallableForTier counts checks that should be offered for auto-install
// given the chosen tier.
func CountInstallableForTier(checks []Check, tier string) int {
	n := 0
	for _, c := range checks {
		if c.InstallableForTier(tier) {
			n++
		}
	}
	return n
}

// InstallMissingForTier runs installers only for checks that are tier-relevant.
// For Tier 2 this is a narrow set (effectively just Claude Code).
func InstallMissingForTier(checks []Check, tier string) []InstallResult {
	var results []InstallResult
	for _, c := range checks {
		if !c.InstallableForTier(tier) {
			continue
		}
		fn := installers[c.Name]
		err := fn()
		if err != nil {
			results = append(results, InstallResult{Name: c.Name, Success: false, Detail: err.Error()})
		} else {
			results = append(results, InstallResult{Name: c.Name, Success: true, Detail: "installed"})
		}
	}
	return results
}

// RunAudit runs all environment checks concurrently and returns their results
// in a fixed display order.
func RunAudit() []Check {
	type indexedCheck struct {
		idx   int
		check Check
	}

	fns := []func() Check{
		CheckPlatform, // 0
		CheckGit,      // 1
		CheckDocker,   // 2
		CheckPython,   // 3
		CheckNode,     // 4
		CheckClaude,   // 5
		CheckEditors,  // 6
		CheckSSH,      // 7
		CheckDisk,     // 8
	}

	ch := make(chan indexedCheck, len(fns))
	for i, fn := range fns {
		go func(idx int, f func() Check) {
			ch <- indexedCheck{idx, f()}
		}(i, fn)
	}

	checks := make([]Check, len(fns))
	for range fns {
		r := <-ch
		checks[r.idx] = r.check
	}
	return checks
}

// CountInstallable returns how many checks can be auto-installed.
func CountInstallable(checks []Check) int {
	n := 0
	for _, c := range checks {
		if c.Installable() {
			n++
		}
	}
	return n
}

// InstallResult holds the outcome of an install attempt.
type InstallResult struct {
	Name    string
	Success bool
	Detail  string
}

// InstallMissing runs the installer for every check that needs it.
// Returns results in the same order.
func InstallMissing(checks []Check) []InstallResult {
	var results []InstallResult
	for _, c := range checks {
		if !c.Installable() {
			continue
		}
		fn := installers[c.Name]
		err := fn()
		if err != nil {
			results = append(results, InstallResult{Name: c.Name, Success: false, Detail: err.Error()})
		} else {
			results = append(results, InstallResult{Name: c.Name, Success: true, Detail: "installed"})
		}
	}
	return results
}

// --- Installer registry ---
// Each audit file registers its install function here.

var installers = map[string]func() error{
	"Git":         installGit,
	"Docker":      installDocker,
	"Python":      installPython,
	"Node.js":     installNode,
	"Claude Code": installClaude,
	"Editors":     installEditors,
	"SSH Keys":    installSSHKeys,
}

// --- Platform install helpers ---

// runInstallCmd runs a command and returns a friendly error if it fails.
func runInstallCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w\n%s", name, err, string(out))
	}
	return nil
}

// hasCommand checks if a command is available on PATH.
func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// --- Per-tool install functions ---

func installGit() error {
	switch runtime.GOOS {
	case "windows":
		return runInstallCmd("winget", "install", "--id", "Git.Git", "-e", "--accept-source-agreements", "--accept-package-agreements")
	case "darwin":
		if hasCommand("brew") {
			return runInstallCmd("brew", "install", "git")
		}
		// xcode-select --install triggers git install on macOS
		return runInstallCmd("xcode-select", "--install")
	default:
		if hasCommand("apt-get") {
			return runInstallCmd("sudo", "apt-get", "install", "-y", "git")
		}
		if hasCommand("dnf") {
			return runInstallCmd("sudo", "dnf", "install", "-y", "git")
		}
		return fmt.Errorf("install git manually: https://git-scm.com")
	}
}

func installDocker() error {
	switch runtime.GOOS {
	case "windows":
		return runInstallCmd("winget", "install", "--id", "Docker.DockerDesktop", "-e", "--accept-source-agreements", "--accept-package-agreements")
	case "darwin":
		if hasCommand("brew") {
			return runInstallCmd("brew", "install", "--cask", "docker")
		}
		return fmt.Errorf("install Docker Desktop: https://docker.com/get-started")
	default:
		// Docker's official install script
		return fmt.Errorf("install Docker: https://docs.docker.com/engine/install/")
	}
}

func installPython() error {
	switch runtime.GOOS {
	case "windows":
		// Install Python, then uv
		if err := runInstallCmd("winget", "install", "--id", "Python.Python.3.13", "-e", "--accept-source-agreements", "--accept-package-agreements"); err != nil {
			return err
		}
		return InstallUV()
	case "darwin":
		if hasCommand("brew") {
			if err := runInstallCmd("brew", "install", "python"); err != nil {
				return err
			}
		}
		return InstallUV()
	default:
		if hasCommand("apt-get") {
			if err := runInstallCmd("sudo", "apt-get", "install", "-y", "python3", "python3-pip"); err != nil {
				return err
			}
		}
		return InstallUV()
	}
}

// InstallUV installs uv for the current user with its own installer (docs.astral.sh/uv).
func InstallUV() error {
	name, args := webInstallCommand(runtime.GOOS, "https://astral.sh/uv/install.ps1", "sh", "https://astral.sh/uv/install.sh")
	return runWebInstaller(name, args)
}

func runWebInstaller(name string, args []string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = withoutPSModulePath(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w\n%s", name, err, out)
	}
	return nil
}

// withoutPSModulePath is env for a Windows PowerShell child. PowerShell 7 puts its own module folders in
// PSModulePath, and a powershell.exe that inherits them through this program cannot load its own modules: uv's
// installer then stops at Get-ExecutionPolicy. Without the variable powershell.exe uses its own folders.
func withoutPSModulePath(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, "PSModulePath")
	})
}

// webInstallCommand runs a tool's own installer from its address. On Windows uv's refuses to run under the execution
// policy a new PC has (Restricted), so this one process bypasses it, as uv's documentation does. The PC's policy does
// not change. Elsewhere shell runs the script at url.
func webInstallCommand(goos, ps1, shell, url string) (string, []string) {
	if goos == "windows" {
		return "powershell", []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "irm " + ps1 + " | iex"}
	}
	return shell, []string{"-c", "curl -LsSf " + url + " | " + shell}
}

func installNode() error {
	switch runtime.GOOS {
	case "windows":
		if err := runInstallCmd("winget", "install", "--id", "OpenJS.NodeJS.LTS", "-e", "--accept-source-agreements", "--accept-package-agreements"); err != nil {
			return err
		}
		// pnpm via corepack
		return runInstallCmd("corepack", "enable")
	case "darwin":
		if hasCommand("brew") {
			if err := runInstallCmd("brew", "install", "node"); err != nil {
				return err
			}
			return runInstallCmd("corepack", "enable")
		}
		return fmt.Errorf("install Node.js: https://nodejs.org")
	default:
		if hasCommand("apt-get") {
			if err := runInstallCmd("sudo", "apt-get", "install", "-y", "nodejs", "npm"); err != nil {
				return err
			}
			return runInstallCmd("corepack", "enable")
		}
		return fmt.Errorf("install Node.js: https://nodejs.org")
	}
}

// installClaude installs Claude Code with its own installer (code.claude.com/docs/en/setup), for the current user. It
// needs neither Node.js nor npm, which a new PC does not have.
func installClaude() error {
	name, args := webInstallCommand(runtime.GOOS, "https://claude.ai/install.ps1", "bash", "https://claude.ai/install.sh")
	return runWebInstaller(name, args)
}

func installEditors() error {
	// Install Obsidian (recommended) + VS Code.
	var lastErr error
	switch runtime.GOOS {
	case "windows":
		// Try both — either failing is not fatal.
		if err := runInstallCmd("winget", "install", "--id", "Obsidian.Obsidian", "-e", "--accept-source-agreements", "--accept-package-agreements"); err != nil {
			lastErr = err
		}
		if err := runInstallCmd("winget", "install", "--id", "Microsoft.VisualStudioCode", "-e", "--accept-source-agreements", "--accept-package-agreements"); err != nil {
			lastErr = err
		}
	case "darwin":
		if hasCommand("brew") {
			if err := runInstallCmd("brew", "install", "--cask", "obsidian"); err != nil {
				lastErr = err
			}
			if err := runInstallCmd("brew", "install", "--cask", "visual-studio-code"); err != nil {
				lastErr = err
			}
		} else {
			return fmt.Errorf("install Homebrew first: https://brew.sh")
		}
	default:
		return fmt.Errorf("install Obsidian: https://obsidian.md — VS Code: https://code.visualstudio.com")
	}
	return lastErr
}

func installSSHKeys() error {
	// Generate an ed25519 key with no passphrase (user can add one later).
	if !hasCommand("ssh-keygen") {
		return fmt.Errorf("ssh-keygen not found — install OpenSSH")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return runInstallCmd("ssh-keygen", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "id_ed25519"))
}
