package config

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// useTempConfigDir points ConfigDir at a fresh folder on every OS.
func useTempConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	path, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// An existing config.toml with a wider mode is readable only by its owner after a save.
func TestSaveConfigNarrowsAnExistingFile(t *testing.T) {
	path := useTempConfigDir(t)
	if err := os.WriteFile(path, []byte("# old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(DefaultConfig()); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if runtime.GOOS == "windows" {
		return // no Unix modes; the save itself is what this checks there
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("config file mode after save: got %o, want 600", mode)
	}
}

// A config.toml that is a link, as in a dotfiles folder, stays a link; the file it points to gets the new content.
func TestSaveConfigKeepsALink(t *testing.T) {
	path := useTempConfigDir(t)
	target := filepath.Join(t.TempDir(), "my-config.toml")
	if err := os.WriteFile(target, []byte("# old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" && os.Getenv("CI") == "" {
			t.Skipf("this Windows account may not make links: %v", err)
		}
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Local.VaultPath = "the-new-vault"
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	link, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if link.Mode()&os.ModeSymlink == 0 {
		t.Error("config.toml is no longer a link")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "the-new-vault") {
		t.Errorf("the linked file holds %q, want the saved config", got)
	}
	if info, err := os.Stat(target); err != nil {
		t.Fatal(err)
	} else if mode := info.Mode().Perm(); runtime.GOOS != "windows" && mode != 0o600 {
		t.Errorf("linked file mode after save: got %o, want 600", mode)
	}
}

// A save that fails while writing leaves the old file whole and no temporary file behind.
func TestSaveConfigFailedWriteKeepsTheOldFile(t *testing.T) {
	path := useTempConfigDir(t)
	old := []byte("[auth]\napi_key = \"old\"\n")
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	saved := encodeConfig
	t.Cleanup(func() { encodeConfig = saved })
	encodeConfig = func(w io.Writer, _ Config) error {
		_, _ = w.Write([]byte("[auth]\napi_k"))
		return errors.New("disk full")
	}

	if err := SaveConfig(DefaultConfig()); err == nil {
		t.Fatal("SaveConfig: want an error from the failed write")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(old) {
		t.Errorf("config.toml after a failed save = %q, want the old bytes %q", got, old)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "config.toml" {
			t.Errorf("left behind after a failed save: %s", e.Name())
		}
	}
}
