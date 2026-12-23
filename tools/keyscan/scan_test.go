package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestMain runs the test binary as keyscan itself for TestInterrupt.
func TestMain(m *testing.M) {
	if root := os.Getenv("KEYSCAN_TEST_ROOT"); root != "" {
		os.Exit(interruptedScan(root, os.Getenv("KEYSCAN_TEST_READ")))
	}
	os.Exit(m.Run())
}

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

// Her key or the prefix in a name is found, though the content is clean: in a
// file's name, in a folder's, and in the name of the root itself, in any letter
// case, as Windows takes a name in any.
func TestScanFindsNames(t *testing.T) {
	const key = "dck_test_example1234"
	for _, name := range []string{key, "backup-" + strings.ToUpper(key) + ".txt", "dck_"} {
		for where, plant := range map[string]func(root string) string{
			"a file":   func(root string) string { write(t, filepath.Join(root, "a", name), []byte("clean")); return root },
			"a folder": func(root string) string { write(t, filepath.Join(root, name, "b.txt"), []byte("clean")); return root },
			"the root": func(root string) string {
				return filepath.Dir(write(t, filepath.Join(root, name, "c.txt"), []byte("clean")))
			},
		} {
			code, out := scan(t, []string{"-root", plant(t.TempDir()), "-key-stdin"}, key+"\n")
			if code != ExitFound || !strings.Contains(out, ": prefix dck_ (in its name) x1") {
				t.Errorf("%s named %s: exit %d, want %d\n%s", where, name, code, ExitFound, out)
			}
			if whole := strings.Contains(out, ": her key (in its name) x1"); whole != (name != "dck_") {
				t.Errorf("%s named %s: her key in the name: %v\n%s", where, name, whole, out)
			}
		}
	}
}

// The control covers names: a pass that searched no names has no verdict.
func TestScanControlCoversNames(t *testing.T) {
	code, out := scan(t, []string{"-root", t.TempDir()}, "")
	if code != ExitClean || !regexp.MustCompile(`(?m)^control: .*keyscan-control-[0-9a-f]{8}.*: prefix dck_ \(in its name\) x1$`).MatchString(out) {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// No line holds her key or another platform key, whatever the line is about
// and in whatever letter case the path comes; the rest of the path stays, to
// find the file by.
func TestNoLineHoldsAKey(t *testing.T) {
	const key = "dck_test_example1234"
	keyLike := regexp.MustCompile(`(?i)dck_[a-z0-9]|test_example1234`)
	for _, stdin := range []string{key + "\n", ""} { // with her key's value, and with the prefix alone
		for _, name := range []string{key, strings.ToUpper(key)} {
			root := t.TempDir()
			dir := filepath.Join(root, "keep-"+name)
			hit := write(t, filepath.Join(dir, "hit.txt"), []byte(key))
			locked := write(t, filepath.Join(dir, "locked.txt"), []byte("x"))
			program := write(t, filepath.Join(dir, "program.exe"), []byte("MZ dck_"))
			none := filepath.Join(root+"-none", name)
			old := openFile
			openFile = func(p string) (io.ReadCloser, error) {
				if p == locked {
					return nil, &fs.PathError{Op: "open", Path: p, Err: errors.New("used by another process")}
				}
				return old(p)
			}
			t.Setenv("USERPROFILE", dir)
			t.Setenv("LOCALAPPDATA", none)
			t.Setenv("PROGRAMDATA", "")
			t.Setenv("ProgramFiles", "")
			for _, c := range []struct {
				args []string
				want string // the line this case is for
			}{
				{[]string{"-root", dir}, "FOUND: "},
				{[]string{"-root", dir}, "keyscan: roots "},
				{[]string{"-root", dir}, "control: "},
				{[]string{"-root", dir}, "not read: "},
				{[]string{"-root", dir, "-exclude", program + "=" + sum([]byte("MZ dck_"))}, "excluded (path and sha256 match): "},
				{[]string{"-root", dir, "-exclude", hit + "=" + sum(nil)}, "exclusion not matched"},
				{[]string{"-root", dir, "-vault", none}, "MISSING: "},
				{[]string{"-root", root, "-control", filepath.Join(t.TempDir(), name)}, "CONTROL FAILED: "},
				{nil, "not there, not scanned (a default folder): "},
				// On stderr.
				{[]string{"-root", none, "-control", dir}, "MISSING: "},
				{[]string{"-root", dir, "-exclude", hit}, "keyscan: -exclude "},
				{[]string{"-root", dir, "-control", hit}, "keyscan: planting the control in "},
				{[]string{"-" + name}, "flag provided but not defined: "},
			} {
				args := c.args
				if stdin != "" {
					args = append([]string{"-key-stdin"}, args...)
				}
				_, out := scan(t, args, stdin)
				if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(c.want) + `.*(?i:dck_)?\[redacted\]`).MatchString(out) {
					t.Errorf("%v: no line %q with a hidden key in\n%s", args, c.want, out)
				}
				if held := keyLike.FindString(out); held != "" {
					t.Errorf("%v: the output holds %q\n%s", args, held, out)
				}
			}
			openFile = old
		}
	}
}

// entry is a folder entry of a kind this test cannot make on every system.
type entry struct{ mode fs.FileMode }

func (e entry) Name() string               { return "report.docx" }
func (e entry) IsDir() bool                { return e.mode.IsDir() }
func (e entry) Type() fs.FileMode          { return e.mode.Type() }
func (e entry) Info() (fs.FileInfo, error) { return nil, errors.New("no info") }

// A file that Go reports as irregular (a OneDrive file) can hold content that
// the scan has not seen: it is listed as not read and keeps the verdict from
// clean. A symlink and a device are only counted.
func TestIrregularIsNotRead(t *testing.T) {
	p := write(t, filepath.Join(t.TempDir(), "report.docx"), []byte("x"))
	for mode, want := range map[fs.FileMode]int{fs.ModeIrregular: ExitUnread, fs.ModeSymlink: ExitClean, fs.ModeDevice: ExitClean} {
		s := &Scanner{controls: map[string]bool{"control": true}}
		w := &pass{Scanner: s, ctx: context.Background(), res: &Result{}}
		if err := w.visit(p, entry{mode}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		code := s.Report(&out, w.res)
		if listed := strings.Contains(out.String(), "not read: "+p+": "); code != want || listed != (want == ExitUnread) || (w.res.Skipped == 1) == listed {
			t.Errorf("%v: exit %d, want %d\n%s", mode, code, want, out.String())
		}
	}
}

// A list of streams that fails is a file not read, on any system.
func TestStreamsNotListedAreNotRead(t *testing.T) {
	root := t.TempDir()
	p := write(t, filepath.Join(root, "a.txt"), []byte("clean"))
	old := listStreams
	defer func() { listStreams = old }()
	listStreams = func(q string) ([]string, error) {
		if q == p {
			return nil, errors.New("access denied")
		}
		return old(q)
	}
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitUnread || !strings.Contains(out, "not read: "+p+": its alternate data streams: access denied") {
		t.Errorf("exit %d, want %d\n%s", code, ExitUnread, out)
	}
}

// The usage says that keyscan finds its own binary, and what to do about it.
func TestUsageNamesItsOwnBinary(t *testing.T) {
	_, out := scan(t, []string{"-h"}, "")
	for _, want := range []string{"keyscan's own binary holds the prefix", "outside the roots", "-exclude path=sha256"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// Her key is read into one buffer, and nothing behind its line is taken: what
// a buffered reader took would stay in memory.
func TestReadKey(t *testing.T) {
	in := strings.NewReader(" dck_test_example \r\nmore")
	key, err := readKey(in)
	if err != nil || string(key) != "dck_test_example" {
		t.Errorf("key %q, %v", key, err)
	}
	if rest, _ := io.ReadAll(in); string(rest) != "more" {
		t.Errorf("left on stdin: %q, want %q", rest, "more")
	}
	if _, err := readKey(strings.NewReader(strings.Repeat("x", maxKey+1))); err == nil {
		t.Error("a line longer than any key was taken")
	}
}

// slowReader never ends: it gives a little at a time, or hangs in its first read.
type slowReader struct{ hang bool }

func (r slowReader) Read(p []byte) (int, error) {
	fmt.Println("reading")
	if r.hang {
		time.Sleep(time.Hour)
	}
	time.Sleep(10 * time.Millisecond)
	return len(p), nil
}
func (slowReader) Close() error { return nil }

// interruptedScan is keyscan over root, where the file "slow" never ends.
func interruptedScan(root, read string) int {
	chunkSize, stopWait = 512, 200*time.Millisecond
	old := openFile
	openFile = func(p string) (io.ReadCloser, error) {
		if filepath.Base(p) == "slow" {
			return slowReader{hang: read == "hangs"}, nil
		}
		return old(p)
	}
	return run([]string{"-root", root}, os.Stdin, os.Stdout, os.Stderr)
}

// errNoConsole is interrupt's answer on Windows when the tests run without one.
var errNoConsole = errors.New("no console to send Ctrl+Break through")

// Ctrl+C in the middle of a pass removes the planted controls and gives no
// verdict but could-not-check, even when a read hangs.
func TestInterrupt(t *testing.T) {
	for _, read := range []string{"goes on", "hangs"} {
		root := t.TempDir()
		write(t, filepath.Join(root, "slow"), nil)
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "KEYSCAN_TEST_ROOT="+root, "KEYSCAN_TEST_READ="+read)
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = cmd.Stdout
		ownGroup(cmd)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		kill := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
		lines := bufio.NewReader(pipe)
		if line, err := lines.ReadString('\n'); strings.TrimSpace(line) != "reading" {
			t.Fatalf("a read that %s: %q, %v", read, line, err)
		}
		if planted, _ := filepath.Glob(filepath.Join(root, "keyscan-control-*")); len(planted) != 1 {
			t.Fatalf("a read that %s: no control planted: %v", read, planted)
		}
		if err := interrupt(cmd.Process); err != nil {
			_ = cmd.Process.Kill()
			if errors.Is(err, errNoConsole) {
				t.Skip(err)
			}
			t.Fatal(err)
		}
		rest, _ := io.ReadAll(lines)
		_ = cmd.Wait()
		kill.Stop()
		out := strings.ReplaceAll(strings.ReplaceAll(string(rest), "\r", ""), "reading\n", "")
		if code := cmd.ProcessState.ExitCode(); code != ExitCouldNotScan || !strings.Contains(out, "COULD NOT CHECK") || !strings.Contains(out, "stopped before its end") {
			t.Errorf("a read that %s: exit %d, want %d\n%s", read, code, ExitCouldNotScan, out)
		}
		if left, _ := filepath.Glob(filepath.Join(root, "keyscan-control-*")); len(left) != 0 {
			t.Errorf("a read that %s: the controls are still there: %v", read, left)
		}
	}
}

// A root that is itself a link is followed: the caller named it. Counted as a
// link like any other, a vault behind one would read as clean.
func TestScanRootThatIsALink(t *testing.T) {
	root, target := t.TempDir(), t.TempDir()
	write(t, filepath.Join(target, "sub", "config.toml"), []byte("dck_test_example"))
	link := filepath.Join(t.TempDir(), "vault")
	linkFolder(t, target, link)
	code, out := scan(t, []string{"-root", root, "-vault", link}, "")
	if code != ExitFound || !strings.Contains(out, "FOUND: "+filepath.Join(link, "sub", "config.toml")+": ") {
		t.Errorf("exit %d, want %d\n%s", code, ExitFound, out)
	}
}

// What the command line says is all taken: a stray word (a path with a space
// and no quotes) would drop the flags after it, a second -vault the first, and
// an empty -vault (a variable that is not set) itself.
func TestScanDropsNoFolderNamed(t *testing.T) {
	clean, dirty := t.TempDir(), t.TempDir()
	found := write(t, filepath.Join(dirty, "config.toml"), []byte("dck_test_example"))
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"-root", clean, "Muster", "-vault", dirty}, ExitCouldNotScan, "keyscan: \"Muster\" belongs to no flag"},
		{[]string{"-root", clean, "-vault", dirty, "-vault", clean}, ExitFound, "FOUND: " + found + ": "},
		{[]string{"-root", clean, "-vault", ""}, ExitCouldNotScan, "a named folder is missing"},
	} {
		if code, out := scan(t, c.args, ""); code != c.code || !strings.Contains(out, c.want) {
			t.Errorf("%v: exit %d, want %d\n%s", c.args, code, c.code, out)
		}
	}
}

// failing gives its text, then an error, as a file does that another program
// has locked in part.
type failing struct{ io.Reader }

func (f failing) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	if err == io.EOF {
		err = errors.New("another process has locked a portion of the file")
	}
	return n, err
}
func (failing) Close() error { return nil }

// What was found in a file before a read error is found, and the file is
// listed as not read too.
func TestScanFindsBeforeAReadError(t *testing.T) {
	root := t.TempDir()
	p := write(t, filepath.Join(root, "state.db"), []byte("x"))
	old := openFile
	defer func() { openFile = old }()
	openFile = func(q string) (io.ReadCloser, error) {
		if q == p {
			return failing{strings.NewReader("dck_test_example")}, nil
		}
		return old(q)
	}
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitFound || !strings.Contains(out, "FOUND: "+p+": ") || !strings.Contains(out, "not read: "+p+": another process") {
		t.Errorf("exit %d, want %d\n%s", code, ExitFound, out)
	}
}

// The report says when it planted no control in a stream: either there is one,
// or the line that says why not.
func TestTheReportNamesAMissingStreamControl(t *testing.T) {
	_, out := scan(t, []string{"-root", t.TempDir()}, "")
	planted := regexp.MustCompile(`(?m)^control: .*control\.txt:keyscan: `).MatchString(out)
	if said := strings.Contains(out, "no control in an alternate data stream"); said == planted {
		t.Errorf("a stream control %v, its absence said %v\n%s", planted, said, out)
	}
}
