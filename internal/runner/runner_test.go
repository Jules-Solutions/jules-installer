// Package runner tests — unit tests only. Integration tests that invoke
// the real binary live at cmd/jules-setup/integration_test.go (build tag).
package runner

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/config"
	"github.com/Jules-Solutions/jules-installer/internal/setup"
)

// withLocalInstall replaces the jules-local install: no test of this package downloads or installs anything.
func withLocalInstall(t *testing.T, fn func(apiKey string) (setup.LocalInstall, error)) {
	t.Helper()
	old := installJulesLocal
	installJulesLocal = fn
	t.Cleanup(func() { installJulesLocal = old })
}

// withIsolatedHome points HOME / USERPROFILE / XDG_CONFIG_HOME at a temp
// directory so the runner's config reads/writes don't touch the user's real
// ~/.config/jules or ~/.claude.
func withIsolatedHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", dir)
	} else {
		t.Setenv("HOME", dir)
	}
	return dir
}

func TestRun_RequiresTier(t *testing.T) {
	withIsolatedHome(t)
	err := Run(io.Discard, Options{Tier: config.Tier("")})
	if err == nil {
		t.Fatal("runner.Run with no tier must error")
	}
	if !strings.Contains(err.Error(), "Tier") {
		t.Errorf("error should mention Tier, got: %v", err)
	}
}

func TestRun_RequiresAPIKey(t *testing.T) {
	withIsolatedHome(t)
	// Make sure JULES_API_KEY from the developer's environment doesn't leak in.
	t.Setenv("JULES_API_KEY", "")
	err := Run(io.Discard, Options{Tier: config.TierRemote})
	if err == nil {
		t.Fatal("runner.Run without an API key must error")
	}
	if !strings.Contains(err.Error(), "API key") {
		t.Errorf("error should mention 'API key', got: %v", err)
	}
}

func TestRun_Tier2_Minimal(t *testing.T) {
	home := withIsolatedHome(t)

	// Pre-seed a Tier 2 config like a previously-authenticated user.
	seed := config.DefaultConfig()
	seed.Auth.APIKey = "dck_tier2_runner"
	seed.Local.Tier = config.TierRemote
	if err := config.SaveConfig(seed); err != nil {
		t.Fatalf("seed SaveConfig: %v", err)
	}

	var buf strings.Builder
	if err := Run(&buf, Options{Tier: config.TierRemote}); err != nil {
		t.Fatalf("runner.Run Tier 2: %v", err)
	}

	// Verify the user-global MCP file is there and has the expected shape.
	mcpPath := filepath.Join(home, ".claude.json")
	data, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatalf("expected MCP file at %s: %v", mcpPath, err)
	}
	var parsed struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("parse MCP file: %v", err)
	}
	jules := parsed.MCPServers["jules"]
	if jules.Headers["X-API-Key"] != "dck_tier2_runner" {
		t.Errorf("MCP file missing or wrong X-API-Key; got headers=%v", jules.Headers)
	}
	if jules.URL != config.MCPURL || jules.Type != "http" {
		t.Errorf("MCP entry = type %q, url %q; want http, %s", jules.Type, jules.URL, config.MCPURL)
	}

	// Config should now record the MCP path.
	post, _ := config.LoadConfig()
	if post.Local.MCPPath != mcpPath {
		t.Errorf("config.local.mcp_path = %q, want %q", post.Local.MCPPath, mcpPath)
	}
}

// TestRun_Tier2ToTier1_Upgrade is the core upgrade-path regression test.
// Seeds a Tier 2 config, runs the runner with Tier=TierFull, asserts the
// post-state matches a freshly-installed Tier 1.
//
// This is the hermetic unit-test equivalent of the scripted binary-level
// integration test at cmd/jules-setup/integration_test.go; they cover
// overlapping ground but catch different classes of regression.
func TestRun_Tier2ToTier1_Upgrade(t *testing.T) {
	if testing.Short() {
		t.Skip("runs git clone; slow on cold networks")
	}
	home := withIsolatedHome(t)
	withLocalInstall(t, func(string) (setup.LocalInstall, error) {
		return setup.LocalInstall{Version: "0.0.0"}, nil
	})

	// Start as Tier 2.
	seed := config.DefaultConfig()
	seed.Auth.APIKey = "dck_upgrade_test"
	seed.Local.Tier = config.TierRemote
	if err := config.SaveConfig(seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Point vault at a temp location so we don't need write access to HOME/User.Life.
	vault := filepath.Join(home, "TestUser.Life")

	// Upgrade to Tier 1.
	var buf strings.Builder
	err := Run(&buf, Options{Tier: config.TierFull, VaultPath: vault})
	if err != nil {
		// Without network the clone fails and the scaffold takes over.
		t.Errorf("runner.Run Tier 1 upgrade: %v", err)
	}

	// Reload config — tier must have flipped.
	post, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if post.Local.Tier != config.TierFull {
		t.Errorf("tier should flip to tier1, got %q", post.Local.Tier)
	}
	if post.Local.VaultPath != vault {
		t.Errorf("vault_path = %q, want %q", post.Local.VaultPath, vault)
	}

	// The .mcp.json must now live in the vault, NOT ~/.claude.json (that's Tier 2).
	wantMCP := filepath.Join(vault, ".mcp.json")
	if _, err := os.Stat(wantMCP); err != nil {
		t.Errorf("Tier 1 upgrade should write %s: %v", wantMCP, err)
	}
	if post.Local.MCPPath != wantMCP {
		t.Errorf("config.local.mcp_path = %q, want %q", post.Local.MCPPath, wantMCP)
	}
}

// A jules-local that is not installed is a failed run, never a warning. The remote entry is written all the same.
func TestRunTier1ReportsAFailedLocalInstall(t *testing.T) {
	withIsolatedHome(t)
	for _, tc := range []struct {
		name string
		err  error
	}{{"installed", nil}, {"failed", errors.New("uv tool install: no space left")}} {
		t.Run(tc.name, func(t *testing.T) {
			vault := filepath.Join(t.TempDir(), "Test.Life")
			if err := os.MkdirAll(filepath.Join(vault, "Inbox"), 0o755); err != nil { // an existing vault: no clone
				t.Fatal(err)
			}
			command := filepath.Join(t.TempDir(), "jules-local-mcp")
			var gotKey string
			withLocalInstall(t, func(apiKey string) (setup.LocalInstall, error) {
				gotKey = apiKey
				if tc.err != nil {
					return setup.LocalInstall{}, tc.err
				}
				return setup.LocalInstall{Version: "9.9.9", MCPCommand: command}, nil
			})
			cfg := config.DefaultConfig()
			cfg.Auth.APIKey = "dck_runner_tier1"
			cfg.Local = config.LocalConfig{Tier: config.TierFull, VaultPath: vault, LocalToolsMCP: tc.err == nil}
			var out strings.Builder
			err := runTier1(&out, &cfg)
			if gotKey != "dck_runner_tier1" {
				t.Errorf("the install got key %q", gotKey)
			}
			if !setup.MCPEntryCurrent(filepath.Join(vault, ".mcp.json")) {
				t.Error("the remote entry was not written")
			}
			if tc.err != nil {
				if !errors.Is(err, tc.err) || !strings.Contains(out.String(), "✗ jules-local: ") {
					t.Errorf("err = %v, output:\n%s", err, out.String())
				}
				return
			}
			data, _ := os.ReadFile(filepath.Join(vault, ".mcp.json"))
			quoted, _ := json.Marshal(command)
			if err != nil || !strings.Contains(out.String(), "✓ jules-local: 9.9.9") || !strings.Contains(string(data), string(quoted)) {
				t.Errorf("err = %v, output:\n%s\nfile holds the server's path: %v", err, out.String(), strings.Contains(string(data), string(quoted)))
			}
		})
	}
}

// The vault's repository holds .mcp.json: the run fails and says why, and the key is not in the file. What came before
// stays.
func TestRunTier1WritesNoKeyIntoATrackedFile(t *testing.T) {
	withIsolatedHome(t)
	withLocalInstall(t, func(string) (setup.LocalInstall, error) { return setup.LocalInstall{Version: "9.9.9"}, nil })
	vault := t.TempDir()
	path := filepath.Join(vault, ".mcp.json")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		if out, err := exec.Command("git", append([]string{"-C", vault}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cfg := config.DefaultConfig()
	cfg.Auth.APIKey = "dck_runner_tracked"
	cfg.Local = config.LocalConfig{Tier: config.TierFull, VaultPath: vault}
	var out strings.Builder
	if err := runTier1(&out, &cfg); !errors.Is(err, setup.ErrKeyInGit) || !strings.Contains(out.String(), "✓ jules-local: 9.9.9") {
		t.Errorf("err = %v, output:\n%s", err, out.String())
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{}\n" {
		t.Errorf("the file holds %q, %v", b, err)
	}
}
