// Package setup tests for the tier-aware MCP config writer.
package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/config"
)

// mcpPayload is the minimum shape we assert in tests.
type mcpPayload struct {
	MCPServers map[string]struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	} `json:"mcpServers"`
}

// customURL is an address a user set himself: written as it is.
const customURL = "https://mcp.example.test/custom"

func TestWriteMCPConfigForTier_Tier1(t *testing.T) {
	vault := t.TempDir()
	apiKey := "dck_t1_sample_key"

	path, err := WriteMCPConfigForTier(config.TierFull, vault, apiKey, customURL)
	if err != nil {
		t.Fatalf("WriteMCPConfigForTier: %v", err)
	}

	wantPath := filepath.Join(vault, ".mcp.json")
	if path != wantPath {
		t.Errorf("tier1 mcp path = %q, want %q", path, wantPath)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read .mcp.json: %v", err)
	}
	var got mcpPayload
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}
	srv, ok := got.MCPServers["jules"]
	if !ok {
		t.Fatal("expected mcpServers.jules entry")
	}
	if srv.URL != customURL || srv.Type != "http" {
		t.Errorf("entry = type %q, url %q; want http, %s", srv.Type, srv.URL, customURL)
	}
	if srv.Headers["X-API-Key"] != apiKey {
		t.Errorf("X-API-Key = %q, want %q", srv.Headers["X-API-Key"], apiKey)
	}

	// Tier 1 also drops a .claude/settings.json stub when missing.
	settingsPath := filepath.Join(vault, ".claude", "settings.json")
	if _, err := os.Stat(settingsPath); err != nil {
		t.Errorf("tier1 should create .claude/settings.json: %v", err)
	}
}

func TestWriteMCPConfigForTier_Tier2(t *testing.T) {
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}

	apiKey := "dck_t2_sample_key"
	path, err := WriteMCPConfigForTier(config.TierRemote, "", apiKey, "")
	if err != nil {
		t.Fatalf("WriteMCPConfigForTier: %v", err)
	}

	// Must land at ~/.claude/.mcp.json
	wantPath := filepath.Join(home, ".claude", ".mcp.json")
	if path != wantPath {
		t.Errorf("tier2 mcp path = %q, want %q", path, wantPath)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tier2 .mcp.json: %v", err)
	}
	var got mcpPayload
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("parse tier2 .mcp.json: %v", err)
	}
	srv, ok := got.MCPServers["jules"]
	if !ok {
		t.Fatal("expected mcpServers.jules entry in tier2 config")
	}
	// Default URL when empty mcpURL passed.
	if srv.URL != config.MCPURL || srv.Type != "http" {
		t.Errorf("tier2 entry = type %q, url %q; want http, %s", srv.Type, srv.URL, config.MCPURL)
	}
	if srv.Headers["X-API-Key"] != apiKey {
		t.Errorf("tier2 X-API-Key = %q, want %q", srv.Headers["X-API-Key"], apiKey)
	}

	// Tier 2 must NOT create a settings.json (there's no vault).
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	if _, err := os.Stat(settingsPath); err == nil {
		t.Error("tier2 should not create .claude/settings.json (no vault)")
	}
}

func TestWriteMCPConfigForTier_Tier1_MissingVault(t *testing.T) {
	if _, err := WriteMCPConfigForTier(config.TierFull, "", "dck_sample", ""); err == nil {
		t.Error("tier1 must reject empty vault path")
	}
}

func TestWriteMCPConfigForTier_EmptyAPIKey(t *testing.T) {
	vault := t.TempDir()
	if _, err := WriteMCPConfigForTier(config.TierFull, vault, "", ""); err == nil {
		t.Error("must reject empty API key")
	}
}

func TestWriteMCPConfigForTier_UnknownTier(t *testing.T) {
	vault := t.TempDir()
	if _, err := WriteMCPConfigForTier(config.Tier("tier42"), vault, "dck_x", ""); err == nil {
		t.Error("must reject unknown tier")
	}
}

// TestWriteMCPConfigForTier_FileMode verifies the 0600 permission on the written
// file (it holds a credential). Skipped on Windows.
func TestWriteMCPConfigForTier_FileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode doesn't apply on Windows")
	}
	vault := t.TempDir()
	path, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_x", "")
	if err != nil {
		t.Fatalf("WriteMCPConfigForTier: %v", err)
	}
	info, _ := os.Stat(path)
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mcp file mode = %o, want 0600", mode)
	}
}

// mcpPayloadWithLocal is a superset of mcpPayload that captures the Tier 1
// local-tools-mcp opt-in shape (stdio command + args + env).
type mcpPayloadWithLocal struct {
	MCPServers map[string]struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	} `json:"mcpServers"`
}

func TestWriteMCPConfigForTier_Tier1_WithLocalTools(t *testing.T) {
	vault := t.TempDir()
	localCommand := filepath.Join(t.TempDir(), "jules-local-mcp.exe")
	path, err := WriteMCPConfigForTier(
		config.TierFull, vault, "dck_t1_with_local", customURL,
		MCPWriteOptions{LocalToolsMCP: true, LocalMCPCommand: localCommand},
	)
	if err != nil {
		t.Fatalf("WriteMCPConfigForTier: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read .mcp.json: %v", err)
	}
	var got mcpPayloadWithLocal
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}
	if len(got.MCPServers) != 2 {
		t.Fatalf("expected 2 mcpServers entries, got %d (%v)", len(got.MCPServers), got.MCPServers)
	}

	jules, ok := got.MCPServers["jules"]
	if !ok {
		t.Fatal("expected mcpServers.jules entry")
	}
	if jules.URL != customURL || jules.Type != "http" {
		t.Errorf("jules entry = type %q, url %q; want http, %s", jules.Type, jules.URL, customURL)
	}
	if jules.Headers["X-API-Key"] != "dck_t1_with_local" {
		t.Errorf("jules X-API-Key missing or wrong: %q", jules.Headers["X-API-Key"])
	}

	local, ok := got.MCPServers["jules-local"]
	if !ok {
		t.Fatal("expected mcpServers[jules-local] entry when LocalToolsMCP=true")
	}
	// jules-local 0.2.0's program `jules-local` takes no `mcp` argument (it exits with "unrecognized arguments");
	// the server is jules-local-mcp, started without arguments.
	if local.Type != "stdio" || local.Command != localCommand || len(local.Args) != 0 {
		t.Errorf("jules-local entry = type %q, command %q, args %v; want stdio, %s, none", local.Type, local.Command, local.Args, localCommand)
	}
	// Without the vault its file and exec tools refuse. No key goes into this entry.
	if len(local.Env) != 1 || local.Env["JULES_VAULT_ROOT"] != vault {
		t.Errorf("jules-local.env = %v, want only JULES_VAULT_ROOT=%s", local.Env, vault)
	}
	if strings.Contains(string(mustJSON(t, local)), "dck_") {
		t.Error("the jules-local entry holds the API key")
	}
}

func TestWriteMCPConfigForTier_Tier2_IgnoresLocalToolsFlag(t *testing.T) {
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}

	// Tier 2 must NOT write a jules-local entry even if the flag is set —
	// stdio bridges are meaningless without a vault to cd into.
	path, err := WriteMCPConfigForTier(
		config.TierRemote, "", "dck_t2_local_ignored", "",
		MCPWriteOptions{LocalToolsMCP: true},
	)
	if err != nil {
		t.Fatalf("WriteMCPConfigForTier: %v", err)
	}
	data, _ := os.ReadFile(path)
	var got mcpPayloadWithLocal
	_ = json.Unmarshal(data, &got)
	if len(got.MCPServers) != 1 {
		t.Errorf("Tier 2 should have exactly one server even with LocalToolsMCP=true; got %d", len(got.MCPServers))
	}
	if _, has := got.MCPServers["jules-local"]; has {
		t.Error("Tier 2 must never write a jules-local stdio entry")
	}
}

// Default behaviour: LocalToolsMCP not passed -> Tier 1 still writes just the
// remote entry (single server). This guards against the v0.3.0 ship
// behaviour regressing into always-on bridge registration.
func TestWriteMCPConfigForTier_Tier1_DefaultNoLocalTools(t *testing.T) {
	vault := t.TempDir()
	path, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_default", "")
	if err != nil {
		t.Fatalf("WriteMCPConfigForTier: %v", err)
	}
	data, _ := os.ReadFile(path)
	var got mcpPayloadWithLocal
	_ = json.Unmarshal(data, &got)
	if len(got.MCPServers) != 1 {
		t.Errorf("default Tier 1 must have exactly one server, got %d", len(got.MCPServers))
	}
	if _, has := got.MCPServers["jules-local"]; has {
		t.Error("default Tier 1 must not register jules-local stdio bridge")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A config.toml of v0.4.0 holds the retired address. No writer passes it on: not the writer of either tier, not the
// vault scaffold. An address on another host is the user's and goes through.
func TestEveryWriterReplacesARetiredAddress(t *testing.T) {
	const retired = "https://mcp.jules.solutions/sse"
	for _, tc := range []struct{ name, stored, want string }{
		{"retired", retired, config.MCPURL},
		{"empty", "", config.MCPURL},
		{"the user's own", customURL, customURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateHome(t)
			vault := filepath.Join(t.TempDir(), "Test.Life")
			scaffold := filepath.Join(t.TempDir(), "Scaffold.Life")
			if err := scaffoldVault(scaffold, ScaffoldParams{MCPURL: tc.stored, APIKey: "dck_scaffold"}); err != nil {
				t.Fatal(err)
			}
			paths := map[string]string{"scaffold": filepath.Join(scaffold, ".mcp.json")}
			var err error
			if paths["tier1"], err = WriteMCPConfigForTier(config.TierFull, vault, "dck_1", tc.stored); err != nil {
				t.Fatal(err)
			}
			if paths["tier2"], err = WriteMCPConfigForTier(config.TierRemote, "", "dck_2", tc.stored); err != nil {
				t.Fatal(err)
			}
			for writer, path := range paths {
				var got mcpPayload
				data, err := os.ReadFile(path)
				if err != nil || json.Unmarshal(data, &got) != nil {
					t.Fatalf("%s: %v, %s", writer, err, data)
				}
				e := got.MCPServers["jules"]
				if e.Type != "http" || e.URL != tc.want || !strings.HasPrefix(e.Headers["X-API-Key"], "dck_") {
					t.Errorf("%s wrote type %q, url %q; want http, %s with the key", writer, e.Type, e.URL, tc.want)
				}
				if !MCPEntryCurrent(path) {
					t.Errorf("%s: MCPEntryCurrent is false for what the writer just wrote", writer)
				}
			}
		})
	}
}

// What v0.4.0 wrote is not current, so --resume does not take it for a finished setup.
func TestMCPEntryCurrentRefusesOldEntries(t *testing.T) {
	for name, content := range map[string]string{
		"v0.4.0":       `{"mcpServers":{"jules":{"url":"https://mcp.jules.solutions/sse","headers":{"X-API-Key":"dck_x"}}}}`,
		"no type":      `{"mcpServers":{"jules":{"url":"` + config.MCPURL + `"}}}`,
		"typed, /sse":  `{"mcpServers":{"jules":{"type":"http","url":"https://mcp.jules.solutions/sse"}}}`,
		"other server": `{"mcpServers":{"other":{"type":"http","url":"` + config.MCPURL + `"}}}`,
		"not json":     `{`,
	} {
		path := filepath.Join(t.TempDir(), ".mcp.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if MCPEntryCurrent(path) {
			t.Errorf("%s: current, want not", name)
		}
	}
	if MCPEntryCurrent(filepath.Join(t.TempDir(), "missing.json")) {
		t.Error("a missing file: current, want not")
	}
}

// isolateHome points the home directory at a temporary folder.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return home
}
