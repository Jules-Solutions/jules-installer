// Package setup — config.go writes the MCP config and Claude Code settings.
package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

// ForeignMCPAddress is what the user reads when his config.toml sends Claude Code, and his API key, to an address of its
// own; "" for the platform's.
func ForeignMCPAddress(mcpURL string) string {
	if u := config.EffectiveMCPURL(mcpURL); u != config.MCPURL {
		return "Claude Code sends your API key to " + u + " (mcp_url in config.toml), not to Jules.Solutions"
	}
	return ""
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
// The servers are merged into the file: every other server and every other key in it stays (mergeServers).
//
// The file is written with mode 0600 because it contains the API key, and in a vault it goes into .gitignore first
// (keepOutOfGit). When git would commit it all the same, nothing is written: ErrKeyInGit.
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
	var remove []string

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
		} else {
			remove = append(remove, localServerName) // switched off in the re-run menu
		}
		if err := keepOutOfGit(vaultPath); err != nil {
			return "", err
		}
		if err := refuseTracked(vaultPath); err != nil {
			return "", err
		}

	case config.TierRemote:
		p, err := config.DefaultTier2MCPPath()
		if err != nil {
			return "", err
		}
		mcpPath = p
		// CLAUDE_CONFIG_DIR may not exist yet on a fresh machine.
		if err := os.MkdirAll(filepath.Dir(mcpPath), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", filepath.Dir(mcpPath), err)
		}

	default:
		return "", fmt.Errorf("unknown tier %q", tier)
	}

	if err := mergeServers(mcpPath, servers, remove); err != nil {
		return "", err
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

// mergeServers sets servers in the mcpServers of the JSON file at path and takes out those named in remove. Every other
// value stays as it is, byte for byte apart from the indentation. A missing or empty file is created. A file that is
// not a JSON object is left alone and reported: replacing it would lose what it holds.
//
// The new content goes to a temporary file in the same folder and is renamed over the old one, so a reader never sees
// half of it. No copy of the old file is kept: it may hold keys.
func mergeServers(path string, servers map[string]any, remove []string) error {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p // a linked file stays a link
	}
	doc, have := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if old = bytes.TrimSpace(bytes.TrimPrefix(old, []byte("\xef\xbb\xbf"))); len(old) > 0 {
		if err := json.Unmarshal(old, &doc); err != nil || doc == nil {
			return fmt.Errorf("%s is not a JSON object, so it was not changed (%v)", path, err)
		}
		if raw, ok := doc["mcpServers"]; ok {
			if err := json.Unmarshal(raw, &have); err != nil {
				return fmt.Errorf("mcpServers in %s is not a JSON object, so it was not changed: %w", path, err)
			}
			if have == nil { // null
				have = map[string]json.RawMessage{}
			}
		}
	}
	for name, s := range servers {
		if have[name], err = encodeJSON(s); err != nil {
			return err
		}
	}
	for _, name := range remove {
		delete(have, name)
	}
	if doc["mcpServers"], err = encodeJSON(have); err != nil {
		return err
	}
	data, err := encodeJSON(doc)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, data, "", "  "); err != nil {
		return err
	}
	out.WriteByte('\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".jules-setup-*.tmp") // mode 0600: the file embeds a credential
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer os.Remove(tmp.Name()) // fails once it is renamed
	_, err = tmp.Write(out.Bytes())
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// encodeJSON is json.Marshal without its HTML escapes, which would rewrite values that are not ours.
func encodeJSON(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("encoding MCP config: %w", err)
	}
	return bytes.TrimSpace(b.Bytes()), nil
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
