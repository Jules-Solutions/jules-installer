package setup

import (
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
		{"covered by a pattern", "*.json\n", true},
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
			if MCPFileInGit(vault) {
				t.Error("the user is told the file is in git")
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
	if MCPFileInGit(plain) {
		t.Error("no repository, and the user is told the file is in one")
	}
}

// The file is in the repository from before: the user is told, and his index and history stay.
func TestAKeyFileInTheRepositoryIsReported(t *testing.T) {
	noGlobalGit(t)
	vault := t.TempDir()
	gitIn(t, vault, "init", "-q")
	if err := os.WriteFile(filepath.Join(vault, ".mcp.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, vault, "add", "-A")
	gitIn(t, vault, "commit", "-qm", "first")
	head := gitIn(t, vault, "rev-parse", "HEAD")
	writeKeyFile(t, vault)
	if !MCPFileInGit(vault) {
		t.Error("the file is in the repository, and the user is not told")
	}
	if gitIn(t, vault, "rev-parse", "HEAD") != head || !strings.Contains(gitIn(t, vault, "ls-files"), ".mcp.json") {
		t.Error("the history or the index changed")
	}
	// The hint's command, then a new run: the file is out, and git ignores it.
	gitIn(t, vault, "rm", "-q", "--cached", ".mcp.json")
	if MCPFileInGit(vault) {
		t.Error("after git rm --cached the file still counts as in git")
	}
}
