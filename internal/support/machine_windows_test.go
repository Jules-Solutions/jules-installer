//go:build windows

package support

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/winenv/winenvtest"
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

// herFolder makes a profile with a gate folder: her helper's log, and a file of the window.
func herFolder(t *testing.T) (profile, gateDir string) {
	t.Helper()
	profile = t.TempDir()
	gateDir = filepath.Join(append([]string{profile}, HerGateDirParts...)...)
	if err := os.MkdirAll(filepath.Join(gateDir, "webview", "EBWebView"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(gateDir, "helper.log"), filepath.Join(gateDir, "webview", "EBWebView", "Local State")} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return profile, gateDir
}

// The real removal of her gate folder: everything in it goes, and a link inside it is removed without touching what
// it points to (a program running as her could point it at a folder only an administrator may change).
func TestRemoveHerFilesNeverFollowsALink(t *testing.T) {
	profile, gateDir := herFolder(t)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("not hers to lose"), 0o644); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(gateDir, "link"), outside)
	if h, err := (winMachine{}).RemoveHerFiles(profile); err != nil || h != (HerFiles{Found: true}) {
		t.Fatalf("%+v %v", h, err)
	}
	if _, err := os.Lstat(gateDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the gate folder is still there (%v)", err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "not hers to lose" {
		t.Fatalf("the folder the link pointed to was touched: %q %v", b, err)
	}
	if h, err := (winMachine{}).RemoveHerFiles(profile); err != nil || h != (HerFiles{}) {
		t.Errorf("a second time: %+v %v", h, err)
	}
}

// Review finding 6a's probe: an ordinary program waits until the removal walks through the webview folder, moves the
// folder away and puts a junction to another folder in its place. Whatever comes of the removal, the file there stays.
func TestRemoveHerFilesWhileALinkIsPutInItsWay(t *testing.T) {
	swapped := 0
	for round := 0; round < 5; round++ {
		profile, gateDir := herFolder(t)
		web := filepath.Join(gateDir, "webview")
		for i := 0; i < 1500; i++ {
			if err := os.WriteFile(filepath.Join(web, fmt.Sprintf("a%05d", i)), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		outside := t.TempDir()
		target := filepath.Join(outside, "zz-target.txt")
		if err := os.WriteFile(target, []byte("admin only"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(web, "zz-target.txt"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for { // the walk has begun when the first files are gone
				if _, err := os.Lstat(filepath.Join(web, "a00003")); err != nil {
					break
				}
			}
			for i := 0; i < 200; i++ {
				if err := os.Rename(web, filepath.Join(profile, "moved")); err == nil {
					if out, err := runCmd("mklink", "/J", web, outside); err == nil {
						swapped++
					} else {
						t.Logf("round %d: %s", round, out)
					}
					return
				}
			}
		}()
		_, err := (winMachine{}).RemoveHerFiles(profile)
		<-done
		if b, rerr := os.ReadFile(target); rerr != nil || string(b) != "admin only" {
			t.Fatalf("round %d: the removal (%v) reached the file outside the profile: %q %v", round, err, b, rerr)
		}
	}
	t.Logf("the folder was swapped in %d of 5 rounds", swapped)
}

// A link on the way from the profile folder to the gate folder, or a profile that is a link: what is behind it stays.
func TestRemoveHerFilesWithALinkOnTheWay(t *testing.T) {
	behind := t.TempDir()
	kept := filepath.Join(behind, "JulesSolutions", "gate", "helper.log")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	if err := os.Mkdir(filepath.Join(profile, "AppData"), 0o755); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(profile, "AppData", "Local"), behind)
	if h, err := (winMachine{}).RemoveHerFiles(profile); err == nil {
		t.Errorf("a link on the way is accepted: %+v", h)
	}
	real, _ := herFolder(t)
	link := filepath.Join(t.TempDir(), "profile")
	junction(t, link, real)
	if h, err := (winMachine{}).RemoveHerFiles(link); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("a profile that is a link is accepted: %+v %v", h, err)
	}
	for _, p := range []string{kept, filepath.Join(append(append([]string{real}, HerGateDirParts...), "helper.log")...)} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// A file her open window holds is no failure: the window removes it itself when it closes. Everything else goes.
func TestRemoveHerFilesInUse(t *testing.T) {
	profile, gateDir := herFolder(t)
	p := filepath.Join(gateDir, "webview", "EBWebView", "Local State")
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0) // not shared for deletion
	if err != nil {
		t.Fatal(err)
	}
	got, err := (winMachine{}).RemoveHerFiles(profile)
	windows.CloseHandle(h)
	if err != nil || got != (HerFiles{Found: true, InUse: true}) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(gateDir, "helper.log")); err == nil {
		t.Error("a file nobody holds is still there")
	}
	if got, err := (winMachine{}).RemoveHerFiles(profile); err != nil || got.InUse {
		t.Errorf("after the window closed: %+v %v", got, err)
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
	winenvtest.Elevated(t)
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

// Names go into PowerShell and come back unchanged, whatever the PC's code page: the guard task's «Wächter», and a name
// that would end a quoted text at a typographic quote and run what follows (review finding 1).
func TestPowerShellKeepsNames(t *testing.T) {
	winenvtest.Elevated(t)
	for _, name := range []string{gate.GuardTaskName, "x’; Write-Output INJECTED; ‘y", "a'b", "‚q‛", "Анна 安娜", "$env:TEMP `n \"x\""} {
		out, err := ps(psRead, "ConvertTo-Json -Compress -InputObject @("+quote(name)+")")
		if err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if got, err := gate.ParseNames([]byte(out)); err != nil || !slices.Equal(got, []string{name}) {
			t.Errorf("%q comes back as %q (%v)", name, got, err)
		}
	}
}

// What the firewall commands say, word for word: on is on, and the block rule is made enabled (review finding 14, M9,
// M10). The read tells a missing rule from a firewall that does not answer (finding 8).
func TestFirewallScripts(t *testing.T) {
	for on, want := range map[bool]string{
		true:  "Set-NetFirewallRule -Name '" + gate.BlockRuleName + "' -Enabled True -ErrorAction Stop",
		false: "Set-NetFirewallRule -Name '" + gate.BlockRuleName + "' -Enabled False -ErrorAction Stop",
	} {
		if got := ruleEnabledScript(gate.BlockRuleName, on); got != want {
			t.Errorf("%v: %s", on, got)
		}
	}
	s, err := createBlockRuleScript()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-Direction Inbound", "-Action Block", "-Enabled True", "-LocalPort 22", "'100.64.0.0/10'", "'fd7a:115c:a1e0::/48'"} {
		if !strings.Contains(s, want) {
			t.Errorf("the block rule is made without %s:\n%s", want, s)
		}
	}
	read, err := gate.RuleReadScript("jules-gibt-es-nicht")
	if err != nil {
		t.Fatal(err)
	}
	winenvtest.Elevated(t)
	if out, err := ps(psRead, read); err != nil || lastLine(out) != `{"exists":false}` {
		t.Errorf("a rule that is not there: %q %v", out, err)
	}
	broken := "function Get-NetFirewallRule { [CmdletBinding()] param($Name) Write-Error 'the firewall does not answer' }\n"
	if out, err := ps(psRead, broken+read); err == nil {
		t.Errorf("a firewall that does not answer reads as %q", out)
	}
}

// Every firewall command names its module first, and nothing else does: without it the first command after a start
// searches all of PowerShell's module folders.
func TestFirewallCommandsNameTheirModule(t *testing.T) {
	winenvtest.Elevated(t)
	block, err := createBlockRuleScript()
	if err != nil {
		t.Fatal(err)
	}
	read, err := gate.RuleReadScript(gate.BlockRuleName)
	if err != nil {
		t.Fatal(err)
	}
	others, err := gate.OtherPort22Script(gate.BlockRuleName)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{block, read, others, gate.FirewallOffScript, ruleEnabledScript(OpenSSHRule, true)} {
		if got := withModule(s); got != "Import-Module NetSecurity\n"+s {
			t.Errorf("the module is not named first:\n%s", got)
		}
	}
	for _, s := range []string{"Get-WindowsCapability -Online", "Get-ScheduledTask"} {
		if got := withModule(s); got != s {
			t.Errorf("%s became %s", s, got)
		}
	}
	// no command here loads the module by itself: it is there because ps named it, or it is not there
	for text, want := range map[string]string{"# Get-NetFirewallRule\n": "loaded: NetSecurity", "": "loaded:"} {
		if out, err := ps(psRead, text+`"loaded: $((Get-Module NetSecurity).Name)"`); err != nil || lastLine(out) != want {
			t.Errorf("%q: %q %v, want %q", text, out, err, want)
		}
	}
}

// The elevated setup uses Windows' own modules, whatever the module path of the process says (winenv has the control).
func TestSetupUsesWindowsOwnModules(t *testing.T) {
	winenvtest.Elevated(t)
	dir := t.TempDir()
	for _, m := range []string{"NetSecurity", "ScheduledTasks"} {
		if err := os.Mkdir(filepath.Join(dir, m), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, m, m+".psm1"), []byte("# another module of the same name\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PSModulePath", dir+";"+os.Getenv("PSModulePath"))
	out, err := ps(psRead, "Import-Module NetSecurity, ScheduledTasks\n(Get-Module NetSecurity, ScheduledTasks | ForEach-Object ModuleBase) -join '|'")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ToLower(lastLine(out)); strings.Count(got, `\system32\windowspowershell\v1.0\modules\`) != 2 {
		t.Errorf("the modules come from %s", got)
	}
}

// Windows' answers, read as Windows gives them.
func TestParseFirewallAnswers(t *testing.T) {
	r, err := parseRule(`{"exists":true,"enabled":true,"shape":"x","remote":["100.64.0.0/255.192.0.0","fd7a:115c:a1e0::/48"]}`)
	if err != nil || !r.Exists || !r.Enabled || !slices.Equal(r.Remote, BlockRemote) {
		t.Errorf("rule %+v %v", r, err)
	}
	for in, want := range map[string][]string{`{"read":3,"off":[]}`: nil, `{"read":3,"off":"Public"}`: {"Public"}, `{"read":3,"off":["Domain","Public"]}`: {"Domain", "Public"}} {
		if off, err := parseFirewallOff(in); err != nil || !slices.Equal(off, want) {
			t.Errorf("%s: %v %v", in, off, err)
		}
	}
	for _, bad := range []string{`{"read":0,"off":[]}`, `{"read":2,"off":[]}`, ``} {
		if off, err := parseFirewallOff(bad); err == nil {
			t.Errorf("%q reads as %v", bad, off)
		}
	}
	// this PC's own firewall answers in the same form
	winenvtest.Elevated(t)
	if _, err := (winMachine{}).FirewallOff(); err != nil {
		t.Errorf("this PC: %v", err)
	}
	if _, err := (winMachine{}).OtherPort22Rules(); err != nil {
		t.Errorf("this PC: %v", err)
	}
}

// Tasks and folders of this PC, read only: a folder that is not there is no error, the scheduler's root is never taken
// for a folder of the gate's, and a scheduler that does not answer is no empty folder (review findings 1 and 8).
func TestTaskReads(t *testing.T) {
	winenvtest.Elevated(t)
	m := winMachine{}
	if names, exists, err := m.Tasks(`\jules gibt es nicht`); err != nil || exists || len(names) != 0 {
		t.Errorf("a missing folder: %v %v %v", names, exists, err)
	}
	if ok, err := m.TaskExists(`\`, "jules gibt es nicht"); err != nil || ok {
		t.Errorf("a missing task: %v %v", ok, err)
	}
	for name, broken := range map[string]string{
		"does not answer": "function New-Object { throw 'no answer' }\n",
		"denies the folder": `function New-Object($ComObject) {
  $o = [pscustomobject]@{}
  $o | Add-Member ScriptMethod Connect { }
  $o | Add-Member ScriptMethod GetFolder { throw [UnauthorizedAccessException]::new('denied') }
  $o
}
`,
	} {
		if out, err := ps(psRead, broken+fmt.Sprintf(openTaskFolder, quote(TaskFolder))+"'empty'"); err == nil {
			t.Errorf("a scheduler that %s reads as %q", name, out)
		}
	}
	for _, bad := range []string{`\`, ``, `\a\b`, `a`} {
		if s, err := deleteTaskFolderScript(bad); err == nil {
			t.Errorf("%q can be deleted: %s", bad, s)
		}
	}
}

// Two passwords have nothing in common but the characters Windows asks for (review finding 14, M6).
func TestRandomPassword(t *testing.T) {
	a, err := randomPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, err := randomPassword()
	if err != nil {
		t.Fatal(err)
	}
	pa, pb := windows.UTF16ToString(a), windows.UTF16ToString(b)
	if len(pa) != base64.RawURLEncoding.EncodedLen(32)+4 || len(pb) != len(pa) || pa[:43] == pb[:43] {
		t.Errorf("passwords of %d and %d characters, the random parts equal: %v", len(pa), len(pb), pa[:43] == pb[:43])
	}
	zero(a)
	if windows.UTF16ToString(a) != "" {
		t.Error("the password is still in memory after zero")
	}
}

// The permission reader on real files: it names a stranger who is let in, and takes the key file's own permissions
// (review finding 14, M7 and M8).
func TestFileACL(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	set := func(sddl string) FileACL {
		t.Helper()
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatal(err)
		}
		a, err := fileACL(p)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := set("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FW;;;BU)(A;;0x120089;;;OW)")
	if !slices.Contains(a.Grantees, "S-1-5-32-545") || !a.Protected {
		t.Errorf("a file every user may write reads as %+v", a)
	}
	a.Owner = gate.AdministratorsSID // the file is ours here; the grants are what is judged
	if checkAdminACL(a) == nil {
		t.Errorf("a file every user may write passes: %+v", a)
	}
	sd, err := windows.SecurityDescriptorFromString(adminOnlySDDL)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := aclOf(sd); err != nil || checkAdminACL(a) != nil {
		t.Errorf("the key file's own permissions: %+v %v %v", a, err, checkAdminACL(a))
	}
}

// sshd's dependency list as ChangeServiceConfig takes it. No dependency is an empty list, not "leave it as it is"
// (review finding 14, M19).
func TestDependencyBlock(t *testing.T) {
	for _, c := range []struct {
		deps []string
		want string
	}{{nil, "\x00\x00"}, {[]string{"a"}, "a\x00\x00"}, {[]string{"JulesSupportGate", "Tcpip"}, "JulesSupportGate\x00Tcpip\x00\x00"}} {
		b, err := dependencyBlock(c.deps)
		var want []uint16
		for _, r := range c.want {
			want = append(want, uint16(r))
		}
		if err != nil || !slices.Equal(b, want) {
			t.Errorf("%v: %v (%v)", c.deps, b, err)
		}
	}
	for _, bad := range []string{"", "a\x00b"} {
		if _, err := dependencyBlock([]string{bad}); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
}

// %ProgramData%\ssh made by an ordinary user, or through a link, is refused before setup changes anything, and again
// when setup is about to use it (review finding 6b).
func TestTheSSHFolderOfAnOrdinaryUserIsRefused(t *testing.T) {
	if err := elevate.CheckDir(filepath.Join(t.TempDir(), "ssh"), sshDirDepth); err != nil {
		t.Errorf("a folder that is not there: %v", err)
	}
	theirs := filepath.Join(t.TempDir(), "ssh")
	if err := os.Mkdir(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "ssh")
	junction(t, link, theirs)
	for _, p := range []string{theirs, link} {
		if owner, err := fileACL(p); err == nil && owner.Owner == gate.AdministratorsSID && p == theirs {
			t.Log("this test runs as an administrator whose folders belong to the Administrators: only the link is tried")
			continue
		}
		if err := elevate.CheckDir(p, sshDirDepth); err == nil {
			t.Errorf("%s passes the check", p)
		}
		if err := elevate.SecureDir(p, sshDirSDDL); err == nil {
			t.Errorf("%s is taken over", p)
		}
	}
}

// sshd's answer, as the task that asks it as SYSTEM leaves it. An answer that is not there, or says that sshd failed,
// is an error, never empty settings.
func TestParseSshdAnswer(t *testing.T) {
	e, err := parseSshdAnswer("x", `{"exit":0,"out":"port 22\nallowusers jules-support"}`)
	if err != nil || e.one("port") != "22" || e.one("allowusers") != SupportUser {
		t.Errorf("%v %v", e, err)
	}
	for _, bad := range []string{"", "{}", `{"out":"port 22"}`, `{"exit":255,"out":"ga_init, unable to resolve user jules-support"}`} {
		if e, err := parseSshdAnswer("x", bad); err == nil {
			t.Errorf("%q reads as %v", bad, e)
		}
	}
	s, err := askSshdScript(`C:\ps.exe`, `C:\sshd.exe`, "user=o'neil,host=h,addr=h", `C:\out.json`)
	if err != nil {
		t.Fatal(err)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.SplitN(strings.SplitN(s, "-EncodedCommand ", 2)[1], "\n", 2)[0], "'"))
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	if inner := windows.UTF16ToString(u); !strings.Contains(inner, "-C 'user=o''neil,host=h,addr=h'") || strings.Contains(s, "%!") || strings.Contains(inner, "%!") {
		t.Errorf("the script:\n%s\n%s", s, inner)
	}
}

// Only administrators may write below System32 and Program Files; the rest of drive C: is open to every user.
func TestBelow(t *testing.T) {
	const sys, programs = `C:\Windows\System32`, `C:\Program Files`
	for _, p := range []string{`C:\Windows\System32\OpenSSH\sshd.exe`, `c:\windows\system32\openssh\SSHD.EXE`, `C:\Program Files\OpenSSH\sshd.exe`} {
		if !below(sys, p) && !below(programs, p) {
			t.Errorf("%s is refused", p)
		}
	}
	for _, p := range []string{`C:\OpenSSH\sshd.exe`, `C:\Windows\System32\..\..\OpenSSH\sshd.exe`, `C:\Program Files Extra\sshd.exe`, `D:\Windows\System32\OpenSSH\sshd.exe`, `\\srv\share\sshd.exe`, sys} {
		if below(sys, p) || below(programs, p) {
			t.Errorf("%s is taken", p)
		}
	}
	if exe, protected, err := (winMachine{}).SshdProgram(); err == nil && !protected {
		t.Errorf("Windows' own sshd %s is refused", exe)
	}
}
