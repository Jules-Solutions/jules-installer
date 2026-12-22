package setup

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/config"
)

// gitIn runs git in dir, without the machine's own configuration.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func noGlobalGit(t *testing.T) {
	t.Helper()
	if !hasGit() {
		t.Skip("no git")
	}
	none := filepath.Join(t.TempDir(), "none")
	t.Setenv("GIT_CONFIG_GLOBAL", none)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func writeKeyFile(t *testing.T, vault string) {
	t.Helper()
	if _, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_keep_me_out", ""); err != nil {
		t.Fatal(err)
	}
}

// The vault's .mcp.json holds the API key: `git add -A` must not take it. v0.4.0's vault let it.
func TestTheKeyStaysOutOfGit(t *testing.T) {
	noGlobalGit(t)
	for _, tc := range []struct {
		name, ignore string
		same         bool // git ignores the file already: .gitignore stays as it is
	}{
		{"no .gitignore", "", false},
		{"one without the file", "node_modules/\n", false},
		{"no line end at its end", "node_modules/", false},
		{"Windows line ends", "node_modules/\r\n*.log\r\n", false},
		{"the user took it back in", ".mcp.json\n!.mcp.json\n", false},
		{"named already", "x\n.mcp.json\n", true},
		{"covered by a pattern", ".mcp*\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault := t.TempDir()
			gitIn(t, vault, "init", "-q")
			path := filepath.Join(vault, ".gitignore")
			if tc.ignore != "" {
				if err := os.WriteFile(path, []byte(tc.ignore), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			writeKeyFile(t, vault)
			writeKeyFile(t, vault) // a second run adds nothing
			gitIn(t, vault, "add", "-A")
			if files := gitIn(t, vault, "ls-files"); strings.Contains(files, ".mcp.json") || !strings.Contains(files, "settings.json") {
				t.Errorf("git add -A took: %q; want the vault's files without .mcp.json", files)
			}
			gitIn(t, vault, "check-ignore", "-q", ".mcp.json")
			got, err := os.ReadFile(path)
			if err != nil || !strings.HasPrefix(string(got), tc.ignore) {
				t.Errorf(".gitignore = %q, %v; want the user's lines first", got, err)
			}
			if n := strings.Count(string(got), mcpIgnore); tc.same && string(got) != tc.ignore || !tc.same && n != 1 {
				t.Errorf(".gitignore = %q", got)
			}
		})
	}
}

// A vault the installer makes itself, and one that is no repository yet.
func TestANewVaultIgnoresTheKeyFile(t *testing.T) {
	noGlobalGit(t)
	vault := filepath.Join(t.TempDir(), "New.Life")
	if err := scaffoldVault(vault, ScaffoldParams{VaultName: "New.Life", APIKey: "dck_keep_me_out"}); err != nil {
		t.Fatal(err)
	}
	gitIn(t, vault, "check-ignore", "-q", ".mcp.json")
	gitIn(t, vault, "add", "-A")
	if files := gitIn(t, vault, "ls-files"); strings.Contains(files, ".mcp.json") || !strings.Contains(files, "CLAUDE.md") {
		t.Errorf("git add -A took: %q", files)
	}
	plain := t.TempDir()
	writeKeyFile(t, plain)
	writeKeyFile(t, plain)
	got, err := os.ReadFile(filepath.Join(plain, ".gitignore"))
	if err != nil || strings.Count(string(got), mcpIgnore) != 1 {
		t.Errorf("no repository: .gitignore = %q, %v", got, err)
	}
}

// The file is in the repository, on purpose or since v0.4.0: a vault with an automatic backup would have the key in its
// history before anybody read a warning. The key is not written, the file stays byte for byte, and the user reads what to
// do. After that the same run writes it.
func TestNoKeyIntoATrackedFile(t *testing.T) {
	noGlobalGit(t)
	const key = "dck_keep_me_out"
	for _, tc := range []struct {
		name, file string
		hadKey     bool
	}{
		{"a reference, on purpose", `{"mcpServers": {"his": {"type": "http", "url": "https://his.example.test/mcp", "headers": {"X-API-Key": "${DEVCLI_API_KEY}"}}}}`, false},
		{"v0.4.0's, with a key", `{"mcpServers":{"jules":{"url":"https://mcp.jules.solutions/sse","headers":{"X-API-Key":"dck_from_v040"}}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault := t.TempDir()
			gitIn(t, vault, "init", "-q")
			path := filepath.Join(vault, ".mcp.json")
			if err := os.WriteFile(path, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, vault, "add", "-A")
			gitIn(t, vault, "commit", "-qm", "first")
			head := gitIn(t, vault, "rev-parse", "HEAD")

			for range 2 { // the second run is refused as well
				_, err := WriteMCPConfigForTier(config.TierFull, vault, key, "")
				if !errors.Is(err, ErrKeyInGit) || !strings.Contains(err.Error(), "git rm --cached .mcp.json") || !strings.Contains(err.Error(), "shared on purpose, leave it") ||
					strings.Contains(err.Error(), "revoke the old one") != tc.hadKey || strings.Contains(err.Error(), "dck_") {
					t.Fatalf("the user reads: %v", err)
				}
			}
			for name, content := range tree(t, vault) {
				if name == ".mcp.json" && content != tc.file {
					t.Errorf("the file changed: %s", content)
				}
				if strings.Contains(content, key) {
					t.Errorf("the key is in %s", name)
				}
			}
			if gitIn(t, vault, "rev-parse", "HEAD") != head || !strings.Contains(gitIn(t, vault, "ls-files"), ".mcp.json") {
				t.Error("the history or the index changed")
			}

			gitIn(t, vault, "rm", "-q", "--cached", ".mcp.json")
			gitIn(t, vault, "add", "-A")
			gitIn(t, vault, "commit", "-qm", "second")
			if _, err := WriteMCPConfigForTier(config.TierFull, vault, key, ""); err != nil {
				t.Fatalf("after git rm --cached: %v", err)
			}
			if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), key) || !tc.hadKey && !strings.Contains(string(b), "his.example.test") {
				t.Errorf("after git rm --cached the file holds %s, %v", b, err)
			}
			gitIn(t, vault, "add", "-A")
			if files := gitIn(t, vault, "ls-files"); strings.Contains(files, ".mcp.json") {
				t.Errorf("git add -A took: %q", files)
			}
		})
	}
}

// He deleted the vault's folder to start again, and a bigger repository still holds its .mcp.json. The new vault gets no
// repository of its own there: git would be asked in that one, and say that nothing holds the file.
func TestNoKeyIntoABiggerRepository(t *testing.T) {
	noGlobalGit(t)
	const key = "dck_keep_me_out"
	outer := t.TempDir()
	vault := filepath.Join(outer, "V.Life")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, ".mcp.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, outer, "init", "-q")
	gitIn(t, outer, "add", "-A")
	gitIn(t, outer, "commit", "-qm", "first")
	if err := os.RemoveAll(vault); err != nil {
		t.Fatal(err)
	}

	if err := scaffoldVault(vault, ScaffoldParams{VaultName: "V.Life", APIKey: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteMCPConfigForTier(config.TierFull, vault, key, ""); !errors.Is(err, ErrKeyInGit) {
		t.Errorf("the bigger repository holds the file: %v", err)
	}
	gitIn(t, outer, "add", "-A")
	gitIn(t, outer, "commit", "-qm", "an automatic backup")
	if patch := gitIn(t, outer, "log", "-p", "--all"); strings.Contains(patch, key) || !strings.Contains(patch, "V.Life/CLAUDE.md") {
		t.Errorf("the key is in a commit: %v; the vault's files are: %v", strings.Contains(patch, key), strings.Contains(patch, "V.Life/CLAUDE.md"))
	}
	for name, content := range tree(t, vault) {
		if strings.Contains(content, key) {
			t.Errorf("the key is in %s", name)
		}
	}
}

// git does not answer, for example because it is not installed, and the vault is a repository: a file that is there may
// be in it, and one that is not there may be all the same. Without a repository there is nothing to be afraid of.
func TestNoKeyWhenGitCannotSay(t *testing.T) {
	noGlobalGit(t)
	const file = "{\"mcpServers\": {}}"
	vault := t.TempDir()
	if err := os.Mkdir(filepath.Join(vault, ".git"), 0o755); err != nil { // not one git can read
		t.Fatal(err)
	}
	inner := filepath.Join(vault, "Inner.Life")
	if _, err := WriteMCPConfigForTier(config.TierFull, inner, "dck_keep_me_out", ""); !errors.Is(err, ErrKeyInGit) || isFile(filepath.Join(inner, ".mcp.json")) {
		t.Errorf("a new file below it: %v", err)
	}
	path := filepath.Join(vault, ".mcp.json")
	if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_keep_me_out", ""); !errors.Is(err, ErrKeyInGit) || !strings.Contains(err.Error(), "git cannot say") {
		t.Errorf("a file that is there: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != file {
		t.Errorf("the file changed: %s", b)
	}
	if err := os.Remove(filepath.Join(vault, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteMCPConfigForTier(config.TierFull, vault, "dck_keep_me_out", ""); err != nil {
		t.Errorf("no repository: %v", err)
	}
}
