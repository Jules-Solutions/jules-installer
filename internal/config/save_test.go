package config

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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
	linkConfig(t, target, path)
	cfg := DefaultConfig()
	cfg.Local.VaultPath = "the-new-vault"
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if !isLink(t, path) {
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

// linkConfig makes config.toml a link to target.
func linkConfig(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" && os.Getenv("CI") == "" {
			t.Skipf("this Windows account may not make links: %v", err)
		}
		t.Fatal(err)
	}
}

func isLink(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()&os.ModeSymlink != 0
}

// A link to a file that does not exist yet, as on a new computer, stays a link too, and the file is made. The link
// here is relative, and the folder it starts from is reached through a link itself.
func TestSaveConfigMakesTheTargetOfALink(t *testing.T) {
	path := useTempConfigDir(t)
	dotfiles := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dotfiles, "jules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	linkConfig(t, filepath.Join(dotfiles, "jules"), filepath.Dir(path))
	linkConfig(t, filepath.Join("..", "my-config.toml"), path)
	cfg := DefaultConfig()
	cfg.Local.VaultPath = "the-new-vault"

	// A write that fails leaves the link as it was, and makes nothing.
	saved := encodeConfig
	encodeConfig = func(io.Writer, Config) error { return errors.New("disk full") }
	err := SaveConfig(cfg)
	encodeConfig = saved
	if err == nil {
		t.Error("SaveConfig: want an error from the failed write")
	}
	target := filepath.Join(dotfiles, "my-config.toml")
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after a failed save the target is there (%v)", err)
	}

	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if !isLink(t, path) {
		t.Error("config.toml is no longer a link")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "the-new-vault") {
		t.Errorf("the target holds %q, want the saved config", got)
	}
	if info, err := os.Stat(target); err != nil {
		t.Fatal(err)
	} else if mode := info.Mode().Perm(); runtime.GOOS != "windows" && mode != 0o600 {
		t.Errorf("mode of the target: got %o, want 600", mode)
	}
}

// A link into a folder that does not exist is left as it is, and the save says so.
func TestSaveConfigLeavesALinkItCannotFollow(t *testing.T) {
	path := useTempConfigDir(t)
	linkConfig(t, filepath.Join(t.TempDir(), "not-here", "config.toml"), path)
	if err := SaveConfig(DefaultConfig()); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("SaveConfig: %v; want an error that names the link", err)
	}
	if !isLink(t, path) {
		t.Error("config.toml is no longer a link")
	}
}

// A program that has config.toml open for a moment does not stop the save: Windows refuses to replace an open file.
func TestSaveConfigWaitsForAReader(t *testing.T) {
	path := useTempConfigDir(t)
	if err := os.WriteFile(path, []byte("# old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		time.Sleep(4 * replaceWait)
		reader.Close()
		close(closed)
	}()
	cfg := DefaultConfig()
	cfg.Local.VaultPath = "the-new-vault"
	err = SaveConfig(cfg)
	<-closed
	if err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), "the-new-vault") {
		t.Errorf("config.toml holds %q (%v), want the saved config", got, err)
	}
}

// A file that cannot be replaced at all ends the save with an error, after a bounded wait and with nothing left behind.
func TestSaveConfigGivesUp(t *testing.T) {
	path := useTempConfigDir(t)
	if err := os.Mkdir(path, 0o700); err != nil { // a folder in its place
		t.Fatal(err)
	}
	if err := SaveConfig(DefaultConfig()); err == nil {
		t.Error("SaveConfig: want an error")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Errorf("left behind: %v", entries)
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
