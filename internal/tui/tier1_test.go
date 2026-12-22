package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Jules-Solutions/jules-installer/internal/config"
	"github.com/Jules-Solutions/jules-installer/internal/setup"
)

// tier1Model is a Tier 1 run at the vault step, in a home of its own, with the jules-local install replaced.
func tier1Model(t *testing.T, install func(string) (setup.LocalInstall, error)) (Model, string) {
	t.Helper()
	home := t.TempDir()
	for _, k := range []string{"USERPROFILE", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, home)
	}
	old := installJulesLocal
	installJulesLocal = install
	t.Cleanup(func() { installJulesLocal = old })
	vault := filepath.Join(home, "Test.Life")
	if err := os.MkdirAll(filepath.Join(vault, "Inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewModelWithOptions(ModelOptions{Tier: config.TierFull})
	m.apiKey = "dck_tui_tier1"
	m.setupVaultInput.SetValue(vault)
	m.state = stateDownload
	return m, vault
}

func step(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

// While the vault, jules-local and the MCP config are being set up, no key moves the screen on: v0.4.0 went to
// "Setup Complete" on Enter before any of it had run.
func TestNoKeySkipsTheWork(t *testing.T) {
	m, _ := tier1Model(t, nil)
	for _, s := range []state{stateDownload, stateConfig} {
		m.state = s
		for _, key := range []tea.KeyMsg{{Type: tea.KeyEnter}, {Type: tea.KeySpace, Runes: []rune{' '}}} {
			if next, _ := step(t, m, key); next.state != s {
				t.Errorf("state %d, key %q: moved to %d", s, key, next.state)
			}
		}
	}
}

func TestTier1DoneSaysWhatHappened(t *testing.T) {
	for _, tc := range []struct {
		name     string
		vaultErr error
		localErr error
		want     []string
		not      string
	}{
		{"all worked", nil, nil, []string{"Setup Complete", "jules-local installed (9.9.9)", "MCP config written"}, "incomplete"},
		{"jules-local failed", nil, errors.New("uv tool install: no space left"),
			[]string{"Setup incomplete", "jules-local not installed: uv tool install: no space left", "MCP config written", "Run the installer again"}, "Setup Complete"},
		{"the vault failed", errors.New("scaffold failed: denied"), nil, []string{"Setup incomplete", "Vault not set up: scaffold failed: denied"}, "Setup Complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotKey string
			m, vault := tier1Model(t, func(key string) (setup.LocalInstall, error) {
				gotKey = key
				if tc.localErr != nil {
					return setup.LocalInstall{}, tc.localErr
				}
				return setup.LocalInstall{Version: "9.9.9", MCPCommand: "/x/jules-local-mcp"}, nil
			})
			m, cmd := step(t, m, vaultDownloadMsg{method: "existing", err: tc.vaultErr})
			if m.state != stateConfig || cmd == nil || gotKey != "" {
				t.Fatalf("after the vault: state %d, cmd %v, installed already %v; want the config step with the work still to run", m.state, cmd != nil, gotKey != "")
			}
			m, _ = step(t, m, cmd())
			// Without a vault there is no place for the entry.
			if m.state != stateDone || gotKey != "dck_tui_tier1" || setup.MCPEntryCurrent(filepath.Join(vault, ".mcp.json")) != (tc.vaultErr == nil) {
				t.Fatalf("state %d, key %q, entry current %v", m.state, gotKey, setup.MCPEntryCurrent(filepath.Join(vault, ".mcp.json")))
			}
			view := m.View()
			for _, w := range tc.want {
				if !strings.Contains(view, w) {
					t.Errorf("the last screen lacks %q:\n%s", w, view)
				}
			}
			if strings.Contains(view, tc.not) || strings.Contains(view, "github.com") {
				t.Errorf("the last screen says %q or points at the private repository:\n%s", tc.not, view)
			}
		})
	}
}

// --resume takes neither v0.4.0's entry nor a missing jules-local for a finished setup.
func TestResumeIsDoneOnlyWithAWorkingSetup(t *testing.T) {
	m, vault := tier1Model(t, nil)
	cfg := config.DefaultConfig()
	cfg.Auth.APIKey, cfg.Local.Tier, cfg.Local.VaultPath = m.apiKey, config.TierFull, vault
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	installed := true
	old := julesLocalInstalled
	julesLocalInstalled = func() bool { return installed }
	t.Cleanup(func() { julesLocalInstalled = old })

	mcp := filepath.Join(vault, ".mcp.json")
	if err := os.WriteFile(mcp, []byte(`{"mcpServers":{"jules":{"url":"https://mcp.jules.solutions/sse"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := detectResumeState(); got != resumeFromDownload {
		t.Errorf("v0.4.0's entry: resume state %d, want %d", got, resumeFromDownload)
	}
	if _, err := setup.WriteMCPConfigForTier(config.TierFull, vault, m.apiKey, ""); err != nil {
		t.Fatal(err)
	}
	if got := detectResumeState(); got != resumeFromDone {
		t.Errorf("a working setup: resume state %d, want %d", got, resumeFromDone)
	}
	installed = false
	if got := detectResumeState(); got != resumeFromDownload {
		t.Errorf("no jules-local: resume state %d, want %d", got, resumeFromDownload)
	}
}
