//go:build windows

package elevate

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// ntPathOf is the NT path of p itself (a link is not followed), the form imageName reports.
func ntPathOf(t *testing.T, p string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, fileReadAttributes, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	n, err := ntName(h)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func fixed(n string) func() (string, error) { return func() (string, error) { return n, nil } }

// Finding 2 of the review of #13, the probe's shape: the running program's file is moved aside and another file put at
// its path after the start. CopySelf must install the program that runs, not the file at the path.
func TestCopySelfInstallsTheRunningImageNotWhatIsAtItsPath(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(exe) // the image's bytes: a mapped image cannot be written while this process runs
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(orig)
	before, err := imageName()
	if err != nil {
		t.Fatal(err)
	}
	moved := exe + ".moved"
	if err := os.Rename(exe, moved); err != nil {
		t.Fatalf("move the running test binary aside: %v", err)
	}
	t.Cleanup(func() {
		os.Remove(exe)
		if err := os.Rename(moved, exe); err != nil {
			t.Errorf("put the test binary back: %v", err)
		}
	})
	plant := []byte("planted: not the program the administrator prompt approved\r\n")
	if err := os.WriteFile(exe, plant, 0o755); err != nil {
		t.Fatal(err)
	}
	after, err := imageName()
	if err != nil {
		t.Fatal(err)
	}
	exeNow, _ := os.Executable()
	t.Logf("os.Executable after the move %s; the image's name before %s, after %s", exeNow, before, after)
	if after == before {
		t.Fatalf("the image's name did not follow the move (%s): the probe moved nothing", after)
	}

	dst := filepath.Join(t.TempDir(), "jules-installer.exe")
	if err := (systemEnv{}).CopySelf(dst); err != nil {
		t.Fatalf("CopySelf: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != want {
		t.Fatalf("installed copy sha256 %x (%d bytes), running image %x (%d bytes): CopySelf installed the file at the program's path, not the program",
			sha256.Sum256(got), len(got), want, len(orig))
	}
	// an installed copy of the same bytes is kept; another one is moved aside and replaced
	if err := (systemEnv{}).CopySelf(dst); err != nil {
		t.Fatalf("CopySelf onto itself: %v", err)
	}
	if err := os.WriteFile(dst, plant, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (systemEnv{}).CopySelf(dst); err != nil {
		t.Fatalf("CopySelf over an older copy: %v", err)
	}
	if got, _ := os.ReadFile(dst); sha256.Sum256(got) != want {
		t.Fatalf("the older copy was not replaced by the running image (%d bytes)", len(got))
	}
	if old, _ := os.ReadFile(dst + ".old"); !bytes.Equal(old, plant) {
		t.Fatalf("the older copy was not kept aside: %q", old)
	}
}

func TestOpenImageRefusesWhatIsNotTheFileItNames(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.exe"), filepath.Join(dir, "b.exe")
	for p, s := range map[string]string{a: "a", b: "b"} {
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	na, nb := ntPathOf(t, a), ntPathOf(t, b)

	// permit: a name that stays put opens the file it names
	f, err := openImage(fixed(na))
	if err != nil {
		t.Fatalf("permit: %v", err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if string(got) != "a" {
		t.Fatalf("permit: read %q", got)
	}

	// the image's name changes while the file is opened: what was opened is not proven to be the image
	calls := 0
	moving := func() (string, error) {
		if calls++; calls == 1 {
			return na, nil
		}
		return nb, nil
	}
	if f, err := openImage(moving); err == nil || !strings.Contains(err.Error(), "moved") {
		if f != nil {
			f.Close()
		}
		t.Fatalf("a name that moved is accepted: %v", err)
	}

	// a name that reaches the file through a link: the file held has another name
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "c.exe"), []byte("c"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := (winAliasFS{}).MakeJunction(link, real); err != nil {
		t.Fatal(err)
	}
	if f, err := openImage(fixed(ntPathOf(t, link) + `\c.exe`)); err == nil || !strings.Contains(err.Error(), "moved") {
		if f != nil {
			f.Close()
		}
		t.Fatalf("a name through a link is accepted: %v", err)
	}

	// a folder or a link at the name is no program
	for _, p := range []string{link, filepath.Join(dir)} {
		if f, err := openImage(fixed(ntPathOf(t, p))); err == nil || !strings.Contains(err.Error(), "not a plain file") {
			if f != nil {
				f.Close()
			}
			t.Fatalf("%s is accepted as the program: %v", p, err)
		}
	}
}

// The proof in image_windows.go rests on this: while openImage holds a file, nobody can write it, rename it, or rename
// the folder it sits in. After the handle is closed all three work again (the control).
func TestAFileHeldWithoutDeleteSharingKeepsItsPath(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Downloads")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(folder, "jules-installer.exe")
	if err := os.WriteFile(p, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := openImage(fixed(ntPathOf(t, p)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p, p+".moved"); err == nil {
		t.Error("the held file was renamed")
	}
	if err := os.Rename(folder, folder+"2"); err == nil {
		t.Error("the folder above the held file was renamed")
	}
	if err := os.WriteFile(p, []byte("planted"), 0o755); err == nil {
		t.Error("the held file was written")
	}
	f.Close()
	if err := os.Rename(folder, folder+"2"); err != nil {
		t.Fatalf("control: the folder cannot be renamed after the handle is closed: %v", err)
	}
}
