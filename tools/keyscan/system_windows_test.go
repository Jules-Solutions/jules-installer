//go:build windows

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ownGroup starts the child in a process group of its own: Ctrl+Break, the one
// a program can send to a single group, then reaches the child alone. Go
// reports it as os.Interrupt, as it does Ctrl+C.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func interrupt(p *os.Process) error {
	err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(p.Pid))
	if errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		return errNoConsole
	}
	return err
}

// The streams of a file and of a folder are read, and their names; the report
// names the stream. An excluded file's streams are read too: its hash covers
// only its content.
func TestScanFindsStreams(t *testing.T) {
	const key = "dck_test_example1234"
	root := t.TempDir()
	file := write(t, filepath.Join(root, "download.zip"), []byte("clean"))
	folder := filepath.Dir(write(t, filepath.Join(root, "docs", "a.txt"), []byte("clean")))
	program := write(t, filepath.Join(root, "program.exe"), []byte("MZ dck_"))
	write(t, file+":Zone.Identifier", []byte("HostUrl=https://example.com/?key="+key))
	write(t, folder+":hidden", utf16le(key))
	write(t, folder+":second", []byte("clean"))
	write(t, program+":note", []byte(key))
	write(t, root+":top", []byte(key))
	write(t, filepath.Join(root, "docs", "a.txt")+":"+key, []byte("clean"))
	code, out := scan(t, []string{"-root", root, "-key-stdin", "-exclude", program + "=" + sum([]byte("MZ dck_"))}, key+"\n")
	for _, want := range []string{
		"FOUND: " + file + ":Zone.Identifier: her key (utf-8) x1 at [33]",
		"FOUND: " + folder + ":hidden: her key (utf-16le) x1 at [0]",
		"FOUND: " + program + ":note: her key (utf-8) x1 at [0]",
		"FOUND: " + root + ":top: her key (utf-8) x1 at [0]",
		"FOUND: " + filepath.Join(root, "docs", "a.txt") + ":dck_[redacted]: her key (in its name) x1",
		"excluded (path and sha256 match): " + program,
		"; 7 alternate data streams read", // the six above and the control's
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if code != ExitFound {
		t.Errorf("exit %d, want %d\n%s", code, ExitFound, out)
	}
}

// The control covers streams, and a stream that cannot be opened is listed as
// not read.
func TestScanStreamNotRead(t *testing.T) {
	root := t.TempDir()
	file := write(t, filepath.Join(root, "a.txt"), []byte("clean"))
	write(t, file+":held", []byte("dck_test_example1234"))
	name, err := windows.UTF16PtrFromString(file + ":held")
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitUnread || !strings.Contains(out, "not read: "+file+":held: ") || !strings.Contains(out, "control.txt:keyscan: prefix dck_ (utf-8) x1") {
		t.Errorf("exit %d, want %d\n%s", code, ExitUnread, out)
	}
}

// An error means a file system without streams only when it is one of the two
// that say so and the volume says so as well.
func TestNoStreams(t *testing.T) {
	p := write(t, filepath.Join(t.TempDir(), "a.txt"), nil)
	if named, err := namedStreams(p); err != nil || !named {
		t.Skipf("the temporary folder is on a file system without streams (%v)", err)
	}
	old := namedStreams
	defer func() { namedStreams = old }()
	for _, err := range []error{windows.ERROR_INVALID_PARAMETER, windows.ERROR_NOT_SUPPORTED} {
		namedStreams = old
		if noStreams(p, err) {
			t.Errorf("%v: believed on a volume with streams", err)
		}
		namedStreams = func(string) (bool, error) { return false, nil }
		if !noStreams(p, err) {
			t.Errorf("%v: not believed on a volume without streams", err)
		}
		namedStreams = func(string) (bool, error) { return false, errors.New("no answer") }
		if noStreams(p, err) {
			t.Errorf("%v: believed though the volume gave no answer", err)
		}
	}
	namedStreams = func(string) (bool, error) { return false, nil }
	if _, out := scan(t, []string{"-root", t.TempDir()}, ""); !strings.Contains(out, "no control in an alternate data stream") {
		t.Errorf("a file system without streams: the report does not say that no stream control was planted\n%s", out)
	}
	if noStreams(p, windows.ERROR_ACCESS_DENIED) {
		t.Error("access denied was taken for a file system without streams")
	}
}

// linkFolder makes link a junction to target: unlike a symlink it needs no
// right that a normal account does not have.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
}

// noDriver is a tag that no driver on this PC knows.
const noDriver = 0x1234

// reparse makes the file p a reparse point that is no link, as OneDrive does.
func reparse(t *testing.T, p string, tag uint32) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	data := struct { // REPARSE_GUID_DATA_BUFFER
		Tag            uint32
		Length, Unused uint16
		GUID           windows.GUID
		Data           [4]byte
	}{Tag: tag, Length: 4, GUID: windows.GUID{Data1: 0x6b657973, Data2: 0x6361}}
	size := unsafe.Sizeof(data)
	if tag&0x80000000 != 0 { // Microsoft's own tags carry no GUID: REPARSE_DATA_BUFFER
		size = 8 + uintptr(data.Length)
	}
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, (*byte)(unsafe.Pointer(&data)), uint32(size), nil, 0, &n, nil); err != nil {
		t.Fatal(err)
	}
}

// Go reports a junction and a OneDrive file alike, as irregular. The junction
// is a link: counted, never followed. The file is not read, and listed.
func TestScanReparsePoints(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "secret.txt"), []byte("dck_outside"))
	linkFolder(t, outside, filepath.Join(root, "junction"))
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitClean || !strings.Contains(out, "; 1 links and devices not followed") {
		t.Errorf("a junction: exit %d, want %d\n%s", code, ExitClean, out)
	}
	cloud := write(t, filepath.Join(root, "cloud.docx"), []byte("dck_test_example1234"))
	reparse(t, cloud, noDriver)
	if fi, err := os.Lstat(cloud); err != nil || fi.Mode()&fs.ModeIrregular == 0 {
		t.Fatalf("the test made no irregular file: %v, %v", fi.Mode(), err)
	}
	code, out = scan(t, []string{"-root", root}, "")
	if code != ExitUnread || !strings.Contains(out, "not read: "+cloud+": a reparse point that is no link (tag 0x00001234)") || !strings.Contains(out, "; 1 links and devices not followed") {
		t.Errorf("a reparse point that is no link: exit %d, want %d\n%s", code, ExitUnread, out)
	}
}

// Windows' app aliases are counted like links, or no real profile would ever
// read clean. A file with content under the same tag is not read, and listed.
func TestScanAppAliases(t *testing.T) {
	root := t.TempDir()
	reparse(t, write(t, filepath.Join(root, "winget.exe"), nil), tagAppAlias)
	code, out := scan(t, []string{"-root", root}, "")
	if code != ExitClean || !strings.Contains(out, "; 1 links and devices not followed") {
		t.Errorf("an app alias: exit %d, want %d\n%s", code, ExitClean, out)
	}
	full := write(t, filepath.Join(root, "full.exe"), []byte("dck_test_example1234"))
	reparse(t, full, tagAppAlias)
	code, out = scan(t, []string{"-root", root}, "")
	if code != ExitUnread || !strings.Contains(out, "not read: "+full+": ") {
		t.Errorf("content under an alias's tag: exit %d, want %d\n%s", code, ExitUnread, out)
	}
}

// Windows takes a path in any letter case and with short names: her key in one
// is hidden, and found, however the command line spells it.
func TestScanPathInAnotherCase(t *testing.T) {
	const key = "dck_test_example1234"
	dir := filepath.Dir(write(t, filepath.Join(t.TempDir(), "vault-"+key, "a.txt"), []byte("clean")))
	spelled := []string{strings.ToUpper(dir)}
	if name, err := windows.UTF16PtrFromString(dir); err == nil {
		short := make([]uint16, windows.MAX_PATH)
		if n, err := windows.GetShortPathName(name, &short[0], uint32(len(short))); err == nil && n > 0 {
			spelled = append(spelled, windows.UTF16ToString(short)) // the long name again where the volume keeps no short ones
		}
	}
	for _, root := range spelled {
		code, out := scan(t, []string{"-root", root, "-key-stdin"}, key+"\n")
		if code != ExitFound || !strings.Contains(out, ": her key (in its name) x1") {
			t.Errorf("-root in another spelling: exit %d, want %d\n%s", code, ExitFound, out)
		}
		if strings.Contains(strings.ToLower(out), "test_example1234") {
			t.Errorf("the output holds her key\n%s", out)
		}
	}
}

// The disk can hold names that Windows rewrites in a normal path ("foo." is
// "foo", "nul" the device; WSL and archive tools make them). Each is read as
// itself, and a folder too.
func TestScanNamesWindowsRewrites(t *testing.T) {
	root := t.TempDir()
	t.Cleanup(func() { _ = os.RemoveAll(verbatim(root)) }) // TempDir's own might not find them
	write(t, filepath.Join(root, "foo"), []byte("clean"))
	write(t, filepath.Join(root, "sub", "b.txt"), []byte("clean"))
	if err := os.Mkdir(verbatim(root)+`\sub.`, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{`foo.`, `nul`, `space `, `sub.\a.txt`}
	for _, n := range names {
		if err := os.WriteFile(verbatim(root)+`\`+n, []byte("dck_test_example"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out := scan(t, []string{"-root", root}, "")
	for _, n := range names {
		if !strings.Contains(out, "FOUND: "+root+`\`+n+": prefix dck_ (utf-8) x1") {
			t.Errorf("%q was not found: exit %d\n%s", n, code, out)
		}
	}
}

// verbatim and plain undo each other for a drive and for a network path.
func TestVerbatim(t *testing.T) {
	for p, want := range map[string]string{
		`C:\`:              `\\?\C:\`,
		`C:\a\foo.`:        `\\?\C:\a\foo.`,
		`\\server\share\a`: `\\?\UNC\server\share\a`,
	} {
		if got := verbatim(p); got != want || verbatim(got) != want || plain(got) != p {
			t.Errorf("%s: %s, and back %s", p, got, plain(got))
		}
	}
}
