// Package setup — vault.go handles downloading/scaffolding the user's vault.
package setup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/config"
)

// ScaffoldParams holds user-specific values substituted into vault templates.
type ScaffoldParams struct {
	UserName string // e.g. "Alice"
	VaultName string // e.g. "Alice.Life"
	UserEmail string
	APIURL   string // e.g. "https://api.jules.solutions"
	MCPURL   string // empty: config.MCPURL
	APIKey   string // e.g. "dck_..."
}

// DownloadVault attempts to set up the vault at the given path.
// Tries strategies in order: existing dir → git clone → empty scaffold.
// Returns the method used ("existing", "git_clone", "scaffold") and any error.
func DownloadVault(vaultPath string) (string, error) {
	return DownloadVaultWithParams(vaultPath, ScaffoldParams{})
}

// DownloadVaultWithParams is the full version that accepts scaffold parameters
// for template substitution in the fallback scaffold path.
func DownloadVaultWithParams(vaultPath string, params ScaffoldParams) (string, error) {
	// Derive username and vault name from path if not supplied.
	if params.VaultName == "" {
		params.VaultName = filepath.Base(vaultPath)
	}
	if params.UserName == "" {
		name := params.VaultName
		// Strip ".Life" suffix to get username.
		if strings.HasSuffix(name, ".Life") {
			name = name[:len(name)-5]
		}
		params.UserName = name
	}

	// Apply defaults for service URLs.
	if params.APIURL == "" {
		params.APIURL = config.APIURL
	}
	params.MCPURL = config.EffectiveMCPURL(params.MCPURL)

	// Strategy 0: vault directory already exists (re-run case).
	if info, err := os.Stat(vaultPath); err == nil && info.IsDir() {
		// Check if it has content (not just an empty dir).
		entries, _ := os.ReadDir(vaultPath)
		if len(entries) > 0 && !onlyMCPFiles(vaultPath, entries) {
			return "existing", nil
		}
	}

	// Strategy 1: git clone via SSH (requires git + SSH keys + GitHub access).
	if hasGit() {
		// Try SSH clone from org repo.
		username := params.UserName
		repoSSH := fmt.Sprintf("git@github.com:Jules-Solutions/%s-vault.git", username)
		err := gitClone(repoSSH, vaultPath)
		if err == nil {
			return "git_clone", nil
		}

		// Try HTTPS clone (might work if user has gh credential helper).
		repoHTTPS := fmt.Sprintf("https://github.com/Jules-Solutions/%s-vault.git", username)
		err = gitClone(repoHTTPS, vaultPath)
		if err == nil {
			return "git_clone", nil
		}
	}

	// Strategy 2: scaffold a functional vault structure (offline fallback).
	if err := scaffoldVault(vaultPath, params); err != nil {
		return "", fmt.Errorf("scaffold failed: %w", err)
	}
	return "scaffold", nil
}

// onlyMCPFiles: the folder holds nothing but files WriteMCPConfigForTier writes. That is a vault whose setup failed:
// v0.4.0 wrote the MCP config into it all the same, and took it for a finished vault the next time. The files may also
// be the user's own, for nothing tells the two apart: the scaffold goes in around them and leaves them as they are.
func onlyMCPFiles(vaultPath string, entries []os.DirEntry) bool {
	for _, e := range entries {
		switch e.Name() {
		case ".mcp.json", ".gitignore":
		case ".claude":
			inner, err := os.ReadDir(filepath.Join(vaultPath, ".claude"))
			if err != nil || len(inner) > 1 || len(inner) == 1 && inner[0].Name() != "settings.json" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// hasGit checks if git is available.
func hasGit() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// gitClone runs git clone with depth=1, and never asks anything: most users have no such repository, and the scaffold
// takes over when the clone fails. Without this a PC that has git stops at ssh's host-key question or at Git Credential
// Manager's GitHub sign-in window, for a repository the user has never heard of. git's own messages would land in the
// middle of the terminal screen, so they are not shown.
func gitClone(repoURL, targetDir string) error {
	cmd := exec.Command("git", "clone", "--depth=1", repoURL, targetDir)
	cmd.Env = quietGitEnv(os.Environ(), sshCommand())
	return cmd.Run()
}

// sshCommand is the ssh the user's git uses: the environment's, his configuration's, or plain ssh.
func sshCommand() string {
	if c := os.Getenv("GIT_SSH_COMMAND"); c != "" {
		return c
	}
	if out, err := exec.Command("git", "config", "--get", "core.sshCommand").Output(); err == nil {
		if c := strings.TrimSpace(string(out)); c != "" {
			return c
		}
	}
	return "ssh"
}

// quietGitEnv is env for a git that fails where it would ask. A key or a token the user has set up works as before.
func quietGitEnv(env []string, ssh string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "GIT_TERMINAL_PROMPT", "GCM_INTERACTIVE", "GIT_ASKPASS", "SSH_ASKPASS", "GIT_SSH_COMMAND":
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"GIT_TERMINAL_PROMPT=0", // no user name or password in the terminal
		"GCM_INTERACTIVE=never", // no sign-in window
		"GIT_SSH_COMMAND="+ssh+" -o BatchMode=yes -o ConnectTimeout=10", // no host-key or passphrase question
	)
}

// scaffoldVault creates a comprehensive vault directory structure aligned with
// the user-vault provisioning manifest at .Life/templates/scaffolds/user-vault/.
// This is an OFFLINE FALLBACK — it won't be as rich as a fully provisioned vault
// (no ontology, pipelines, skills, agents, etc.) but is functional for first use.
//
// It creates what is missing and changes no file it finds. When it fails, the folder is as it was: half a vault would
// pass for the user's own on the next run.
func scaffoldVault(vaultPath string, p ScaffoldParams) (err error) {
	vault := newFiles{root: vaultPath}
	defer func() {
		if err != nil {
			vault.undo()
		}
	}()

	// Create all required directories.
	dirs := []string{
		".claude",
		".claude/memory",
		".claude/rules",
		".claude/skills",
		".claude/skills/setup",
		".Life",
		".Life/templates",
		"Settings",
		"Workstreams",
		"Workstreams/getting-started",
		"Projects",
		"Inbox",
		"Areas",
		"Library",
		"Archive",
	}

	for _, d := range dirs {
		if err := vault.dir(d); err != nil {
			return fmt.Errorf("creating %s: %w", d, err)
		}
	}

	// Write .gitkeep files for empty leaf directories.
	gitkeepDirs := []string{"Projects", "Inbox", "Areas", "Library", "Archive"}
	for _, d := range gitkeepDirs {
		if err := vault.file(filepath.Join(d, ".gitkeep"), ""); err != nil {
			return fmt.Errorf("creating .gitkeep in %s: %w", d, err)
		}
	}

	// Write .Life/setup-state.json
	setupState := `{"status":"not_started"}` + "\n"
	if err := vault.file(filepath.Join(".Life", "setup-state.json"), setupState); err != nil {
		return err
	}

	// Write CLAUDE.md — getting-started instructions for the user.
	claudeMD := substituteParams(`# {{vault_name}} — Agent Context

> Your Jules.Solutions vault. Claude Code reads this file on every session start.
> Customise this file as you learn the system.

---

## Identity Resolution

1. **Agent file** — launched with ` + "`--agent <name>`" + `? Your ` + "`.claude/agents/{name}.md`" + ` defines your role.
2. **Hook injection** — did a SessionStart hook assign your role? Follow that.
3. **Ask** — "What role should I take for this session?"

---

## Vault Structure

` + "```" + `
{{vault_name}}/
├── Workstreams/        # All active work lives here (STATE docs, designs, INSTs)
│   └── getting-started/
├── Projects/           # Active codebases (own CLAUDE.md, own git repos)
├── Areas/              # Life areas (Health, Work, Growth)
├── Library/            # External resources, cloned repos
├── Inbox/              # Quick capture, unprocessed items
├── Settings/           # Character-Sheet.md, Current_Focus.md (protected)
├── Archive/            # Completed/inactive items
├── .Life/              # System — setup state, templates, tools
└── .claude/            # CC runtime — settings, skills, rules, hooks, memory
` + "```" + `

---

## Principles

### SSOT (Single Source of Truth)
Every fact lives in exactly one place. Everything else links.

### Production-Ready
When choosing between quick and right, do it right.

### Autonomous Execution
{{user_name}} directs, you deliver. Execute without hand-holding.

### Modularity & Sustainability
Build things that compose. Small, focused units.

---

## Getting Started

1. Read ` + "`Workstreams/getting-started/getting-started.md`" + ` for orientation
2. Fill in ` + "`Settings/Character-Sheet.md`" + ` with your details
3. Ask Claude: "Help me get oriented in this vault"

Your API key is in ` + "`~/.config/jules/config.toml`" + ` — Jules.Solutions tools read it automatically.
`, p)
	if err := vault.file("CLAUDE.md", claudeMD); err != nil {
		return err
	}

	// Write .claude/memory/MEMORY.md — empty memory index.
	memoryMD := `# Agent Memory Index

This file is loaded into every Claude Code session as the memory index.
Add pointers to memory files here as you build up your knowledge base.

Format: ` + "`- [Title](file.md) — one-line description`" + `
`
	if err := vault.file(filepath.Join(".claude", "memory", "MEMORY.md"), memoryMD); err != nil {
		return err
	}

	// Write .claude/skills/setup/SKILL.md — setup skill placeholder.
	skillMD := `---
name: setup
description: Guide the user through initial vault setup and orientation
trigger: /setup
---

# Setup Skill

Use this skill to guide the user through:
1. Filling in their Character Sheet (Settings/Character-Sheet.md)
2. Creating their first workstream
3. Configuring Claude Code preferences

## Steps

1. Ask the user what they want to accomplish
2. Read Settings/Character-Sheet.md and ask them to fill it in
3. Create a workstream for their main goal
4. Show them how to use tasks and the MCP connection
`
	if err := vault.file(filepath.Join(".claude", "skills", "setup", "SKILL.md"), skillMD); err != nil {
		return err
	}

	// Write .claude/settings.json — MCP config with placeholder API key.
	settingsJSON := substituteParams(`{
  "permissions": {
    "allow": [],
    "deny": []
  },
  "env": {
    "JULES_API_URL": "{{api_url}}",
    "JULES_MCP_URL": "{{mcp_url}}"
  }
}
`, p)
	if err := vault.file(filepath.Join(".claude", "settings.json"), settingsJSON); err != nil {
		return err
	}

	// Write Settings/Character-Sheet.md — template for the user to fill in.
	charSheet := substituteParams(`---
type: character-sheet
owner: {{user_name}}
---

# Character Sheet

> Fill this in to help Claude Code understand who you are and how to work with you.
> The more detail you provide, the better Claude will tailor its responses.

## About Me

- **Name:** {{user_name}}
- **Email:** {{user_email}}
- **Role:** (e.g. Software engineer, designer, product manager...)
- **Location:** (timezone is helpful)

## Goals

- **Primary goal:** What are you trying to accomplish with this vault?
- **Short-term (this week):**
- **Medium-term (this quarter):**
- **Long-term (this year):**

## Communication Style

- **Verbosity:** (Concise / Detailed / Depends on topic)
- **Technical level:** (Beginner / Intermediate / Expert)
- **Preferred format:** (Bullet points / Prose / Code-first)
- **Things to avoid:**

## Working Hours

- **Timezone:**
- **Typical work hours:**
- **Focus time:**

## Tools & Stack

- **Primary languages:**
- **Preferred editor:**
- **Key tools:**
`, p)
	if err := vault.file(filepath.Join("Settings", "Character-Sheet.md"), charSheet); err != nil {
		return err
	}

	// Write Settings/Current_Focus.md — empty focus file.
	currentFocus := `---
type: current-focus
---

# Current Focus

> Updated at the start of each week or when priorities shift.
> Keep this short — 3-5 bullets max.

## This Week

- (Add your weekly priorities here)

## Blocked On

- (Nothing yet)
`
	if err := vault.file(filepath.Join("Settings", "Current_Focus.md"), currentFocus); err != nil {
		return err
	}

	// Write Workstreams/getting-started/getting-started.md — STATE doc.
	gettingStarted := substituteParams(`---
type: STATE
workstream: getting-started
status: active
priority: high
---

# Getting Started

> Your first workstream. Use this to orient yourself and make your first moves.
> When you're comfortable, archive this and start workstreams for your real goals.

## Objective

Get {{user_name}} fully set up and productive with Jules.Solutions.

## Status

Setup complete. Vault scaffolded offline (no git clone available at install time).

## Next Steps

- [ ] Fill in Settings/Character-Sheet.md with your details
- [ ] Run ` + "`claude`" + ` in this vault to start your first session
- [ ] Ask Claude: "Help me get oriented in this vault"
- [ ] Create your first real workstream for a goal you're working on

## Daily Log

### Setup
- Vault scaffolded by jules-setup installer
- MCP config written to .mcp.json
- API key saved to ~/.config/jules/config.toml
`, p)
	if err := vault.file(filepath.Join("Workstreams", "getting-started", "getting-started.md"), gettingStarted); err != nil {
		return err
	}

	// Write .gitignore — comprehensive vault gitignore.
	gitignore := `# Obsidian
.obsidian/workspace
.obsidian/workspace.json
.obsidian/workspaces.json

# Claude Code ephemeral files
.claude/temp/
.claude/plans/
.claude/agent-memory/
.claude/memory/

# OS artifacts
.DS_Store
Thumbs.db
desktop.ini

# Secrets (never commit)
/.mcp.json
.jules-setup-*.tmp
.env
*.env
*.secret
config.local.toml

# Python
__pycache__/
*.pyc
*.pyo
.venv/
venv/

# Node
node_modules/
.npm/

# Large files / caches
.Life/cache/
.Life/logs/
.Life/backups/
`
	if err := vault.file(".gitignore", gitignore); err != nil {
		return err
	}

	// Write .mcp.json — MCP server config, with the remote entry WriteMCPConfigForTier writes, from the same function:
	// this scaffold write exists so a vault scaffolded without running WriteMCPConfigForTier (e.g. re-run after manual
	// vault move) still has a usable MCP config.
	//
	// The file holds the key, so it is written only beside the .gitignore above, which names it. A .mcp.json or a
	// .gitignore that was there is WriteMCPConfigForTier's to change: it merges, and asks git first.
	mcpPath := filepath.Join(vaultPath, ".mcp.json")
	if _, serr := os.Lstat(mcpPath); vault.has(".gitignore") && errors.Is(serr, fs.ErrNotExist) {
		if err := mergeServers(mcpPath, map[string]any{remoteServerName: remoteEntry(p.MCPURL, p.APIKey)}, nil); err != nil {
			return err
		}
		vault.made = append(vault.made, mcpPath)
	}

	// Init git repo.
	if hasGit() {
		cmd := exec.Command("git", "init", vaultPath)
		_ = cmd.Run() // best-effort
	}

	return nil
}

// substituteParams replaces template placeholders in content with values from ScaffoldParams.
func substituteParams(content string, p ScaffoldParams) string {
	replacements := []string{
		"{{vault_name}}", p.VaultName,
		"{{user_name}}", p.UserName,
		"{{user_email}}", p.UserEmail,
		"{{api_url}}", p.APIURL,
		"{{mcp_url}}", p.MCPURL,
		"{{api_key}}", p.APIKey,
	}
	r := strings.NewReplacer(replacements...)
	return r.Replace(content)
}
