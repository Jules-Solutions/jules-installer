package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func scan(t *testing.T, args []string, stdin string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String() + errOut.String()
}

// A PC with no key on it is clean, once the same pass found both planted
// controls; the controls are gone after.
func TestScanClean(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "notes.txt"), []byte("nothing here"))
	write(t, filepath.Join(root, "sub", "data.bin"), []byte{0, 1, 2, 'd', 'c', 'k', 0})
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitClean || !strings.Contains(out, "keyscan: CLEAN (exit 0)") || strings.Count(out, "control: ") < 2 {
		t.Errorf("exit %d\n%s", code, out)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 2 {
		t.Errorf("the controls were not removed: %v", entries)
	}
}

// The prefix and her key are found in text and in binary files, in UTF-8 and
// in UTF-16 (as Windows writes text), across the boundary of two chunks; the
// report names the file, the pattern and the offset, never the key.
func TestScanFinds(t *testing.T) {
	old := chunkSize
	chunkSize = 16
	defer func() { chunkSize = old }()
	root := t.TempDir()
	const key = "dck_live_9f8e7d6c5b4a39281706"
	utf8File := write(t, filepath.Join(root, "a", "config.toml"), []byte("api_key = \""+key+"\"\n"))
	wide := append(bytes.Repeat([]byte{0xff}, 8), utf16le("x "+key)...) // the prefix at 12-19 crosses the 16-byte chunk
	wideFile := write(t, filepath.Join(root, "b", "settings.dat"), wide)
	keyOnly := write(t, filepath.Join(root, "c", "cache.bin"), []byte("..."+strings.TrimPrefix(key, "dck_")+"..."))
	code, out := scan(t, []string{"-root", root, "-key-stdin"}, key+"\n")
	if code != ExitFound {
		t.Fatalf("exit %d, want %d\n%s", code, ExitFound, out)
	}
	for _, want := range []string{
		"FOUND: " + utf8File + ": prefix dck_ (utf-8) x1 at [11]",
		"FOUND: " + utf8File + ": her key (utf-8) x1",
		"FOUND: " + wideFile + ": prefix dck_ (utf-16le) x1 at [12]",
		"FOUND: " + wideFile + ": her key (utf-16le) x1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, keyOnly) {
		t.Errorf("a file with only part of the key was reported\n%s", out)
	}
	if strings.Contains(out, strings.TrimPrefix(key, "dck_")) {
		t.Error("the report holds the key's value")
	}
}

// The program's own files carry the prefix: one is skipped only when its path
// and its SHA-256 both match. The same bytes elsewhere, or other bytes at its
// path, are scanned and found.
func TestScanExcludesTheProgramByPathAndHash(t *testing.T) {
	root := t.TempDir()
	binary := []byte("MZ...keyPrefix = \"dck_\"...")
	installed := write(t, filepath.Join(root, "Program Files", "Jules Solutions", "jules-installer.exe"), binary)
	renamed := write(t, filepath.Join(root, "Downloads", "jules-installer.exe.bak"), binary)
	ex := installed + "=" + sum(binary)
	code, out := scan(t, []string{"-root", root, "-exclude", ex}, "")
	if code != ExitFound || !strings.Contains(out, "excluded (path and sha256 match): "+installed) || !strings.Contains(out, "FOUND: "+renamed) {
		t.Errorf("exit %d\n%s", code, out)
	}
	if strings.Contains(out, "FOUND: "+installed) {
		t.Errorf("the installed program was scanned despite its exclusion\n%s", out)
	}
	// Other bytes at the program's path (a key written into it): scanned.
	write(t, renamed, []byte("clean now"))
	write(t, installed, []byte("MZ changed dck_"))
	code, out = scan(t, []string{"-root", root, "-exclude", ex}, "")
	if code != ExitFound || !strings.Contains(out, "FOUND: "+installed) || !strings.Contains(out, "exclusion not matched") {
		t.Errorf("a changed program file: exit %d\n%s", code, out)
	}
	if code, out := scan(t, []string{"-root", root, "-exclude", installed}, ""); code != ExitCouldNotScan {
		t.Errorf("an exclusion without a hash: exit %d\n%s", code, out)
	}
}

// Without the control found in the same pass there is no verdict: a control
// planted outside the scanned folders makes it could-not-check, even with
// nothing found.
func TestScanWithoutItsControlCannotCheck(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	code, out := scan(t, []string{"-root", root, "-control", elsewhere}, "")
	if code != ExitCouldNotScan || !strings.Contains(out, "COULD NOT CHECK") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A file it cannot read is listed and keeps the verdict from clean; a link is
// never followed.
func TestScanUnreadAndLinks(t *testing.T) {
	root := t.TempDir()
	locked := write(t, filepath.Join(root, "NTUSER.DAT"), []byte("x"))
	old := openFile
	openFile = func(p string) (io.ReadCloser, error) {
		if p == locked {
			return nil, errors.New("used by another process")
		}
		return old(p)
	}
	defer func() { openFile = old }()
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret.txt"), []byte("dck_outside"))
	linked := os.Symlink(outside, filepath.Join(root, "link")) == nil
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitUnread || !strings.Contains(out, "not read: "+locked+": used by another process") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if linked && strings.Contains(out, "secret.txt") {
		t.Errorf("a link was followed\n%s", out)
	}
}

// Nested roots are scanned once: her profile holds LOCALAPPDATA and the vault.
func TestDedupe(t *testing.T) {
	p := t.TempDir()
	roots, err := dedupe([]string{filepath.Join(p, "AppData", "Local"), p, filepath.Join(p, "Vault"), p + "2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 || roots[0] != p || roots[1] != p+"2" {
		t.Errorf("roots %v; want %s and %s2", roots, p, p)
	}
}

// A folder named on the command line that is not there is no evidence: the
// verdict is could-not-check, never clean (a typo in -vault would otherwise
// pass). A default folder this PC does not have is listed and left.
func TestScanNamedFolderMissingCannotCheck(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "notes.txt"), []byte("nothing here"))
	typo := filepath.Join(root+"-typo", "Vault")
	for _, args := range [][]string{
		{"-root", root, "-root", typo},
		{"-root", root, "-vault", typo},
		{"-root", root, "-vault", filepath.Join(root, "notes.txt")}, // a file is not a folder
	} {
		code, out := scan(t, args, "")
		if code != ExitCouldNotScan || !strings.Contains(out, "MISSING: "+args[3]) || !strings.Contains(out, "a named folder is missing") {
			t.Errorf("%v: exit %d, want %d\n%s", args, code, ExitCouldNotScan, out)
		}
	}
	// The defaults: her profile is there, the rest of them are not.
	t.Setenv("USERPROFILE", root)
	t.Setenv("LOCALAPPDATA", filepath.Join(root+"-none", "Local"))
	t.Setenv("PROGRAMDATA", "")
	t.Setenv("ProgramFiles", root+"-none")
	code, out := scan(t, nil, "")
	if code != ExitClean || !strings.Contains(out, "not there, not scanned (a default folder): "+filepath.Join(root+"-none", "Local")) {
		t.Errorf("defaults: exit %d, want %d\n%s", code, ExitClean, out)
	}
	if code, out := scan(t, []string{"-vault", typo}, ""); code != ExitCouldNotScan || !strings.Contains(out, "MISSING: "+typo) {
		t.Errorf("defaults and a missing vault: exit %d, want %d\n%s", code, ExitCouldNotScan, out)
	}
}

// A key found is found, even when the control failed in the same pass: the
// verdict is found, and the report says the control failed.
func TestScanFindsEvenWithoutItsControl(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	found := write(t, filepath.Join(root, "config.toml"), []byte("api_key = \"dck_live_1234567890\"\n"))
	code, out := scan(t, []string{"-root", root, "-control", elsewhere}, "")
	if code != ExitFound || !strings.Contains(out, "FOUND: "+found) || !strings.Contains(out, "CONTROL FAILED: ") ||
		!strings.Contains(out, "keyscan: FOUND (a planted control was not found) (exit 1)") {
		t.Errorf("exit %d, want %d\n%s", code, ExitFound, out)
	}
}
