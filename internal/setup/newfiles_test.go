package setup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/config"
)

// his are a user's own files, in the three places where the installer writes too. None is formatted as the installer
// would, so a rewrite shows.
var his = map[string]string{
	".mcp.json":             `{"mcpServers":{"his":{"type":"http","url":"https://his.example.test/mcp"}},"other":[1, 2]}`,
	".gitignore":            "secret-notes/\r\n",
	".claude/settings.json": "{\"permissions\": {\"allow\": [\"Bash(ls:*)\"]}}",
}

func hisFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "His.Life")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// tree is every file below dir with its content, and every folder.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(path)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The scaffold fails at each of its files, one after the other: it cannot create it, or cannot write into it. Every time
// the folder is as it was, byte for byte.
func TestAFailedScaffoldLeavesTheFolderAsItWas(t *testing.T) {
	t.Setenv("PATH", "") // no git: the scaffold, and no network
	params := ScaffoldParams{APIKey: "dck_newfiles"}
	create := createFile
	t.Cleanup(func() { createFile = create })
	for name, files := range map[string]map[string]string{
		"his three files": his,
		"his MCP servers": {".mcp.json": his[".mcp.json"]},
		"his .gitignore":  {".gitignore": his[".gitignore"]},
		"an empty folder": {},
	} {
		for _, how := range []string{"create", "write"} {
			t.Run(name+", cannot "+how, func(t *testing.T) {
				for at := 1; ; at++ {
					dir := hisFolder(t, files)
					before, n, failed := tree(t, dir), 0, ""
					createFile = func(path string) (*os.File, error) {
						f, err := create(path)
						if err != nil {
							return f, err
						}
						if n++; n != at {
							return f, nil
						}
						failed = path
						f.Close() // a write into it fails now
						if how == "create" {
							_ = os.Remove(path)
							return nil, errors.New("disk full")
						}
						return f, nil
					}
					method, err := DownloadVaultWithParams(dir, params)
					if failed == "" { // past the last file
						if err != nil || method != "scaffold" || at < 10 {
							t.Fatalf("without a fault: %q, %v, after %d files", method, err, at-1)
						}
						return
					}
					if err == nil {
						t.Fatalf("%s failed, and the scaffold says nothing", failed)
					}
					if after := tree(t, dir); !maps.Equal(before, after) {
						t.Fatalf("after a fault at %s the folder holds %q, before %q", failed, after, before)
					}
				}
			})
		}
	}
}

// A scaffold that fails leaves no folder where there was none, and touches nothing beside it.
func TestAFailedScaffoldLeavesNoFolder(t *testing.T) {
	t.Setenv("PATH", "")
	create := createFile
	t.Cleanup(func() { createFile = create })
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "beside.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, n := tree(t, home), 0
	createFile = func(path string) (*os.File, error) {
		if n++; n == 8 {
			return nil, errors.New("disk full")
		}
		return create(path)
	}
	if _, err := DownloadVaultWithParams(filepath.Join(home, "new", "folder", "V.Life"), ScaffoldParams{}); err == nil {
		t.Fatal("the scaffold did not fail")
	}
	if after := tree(t, home); !maps.Equal(before, after) {
		t.Errorf("left behind: %q, before %q", after, before)
	}
}

// The scaffold goes in around his files; then the MCP step adds its server to his, and one line to his .gitignore.
func TestTheVaultGoesInAroundHisFiles(t *testing.T) {
	t.Setenv("PATH", "")
	const key = "dck_newfiles"
	dir := hisFolder(t, his)
	if method, err := DownloadVaultWithParams(dir, ScaffoldParams{APIKey: key}); err != nil || method != "scaffold" {
		t.Fatalf("%q, %v", method, err)
	}
	after := tree(t, dir)
	for name, content := range his {
		if after[name] != content {
			t.Errorf("the scaffold changed %s: %q", name, after[name])
		}
	}
	for _, name := range []string{"CLAUDE.md", "Settings/Character-Sheet.md", ".claude/memory/MEMORY.md", "Inbox/.gitkeep"} {
		if _, ok := after[name]; !ok {
			t.Errorf("the vault has no %s", name)
		}
	}

	if _, err := WriteMCPConfigForTier(config.TierFull, dir, key, ""); err != nil {
		t.Fatal(err)
	}
	after = tree(t, dir)
	if after[".claude/settings.json"] != his[".claude/settings.json"] {
		t.Errorf("his settings: %q", after[".claude/settings.json"])
	}
	if ig := after[".gitignore"]; !strings.HasPrefix(ig, his[".gitignore"]) || !strings.Contains(ig, mcpIgnore) {
		t.Errorf("his .gitignore: %q", ig)
	}
	var f struct {
		Servers map[string]struct{ URL string } `json:"mcpServers"`
		Other   []int                           `json:"other"`
	}
	if err := json.Unmarshal([]byte(after[".mcp.json"]), &f); err != nil {
		t.Fatal(err)
	}
	if f.Servers["his"].URL != "https://his.example.test/mcp" || f.Servers[remoteServerName].URL != config.MCPURL || len(f.Other) != 2 {
		t.Errorf("his .mcp.json: %s", after[".mcp.json"])
	}
}

// The scaffold writes the key nowhere: the MCP step does, after it has asked git, and only when the user wants it.
func TestTheScaffoldWritesNoKey(t *testing.T) {
	t.Setenv("PATH", "")
	for name, dir := range map[string]string{
		"a new vault":    filepath.Join(t.TempDir(), "New.Life"),
		"his .gitignore": hisFolder(t, map[string]string{".gitignore": his[".gitignore"]}),
	} {
		if _, err := DownloadVaultWithParams(dir, ScaffoldParams{APIKey: "dck_newfiles"}); err != nil {
			t.Fatal(err)
		}
		for file, content := range tree(t, dir) {
			if strings.Contains(content, "dck_newfiles") || file == ".mcp.json" {
				t.Errorf("%s: the scaffold wrote %s: %q", name, file, content)
			}
		}
	}
}
