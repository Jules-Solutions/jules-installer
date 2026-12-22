// Package config tests for the tier-split additions.
package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTier_Valid(t *testing.T) {
	cases := []struct {
		tier Tier
		want bool
	}{
		{TierFull, true},
		{TierRemote, true},
		{Tier(""), false},
		{Tier("tier3"), false},
		{Tier("full"), false}, // only canonical values are valid
	}
	for _, tc := range cases {
		if got := tc.tier.Valid(); got != tc.want {
			t.Errorf("Tier(%q).Valid() = %v, want %v", tc.tier, got, tc.want)
		}
	}
}

// TestConfigRoundTrip ensures a Config with tier and mcp_path fields can be
// saved to disk and loaded back with those fields intact. Protects against
// future refactors that accidentally drop TOML tags.
func TestConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	// Override config dir via XDG (Linux) / HOME for cross-platform TempDir use.
	t.Setenv("XDG_CONFIG_HOME", dir)
	if runtime.GOOS == "windows" {
		// Windows doesn't honour XDG; override USERPROFILE so ~/.config resolves
		// inside the temp dir.
		t.Setenv("USERPROFILE", dir)
	} else {
		t.Setenv("HOME", dir)
	}

	original := Config{
		Auth: AuthConfig{
			APIKey:  "dck_test_12345",
			APIURL:  "https://api.example.test",
			AuthURL: "https://auth.example.test",
			MCPURL:  "https://mcp.example.test/sse", // not our host: the user's own address, it stays
		},
		Local: LocalConfig{
			Tier:      TierRemote,
			VaultPath: "/tmp/test.Life",
			Shell:     "bash",
			MCPPath:   "/home/test/.claude.json",
		},
	}

	if err := SaveConfig(original); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	loaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Local.Tier != TierRemote {
		t.Errorf("round-trip Tier: got %q, want %q", loaded.Local.Tier, TierRemote)
	}
	if loaded.Local.MCPPath != original.Local.MCPPath {
		t.Errorf("round-trip MCPPath: got %q, want %q", loaded.Local.MCPPath, original.Local.MCPPath)
	}
	if loaded.Auth.MCPURL != original.Auth.MCPURL {
		t.Errorf("round-trip MCPURL: got %q, want %q", loaded.Auth.MCPURL, original.Auth.MCPURL)
	}
}

// TestConfigPath_Mode ensures the written config file has mode 0600 (secrets).
// Skipped on Windows — NTFS doesn't expose POSIX modes the same way.
func TestConfigPath_Mode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode check doesn't apply on Windows")
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)

	if err := SaveConfig(DefaultConfig()); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	path, _ := ConfigPath()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("config file mode: got %o, want 0600", mode)
	}
}

func TestDefaultTier2MCPPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	got, err := DefaultTier2MCPPath()
	if err != nil {
		t.Fatalf("DefaultTier2MCPPath: %v", err)
	}
	// Measured with `claude mcp list` (2.1.355): it lists the servers of ~/.claude.json, and of .claude.json in
	// CLAUDE_CONFIG_DIR when that is set. It does not list those of ~/.claude/.mcp.json.
	want := filepath.Join(home, ".claude.json")
	if got != want {
		t.Errorf("DefaultTier2MCPPath() = %q, want %q", got, want)
	}
	moved := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", moved)
	if got, err := DefaultTier2MCPPath(); err != nil || got != filepath.Join(moved, ".claude.json") {
		t.Errorf("with CLAUDE_CONFIG_DIR: %q, %v; want .claude.json in %q", got, err, moved)
	}
}

// TestDefaultConfig_HasNoTier asserts that a fresh default config does NOT
// pre-select a tier — the installer must force the user to choose.
func TestDefaultConfig_HasNoTier(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Local.Tier != "" {
		t.Errorf("DefaultConfig.Local.Tier must be empty, got %q", cfg.Local.Tier)
	}
	if cfg.Auth.MCPURL == "" {
		t.Error("DefaultConfig.Auth.MCPURL must not be empty (needed by re-run menu)")
	}
	if cfg.Local.LocalToolsMCP {
		t.Error("DefaultConfig must have LocalToolsMCP=false (opt-in)")
	}
}

// TestLocalToolsMCP_RoundTrip is a narrow regression test for the Tier 1
// opt-in flag: if TOML serialisation drops local_tools_mcp, the re-run menu's
// toggle action silently does nothing.
func TestLocalToolsMCP_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", dir)
	} else {
		t.Setenv("HOME", dir)
	}

	cfg := DefaultConfig()
	cfg.Auth.APIKey = "dck_x"
	cfg.Local.Tier = TierFull
	cfg.Local.LocalToolsMCP = true
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	reloaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !reloaded.Local.LocalToolsMCP {
		t.Error("local_tools_mcp did not survive TOML round-trip")
	}
}

// The MCP address was written in five files and all five were wrong together. The program's Go code holds it once.
func TestTheMCPAddressIsWrittenOnce(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("not at the module root: %v", err)
	}
	var files, hits []string
	for _, dir := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			files = append(files, path)
			data, err := os.ReadFile(path)
			if strings.Contains(string(data), `"https://`+mcpHost) {
				hits = append(hits, filepath.ToSlash(path))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) < 50 || len(hits) != 1 || !strings.HasSuffix(hits[0], "internal/config/config.go") {
		t.Errorf("of %d files, %v hold the address; want internal/config/config.go alone", len(files), hits)
	}
}

func TestEffectiveMCPURL(t *testing.T) {
	if MCPURL != "https://mcp.jules.solutions/mcp/" {
		t.Fatalf("MCPURL = %q; the platform serves MCP at /mcp/, with the slash", MCPURL)
	}
	// Ours and retired, or empty: the live address.
	for _, stored := range []string{
		"", "  ", MCPURL,
		"https://mcp.jules.solutions/sse", "https://mcp.jules.solutions/sse/", "http://mcp.jules.solutions/sse",
		"https://mcp.jules.solutions/mcp", "http://mcp.jules.solutions/mcp/", "https://MCP.jules.solutions/sse",
		"https://mcp.jules.solutions", "https://mcp.jules.solutions/",
	} {
		if got := EffectiveMCPURL(stored); got != MCPURL {
			t.Errorf("EffectiveMCPURL(%q) = %q, want %q", stored, got, MCPURL)
		}
	}
	// Anything else was set by the user: it stays, a /sse of his own server too.
	for _, stored := range []string{
		"https://mcp.example.test/sse", "http://127.0.0.1:8765/mcp/", "https://mcp.jules.solutions:8443/sse",
		"https://mcp.jules.solutions/other", "https://mcp.jules.solutions.example.test/sse", "https://mcp.jules.solutions/mcp/?x=1",
	} {
		if got := EffectiveMCPURL(stored); got != stored {
			t.Errorf("EffectiveMCPURL(%q) = %q, want it unchanged", stored, got)
		}
	}
}

// v0.4.0 saved the retired address in config.toml: a re-run reads the live one, and the next save stores it.
func TestLoadConfigHealsTheRetiredAddress(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	cfg := DefaultConfig()
	cfg.Auth.MCPURL = "https://mcp.jules.solutions/sse"
	if err := SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig()
	if err != nil || got.Auth.MCPURL != MCPURL {
		t.Fatalf("loaded %q, %v; want %s", got.Auth.MCPURL, err, MCPURL)
	}
}

// The folder's name starts with a capital, also for a name like ärni.
func TestDefaultVaultPath(t *testing.T) {
	for user, want := range map[string]string{"felix": "Felix.Life", "ärni": "Ärni.Life", "Zoë": "Zoë.Life"} {
		home := filepath.Join(t.TempDir(), user)
		t.Setenv("USERPROFILE", home)
		t.Setenv("HOME", home)
		if got := DefaultVaultPath(); got != filepath.Join(home, want) {
			t.Errorf("%s: %q, want %s", user, got, want)
		}
	}
}
