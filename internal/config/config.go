// Package config manages the jules-installer configuration file at ~/.config/jules/config.toml.
package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// The platform's addresses. Every writer and every request takes them from here.
const (
	// MCPURL is the remote MCP endpoint, a streamable HTTP server ("type": "http" in an MCP entry). The trailing
	// slash is part of it: without it the server answers with a redirect, and a request that carries a key follows none.
	MCPURL = "https://mcp.jules.solutions/mcp/"
	// APIURL is jules-api.
	APIURL = "https://api.jules.solutions"
	// AuthURL is the sign-in service.
	AuthURL = "https://auth.jules.solutions"
)

// mcpHost is the host whose retired addresses EffectiveMCPURL replaces.
const mcpHost = "mcp.jules.solutions"

// EffectiveMCPURL is the MCP address to write for a stored one. Empty gives MCPURL. An address on our own host that
// serves no MCP client (/sse, /mcp without its slash, the bare host, any of them over http) gives MCPURL too: v0.4.0
// and earlier saved /sse in config.toml, and it answers 404. Any other address was set by the user and stays.
func EffectiveMCPURL(stored string) string {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return MCPURL
	}
	u, err := url.Parse(stored)
	if err != nil || !strings.EqualFold(u.Host, mcpHost) || u.RawQuery != "" || u.User != nil {
		return stored
	}
	switch strings.Trim(u.Path, "/") {
	case "", "sse", "mcp":
		return MCPURL
	}
	return stored
}

// Tier identifies which onboarding path the user picked.
//
//   - TierFull (tier1): local vault + jules-local CLI installed + .mcp.json in vault root
//   - TierRemote (tier2): remote MCP only, no vault, the entry in Claude Code's user config
type Tier string

const (
	// TierFull is the full local install: vault scaffold/clone + jules-local + vault-root .mcp.json.
	TierFull Tier = "tier1"
	// TierRemote is the MCP-only remote install: it writes the remote server into Claude Code's user config.
	TierRemote Tier = "tier2"
)

// Valid returns true if the Tier value is a recognised onboarding tier.
func (t Tier) Valid() bool {
	return t == TierFull || t == TierRemote
}

// Config is the top-level configuration structure persisted to config.toml.
type Config struct {
	Auth  AuthConfig  `toml:"auth"`
	Local LocalConfig `toml:"local"`
}

// AuthConfig holds authentication credentials and service endpoints.
type AuthConfig struct {
	APIKey  string `toml:"api_key"`
	APIURL  string `toml:"api_url"`
	AuthURL string `toml:"auth_url"`
	// MCPURL is the remote MCP endpoint (the constant MCPURL unless the user set another).
	// Stored in config so re-runs know where to point generated MCP entries.
	MCPURL string `toml:"mcp_url"`
}

// LocalConfig holds paths and local machine settings.
type LocalConfig struct {
	// Tier is the chosen onboarding path ("tier1" | "tier2"). Empty on fresh installs
	// prior to the tier-pick screen, populated immediately after the user chooses.
	Tier       Tier   `toml:"tier"`
	VaultPath  string `toml:"vault_path"`
	Shell      string `toml:"shell"`
	InstallDir string `toml:"install_dir"`
	// MCPPath records where the installer wrote .mcp.json for re-run detection.
	// Tier 1: .mcp.json in the vault root. Tier 2: Claude Code's user config (DefaultTier2MCPPath).
	MCPPath string `toml:"mcp_path"`
	// LocalToolsMCP, when true on Tier 1, adds a second "jules-local" MCP server
	// (stdio bridge to the installed jules-local CLI) to .mcp.json alongside the
	// remote "jules" entry. Exposes local-only tools — exec_manage,
	// file_manage, terminal_spawn, git_manage — to Claude Code. Default false
	// matches the v0.3.0 ship behaviour. Tier 2 ignores this field.
	LocalToolsMCP bool `toml:"local_tools_mcp"`
}

// ConfigDir returns the path to the jules config directory.
// Respects XDG_CONFIG_HOME on Linux, falls back to ~/.config/jules.
func ConfigDir() (string, error) {
	if runtime.GOOS == "linux" {
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "jules"), nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("could not determine home directory: %w", err)
	}

	return filepath.Join(home, ".config", "jules"), nil
}

// ConfigPath returns the full path to config.toml.
func ConfigPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.toml"), nil
}

// LoadConfig reads and parses the config file. Returns a zero-value Config
// (not an error) if the file does not exist yet.
func LoadConfig() (Config, error) {
	path, err := ConfigPath()
	if err != nil {
		return Config{}, err
	}

	var cfg Config

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("reading config file: %w", err)
	}

	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return Config{}, fmt.Errorf("parsing config file: %w", err)
	}
	// A retired address heals on read, so every reader works with the live one and the next save stores it.
	if cfg.Auth.MCPURL != "" {
		cfg.Auth.MCPURL = EffectiveMCPURL(cfg.Auth.MCPURL)
	}

	return cfg, nil
}

// SaveConfig writes cfg to disk, creating the config directory if needed.
func SaveConfig(cfg Config) (err error) {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	path, err := ConfigPath()
	if err != nil {
		return err
	}

	// A temporary file with mode 0600, renamed over config.toml: the file holding the key is readable only by its
	// owner even when an older config.toml had a wider mode (a write keeps an existing file's mode), and a failed
	// write leaves the old file whole.
	path, made, err := followLink(path)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && made {
			os.Remove(path) // the empty file made for a link
		}
	}()
	f, err := os.CreateTemp(filepath.Dir(path), ".config.toml-*")
	if err != nil {
		return fmt.Errorf("opening config file for write: %w", err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err = f.Chmod(0o600); err != nil {
		return fmt.Errorf("setting config file mode: %w", err)
	}
	if err = encodeConfig(f, cfg); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("writing config file: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("writing config file: %w", err)
	}
	for i := 1; ; i++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		if i == replaceAttempts {
			return fmt.Errorf("replacing config file: %w", err)
		}
		time.Sleep(replaceWait)
	}
}

// replaceAttempts and replaceWait bound the retries of the final rename: Windows refuses it while another program has
// the file open, which is over in a moment (internal/gate does the same for its record).
const (
	replaceAttempts = 20
	replaceWait     = 50 * time.Millisecond
)

// followLink returns the file that path stands for: path itself, or the target when path is a link, so that a linked
// config.toml stays a link. A target that does not exist yet is made, empty and with mode 0600, by opening the link:
// the system finds the place, however the link names it. made is true then, and only then.
func followLink(path string) (target string, made bool, err error) {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p, false, nil
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return path, false, nil
	}
	_, err = os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		var f *os.File
		if f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			made = true
			f.Close()
		}
	}
	if err == nil {
		target, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", false, fmt.Errorf("%s is a link, and the file it points to cannot be written: %w", path, err)
	}
	return target, made, nil
}

// encodeConfig writes cfg as TOML; a test swaps it to make a write fail.
var encodeConfig = func(w io.Writer, cfg Config) error { return toml.NewEncoder(w).Encode(cfg) }

// DefaultConfig returns a Config with sensible defaults.
// Tier is intentionally left empty — the installer must force the user to pick
// one (via TUI screen or --tier flag) before writing this.
func DefaultConfig() Config {
	return Config{
		Auth: AuthConfig{
			APIURL:  APIURL,
			AuthURL: AuthURL,
			MCPURL:  MCPURL,
		},
		Local: LocalConfig{
			VaultPath: DefaultVaultPath(),
		},
	}
}

// DefaultTier2MCPPath returns the file Claude Code keeps user-scope MCP servers
// in, for every session regardless of cwd: ~/.claude.json, or .claude.json in
// CLAUDE_CONFIG_DIR when that is set. It is Claude Code's own state file, so it
// is merged into, never replaced. (Up to v0.4.0 the installer wrote
// ~/.claude/.mcp.json, which Claude Code does not read.)
func DefaultTier2MCPPath() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("could not determine home directory: %w", err)
	}
	return filepath.Join(home, ".claude.json"), nil
}

// DefaultVaultPath returns the recommended vault location: ~/{Username}.Life
// Uses the OS username (last component of the home directory path).
func DefaultVaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "My.Life"
	}
	username := filepath.Base(home) // e.g. "felix" from /home/felix or C:\Users\felix
	// Capitalize first letter for the directory name.
	if r, n := utf8.DecodeRuneInString(username); n > 0 {
		username = string(unicode.ToUpper(r)) + username[n:]
	}
	return filepath.Join(home, username+".Life")
}
