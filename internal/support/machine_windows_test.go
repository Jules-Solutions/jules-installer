//go:build windows

package support

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// junction makes link a directory junction to target (mklink /J), as a program running as her can in her profile.
func junction(t *testing.T, link, target string) {
	t.Helper()
	out, err := runCmd(`mklink`, `/J`, link, target)
	if err != nil {
		t.Fatalf("mklink /J %s %s: %v %s", link, target, err, out)
	}
}

func runCmd(args ...string) (string, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	cmd := append([]string{"/c"}, args...)
	b, err := exec.Command(filepath.Join(sys, "cmd.exe"), cmd...).CombinedOutput()
	return string(b), err
}

// longName spells out the short (8.3) names in p: the CI runner's temp folder is C:\Users\RUNNER~1\..., and Windows
// answers with the long one.
func longName(t *testing.T, p string) string {
	t.Helper()
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatalf("the long name of %s: %v", p, err)
	}
	return windows.UTF16ToString(buf[:n])
}

// The real removal of her gate folder: everything in it goes, and a link inside it is removed without touching what
// it points to (a program running as her could point it at a folder only an administrator may change).
func TestRemoveTreeNeverFollowsALink(t *testing.T) {
	profile := t.TempDir()
	gateDir := filepath.Join(append([]string{profile}, HerGateDirParts...)...)
	if err := os.MkdirAll(filepath.Join(gateDir, "webview", "EBWebView"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(gateDir, "helper.log"), filepath.Join(gateDir, "webview", "EBWebView", "Local State")} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("not hers to lose"), 0o644); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(gateDir, "link"), outside)

	m := winMachine{}
	dir, exists, err := m.HerGateDir(profile)
	if err != nil || !exists || !strings.EqualFold(dir, gateDir) {
		t.Fatalf("HerGateDir: %s %v %v", dir, exists, err)
	}
	pending, err := m.RemoveTree(dir)
	if err != nil || len(pending) != 0 {
		t.Fatalf("RemoveTree: pending %v, %v", pending, err)
	}
	if _, exists, err := m.HerGateDir(profile); err != nil || exists {
		t.Fatalf("the gate folder is still there (%v)", err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "not hers to lose" {
		t.Fatalf("the folder the link pointed to was touched: %q %v", b, err)
	}
	if _, err := m.RemoveTree(outside); err == nil {
		t.Error("RemoveTree takes a folder that is not a gate folder")
	}
}

// A link on the way from the profile folder to the gate folder: the removal touches nothing under it.
func TestHerGateDirRefusesALinkOnTheWay(t *testing.T) {
	profile := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "Local")
	if err := os.MkdirAll(filepath.Join(elsewhere, "JulesSolutions", "gate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(profile, "AppData"), 0o755); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(profile, "AppData", "Local"), elsewhere)
	if _, _, err := (winMachine{}).HerGateDir(profile); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a link on the way is accepted: %v", err)
	}
	// control: the same folders without the link
	plain := t.TempDir()
	if err := os.MkdirAll(filepath.Join(append([]string{plain}, HerGateDirParts...)...), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := (winMachine{}).HerGateDir(plain); err != nil || !exists {
		t.Fatalf("control: %v %v", exists, err)
	}
}

// The Start-menu entry as written: read back through WScript.Shell, and the link file's own header (MS-SHLLINK
// ShellLinkHeader, ShowCommand at offset 0x3C) says SW_SHOWMINNOACTIVE.
func TestShortcutStartsMinimized(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "jules-installer.exe")
	if err := os.WriteFile(target, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, shortcutName)
	if err := writeShortcut(p, target, shortcutArgs); err != nil {
		t.Fatal(err)
	}
	st, err := readShortcut(p)
	if err != nil || !st.Exists || !strings.EqualFold(longName(t, st.Target), longName(t, target)) || st.Args != shortcutArgs || st.ShowCmd != ShortcutShowCmd {
		t.Fatalf("read back %+v (%v)", st, err)
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) < 0x4C {
		t.Fatalf("the link file: %d bytes (%v)", len(b), err)
	}
	if show := binary.LittleEndian.Uint32(b[0x3C:0x40]); show != 7 {
		t.Fatalf("the link header's ShowCommand is %d, want 7 (SW_SHOWMINNOACTIVE)", show)
	}
}

// The answer of a PowerShell call is its stdout alone: a progress record, a warning or an error record on stderr
// (CLIXML when no console is attached, as on the CI runner) must not become part of it.
func TestPowerShellAnswerIsStdoutAlone(t *testing.T) {
	out, err := ps(psRead, `Write-Progress -Activity 'x' -Status 'y'
Write-Warning 'w'
Write-Error 'e' -ErrorAction Continue
'{"ok":true}'`)
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("answer %q (%v)", out, err)
	}
	// a failure keeps what stderr said
	if _, err := ps(psRead, `throw 'kaputt'`); err == nil || !strings.Contains(err.Error(), "kaputt") {
		t.Fatalf("a failure: %v", err)
	}
}
