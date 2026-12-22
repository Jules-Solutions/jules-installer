package setup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/config"
)

// "Run the installer again to retry": the second run finishes what the first did not. v0.4.0 took any folder with
// something in it for a finished vault.
func TestAFailedVaultIsFinishedTheNextTime(t *testing.T) {
	t.Setenv("PATH", "") // no git: the scaffold, and no network
	params := ScaffoldParams{APIKey: "dck_retry"}
	whole := func(t *testing.T, vault string) {
		t.Helper()
		if method, err := DownloadVaultWithParams(vault, params); err != nil || method != "scaffold" {
			t.Fatalf("the second run: %q, %v; want a scaffold", method, err)
		}
		if !isFile(filepath.Join(vault, "CLAUDE.md")) || !isFile(filepath.Join(vault, "Settings", "Character-Sheet.md")) {
			t.Error("the vault is not complete")
		}
	}

	t.Run("the scaffold stopped half way", func(t *testing.T) {
		vault := filepath.Join(t.TempDir(), "V.Life")
		scaffold = func(dir string, _ ScaffoldParams) error {
			if err := os.MkdirAll(filepath.Join(dir, "Settings"), 0o755); err != nil {
				t.Fatal(err)
			}
			return errors.New("disk full")
		}
		t.Cleanup(func() { scaffold = scaffoldVault })
		if _, err := DownloadVaultWithParams(vault, params); err == nil {
			t.Fatal("the first run did not fail")
		}
		if _, err := os.Stat(vault); !os.IsNotExist(err) {
			t.Errorf("half a vault is left: %v", err)
		}
		scaffold = scaffoldVault
		whole(t, vault)
	})

	t.Run("v0.4.0 left its MCP config alone in the folder", func(t *testing.T) {
		vault := filepath.Join(t.TempDir(), "V.Life")
		if _, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_retry", ""); err != nil {
			t.Fatal(err)
		}
		whole(t, vault)
	})

	for name, file := range map[string]string{"a note": "note.md", "his own Claude settings": filepath.Join(".claude", "agents.md")} {
		t.Run("the user's: "+name, func(t *testing.T) {
			vault := t.TempDir()
			if _, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_retry", ""); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(vault, file), []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
			if method, err := DownloadVaultWithParams(vault, params); err != nil || method != "existing" {
				t.Errorf("%q, %v; want the user's folder left alone", method, err)
			}
		})
	}
}

func TestForeignMCPAddress(t *testing.T) {
	for _, ours := range []string{"", config.MCPURL, "https://mcp.jules.solutions/sse"} {
		if note := ForeignMCPAddress(ours); note != "" {
			t.Errorf("%q: %s", ours, note)
		}
	}
	if note := ForeignMCPAddress("http://mcp.example.test/mcp/"); note != "Claude Code sends your API key to http://mcp.example.test/mcp/ (mcp_url in config.toml), not to Jules.Solutions" {
		t.Errorf("another address: %q", note)
	}
}
