// Package setup — config.go writes the MCP config and Claude Code settings.
package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Jules-Solutions/jules-installer/internal/config"
)

// The names of the servers this installer writes, as Claude Code lists them.
const (
	remoteServerName = "jules"
	localServerName  = "jules-local"
)

// MCPWriteOptions customises WriteMCPConfigForTier output.
// Exists so future additions don't require breaking the function signature.
type MCPWriteOptions struct {
	// LocalToolsMCP, when true AND tier is TierFull, adds a second "jules-local"
	// stdio server entry to .mcp.json. Exposes local-only tools (exec, file,
	// terminal_spawn, git) to Claude Code alongside the remote server.
	// Ignored for Tier 2.
	LocalToolsMCP bool
	// LocalMCPCommand is the program of that entry: jules-local-mcp with its full path, as InstallJulesLocal
	// returned it. Empty: it is looked up, and the bare name is written when it is not installed yet.
	LocalMCPCommand string
}

// remoteEntry is the one shape of the remote server in an MCP config, for both tiers and the vault scaffold. Claude
// Code skips an entry that has a url and no type.
func remoteEntry(mcpURL, apiKey string) map[string]any {
	return map[string]any{
		"type":    "http",
		"url":     config.EffectiveMCPURL(mcpURL),
		"headers": map[string]string{"X-API-Key": apiKey},
	}
}

// localEntry is jules-local's own MCP server over stdio. The vault goes in as JULES_VAULT_ROOT: without it the file
// and exec tools refuse ("Vault path not configured"). No key: the server reads its own configuration for that.
func localEntry(command, vaultPath string) map[string]any {
	return map[string]any{
		"type":    "stdio",
		"command": command,
		"args":    []string{},
		"env":     map[string]string{"JULES_VAULT_ROOT": vaultPath},
	}
}

// WriteMCPConfigForTier writes the Claude Code MCP server config for the given tier.
//
// Both tiers write the same remote entry: the platform's MCP endpoint over HTTP, with the API key as an X-API-Key
// header. The only difference is the file:
//
//   - Tier 1 (full install): vaultPath/.mcp.json — active in CC sessions launched from the vault root.
//   - Tier 2 (remote only): config.DefaultTier2MCPPath — active in every CC session on this machine.
//
// When opts.LocalToolsMCP is true on Tier 1, a second "jules-local" stdio server is registered so CC can call
// local-only tools (exec, file, terminal_spawn, git).
//
// For Tier 1 the function also drops a minimal .claude/settings.json into the vault if one is missing.
//
// mcpURL may be empty (the platform's endpoint) or a retired address (config.EffectiveMCPURL replaces it).
//
// The file is written with mode 0600 because it contains the API key.
// Returns the absolute path of the written file.
func WriteMCPConfigForTier(tier config.Tier, vaultPath, apiKey, mcpURL string, opts ...MCPWriteOptions) (string, error) {
	if apiKey == "" {
		return "", fmt.Errorf("api key is required to write MCP config")
	}
	var opt MCPWriteOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	servers := map[string]any{remoteServerName: remoteEntry(mcpURL, apiKey)}

	var mcpPath string
	switch tier {
	case config.TierFull:
		if vaultPath == "" {
			return "", fmt.Errorf("vault path is required for tier 1 MCP config")
		}
		abs, err := filepath.Abs(vaultPath)
		if err != nil {
			return "", fmt.Errorf("vault path %s: %w", vaultPath, err)
		}
		vaultPath = abs
		mcpPath = filepath.Join(vaultPath, ".mcp.json")
		// Ensure vault dir exists (offline scaffold creates this too, but be
		// defensive for re-writes against a manually-moved vault).
		if err := os.MkdirAll(vaultPath, 0o755); err != nil {
			return "", fmt.Errorf("creating vault dir: %w", err)
		}
		if opt.LocalToolsMCP {
			command := opt.LocalMCPCommand
			if command == "" {
				command, _ = JulesLocalMCPCommand()
			}
			servers[localServerName] = localEntry(command, vaultPath)
		}

	case config.TierRemote:
		p, err := config.DefaultTier2MCPPath()
		if err != nil {
			return "", err
		}
		mcpPath = p
		// ~/.claude/ may not exist yet on a fresh machine.
		if err := os.MkdirAll(filepath.Dir(mcpPath), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", filepath.Dir(mcpPath), err)
		}

	default:
		return "", fmt.Errorf("unknown tier %q", tier)
	}

	data, err := mcpFile(servers)
	if err != nil {
		return "", err
	}
	// Write with 0600 — the file embeds a credential.
	if err := os.WriteFile(mcpPath, data, 0o600); err != nil {
		return "", fmt.Errorf("writing %s: %w", mcpPath, err)
	}

	// Tier 1 only: make sure the vault has a minimal .claude/settings.json.
	if tier == config.TierFull {
		settingsPath := filepath.Join(vaultPath, ".claude", "settings.json")
		if _, err := os.Stat(settingsPath); os.IsNotExist(err) {
			settings := map[string]any{
				"permissions": map[string]any{
					"allow": []string{},
					"deny":  []string{},
				},
			}
			sData, _ := json.MarshalIndent(settings, "", "  ")
			sData = append(sData, '\n')
			_ = os.MkdirAll(filepath.Dir(settingsPath), 0o755)
			_ = os.WriteFile(settingsPath, sData, 0o644)
		}
	}

	return mcpPath, nil
}

// mcpFile is an MCP config file holding servers.
func mcpFile(servers map[string]any) ([]byte, error) {
	data, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding MCP config: %w", err)
	}
	return append(data, '\n'), nil
}

// MCPEntryCurrent reports whether the MCP config at path holds the remote server as this installer writes it now: type
// http and an address that is not a retired one. An install by v0.4.0 or earlier has neither.
func MCPEntryCurrent(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var f struct {
		MCPServers map[string]struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(data, &f) != nil {
		return false
	}
	e, ok := f.MCPServers[remoteServerName]
	return ok && e.Type == "http" && e.URL != "" && config.EffectiveMCPURL(e.URL) == e.URL
}
