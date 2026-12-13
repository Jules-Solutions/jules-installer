//go:build windows

package elevate

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// runningImage is the test binary's path and the sha256 of its bytes (a mapped image cannot be written while it runs).
func runningImage(t *testing.T) (string, []byte, [32]byte) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return exe, b, sha256.Sum256(b)
}

func holdAndCopy(t *testing.T, dst string) error {
	t.Helper()
	self, err := (systemEnv{}).HoldSelf()
	if err != nil {
		return err
	}
	defer self.Close()
	return self.CopyTo(dst)
}

// Finding 2 of the review of #13, the probe's shape: the running program's file is moved aside and another file put at
// its path after the start. What is installed must be the program that runs, not the file at the path.
func TestHoldSelfInstallsTheRunningImageNotWhatIsAtItsPath(t *testing.T) {
	exe, orig, want := runningImage(t)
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
	t.Logf("the image's name before %s, after the file moved %s", before, after)
	if after == before {
		t.Fatalf("the image's name did not follow the move (%s): the probe moved nothing", after)
	}

	dst := filepath.Join(t.TempDir(), "jules-installer.exe")
	if err := holdAndCopy(t, dst); err != nil {
		t.Fatalf("HoldSelf, CopyTo: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != want {
		t.Fatalf("installed copy sha256 %x (%d bytes), running image %x (%d bytes): the file at the program's path was installed, not the program",
			sha256.Sum256(got), len(got), want, len(orig))
	}
	// an installed copy of the same bytes is kept; another one is moved aside and replaced
	if err := holdAndCopy(t, dst); err != nil {
		t.Fatalf("CopyTo onto itself: %v", err)
	}
	if err := os.WriteFile(dst, plant, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := holdAndCopy(t, dst); err != nil {
		t.Fatalf("CopyTo over an older copy: %v", err)
	}
	if got, _ := os.ReadFile(dst); sha256.Sum256(got) != want {
		t.Fatalf("the older copy was not replaced by the running image (%d bytes)", len(got))
	}
	if old, _ := os.ReadFile(dst + ".old"); !bytes.Equal(old, plant) {
		t.Fatalf("the older copy was not kept aside: %q", old)
	}
}

// r2 finding 1 of the review of #13, its probe B: the FOLDER of the running program is moved aside, and a file of the
// program's name is put in a new folder of the old name. The image's name does not follow a folder rename, so the name
// leads to the plant: the plant must be refused, and nothing installed.
//
// The probe runs in a child: a copy of this test binary, alone in a folder of this test's own, so the folder it moves
// holds nothing else (on the CI runner the go-build folder of the test binary cannot be renamed: access denied).
func TestHoldSelfRefusesAFilePlantedAfterTheFolderMoved(t *testing.T) {
	exe, b, _ := runningImage(t)
	runDir := filepath.Join(t.TempDir(), "Downloads")
	if err := os.Mkdir(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(runDir, filepath.Base(exe))
	if err := os.WriteFile(child, b, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "jules-installer.exe")
	cmd := exec.Command(child, "-test.run=^TestProbeBChild$", "-test.v")
	cmd.Env = append(os.Environ(), probeBEnv+"="+dst)
	out, err := cmd.CombinedOutput()
	t.Logf("the child (%v):\n%s", err, out)
	switch {
	case strings.Contains(string(out), "PROBE-B-INSTALLED"):
		t.Fatal("the plant is accepted as the program")
	case !strings.Contains(string(out), "PROBE-B-REFUSED"):
		t.Fatalf("the probe did not reach the refusal: %v", err)
	}
	if got, rerr := os.ReadFile(dst); rerr == nil {
		t.Fatalf("something was installed: %d bytes", len(got))
	}
}

const probeBEnv = "JULES_TEST_PROBE_B_DST"

// TestProbeBChild is probe B's body, run only by TestHoldSelfRefusesAFilePlantedAfterTheFolderMoved in its own copy
// of the test binary.
func TestProbeBChild(t *testing.T) {
	dst := os.Getenv(probeBEnv)
	if dst == "" {
		t.Skip("probe B's child: run by TestHoldSelfRefusesAFilePlantedAfterTheFolderMoved")
	}
	exe, _, _ := runningImage(t)
	dir := filepath.Dir(exe)
	before, err := imageName()
	if err != nil {
		t.Fatal(err)
	}
	moved := dir + ".moved"
	for i := 0; ; i++ { // a scanner may hold the new binary for a moment after its start
		if err = os.Rename(dir, moved); err == nil || i == 40 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("PROBE-B-NOT-RUN: move the running binary's folder aside: %v", err)
	}
	defer func() {
		os.RemoveAll(dir)
		os.Rename(moved, dir)
	}()
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("planted after the folder moved\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	after, err := imageName()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the image's name before %s, after the folder moved %s", before, after)
	if after != before {
		t.Fatalf("PROBE-B-NOT-RUN: the image's name followed the folder (%s)", after)
	}
	err = holdAndCopy(t, dst)
	got, rerr := os.ReadFile(dst)
	t.Logf("HoldSelf, CopyTo: %v; installed %d bytes (%v)", err, len(got), rerr)
	if err == nil || rerr == nil {
		t.Fatalf("PROBE-B-INSTALLED: %v", err)
	}
	if !strings.Contains(err.Error(), "not the file the running program was started from") {
		t.Fatalf("PROBE-B-OTHER: %v", err)
	}
	t.Logf("PROBE-B-REFUSED: %v", err)
}

// The identity proof itself: the image's own file passes; a copy of its bytes and another file are refused. A copy
// passing would mean the check compares content, which a planted copy of a signed program could pass (the control).
func TestImageIdentity(t *testing.T) {
	exe, orig, _ := runningImage(t)
	base, err := imageBase()
	if err != nil {
		t.Fatal(err)
	}
	name, err := imageName()
	if err != nil {
		t.Fatal(err)
	}
	f, err := holdFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := sameFileAsImage(f, base); err != nil {
		f.Close()
		t.Fatalf("permit: the image's own file %s is refused: %v", exe, err)
	}
	f.Close()

	dir := t.TempDir()
	cp, other := filepath.Join(dir, "copy.exe"), filepath.Join(dir, "other.exe")
	if err := os.WriteFile(cp, orig, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("another file"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{cp, other} {
		f, err := holdFile(ntPathOf(t, p))
		if err != nil {
			t.Fatal(err)
		}
		err = sameFileAsImage(f, base)
		f.Close()
		t.Logf("%s: %v", filepath.Base(p), err)
		if err == nil {
			t.Errorf("%s is taken for the running image", filepath.Base(p))
		}
	}
}

func TestOpenImageRefusesWhatIsNotTheImage(t *testing.T) {
	exe, orig, _ := runningImage(t)

	// permit: the image's own name opens the image's own file
	f, err := openImage(imageName, imageBase)
	if err != nil {
		t.Fatalf("permit: %v", err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, orig) {
		t.Fatalf("permit: read %d bytes of %s, want %d", len(got), exe, len(orig))
	}

	// a name that leads to another file
	dir := t.TempDir()
	cp := filepath.Join(dir, "copy.exe")
	if err := os.WriteFile(cp, orig, 0o755); err != nil {
		t.Fatal(err)
	}
	if f, err := openImage(fixed(ntPathOf(t, cp)), imageBase); err == nil {
		f.Close()
		t.Fatal("a copy of the program's bytes is taken for the program")
	}

	// a folder or a link at the name is no program
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := (winAliasFS{}).MakeJunction(link, real); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, dir} {
		if f, err := openImage(fixed(ntPathOf(t, p)), imageBase); err == nil || !strings.Contains(err.Error(), "not a plain file") {
			if f != nil {
				f.Close()
			}
			t.Fatalf("%s is accepted as the program: %v", p, err)
		}
	}
}

// The hold rests on this: while holdFile holds a file, nobody can write it, rename it, or rename the folder it sits
// in. After the handle is closed all three work again (the control).
func TestAFileHeldWithoutDeleteSharingKeepsItsPath(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Downloads")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(folder, "jules-installer.exe")
	if err := os.WriteFile(p, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := holdFile(ntPathOf(t, p))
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
