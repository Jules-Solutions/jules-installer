//go:build windows

package elevate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/winenv"
)

func currentUserSID(t *testing.T) string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Sid.String()
}

// The test runs as whoever runs it: the owners it accepts are that user and the Administrators (an elevated run).
func testOwners(t *testing.T) map[string]bool {
	return map[string]bool{currentUserSID(t): true, sidAdministrators: true, sidSystem: true}
}

func testSDDL(t *testing.T) string {
	return "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + currentUserSID(t) + ")"
}

func TestJunctionPointsToItsTargetAndIsRemovedAlone(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "vault")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "note.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fs := winAliasFS{}
	link := filepath.Join(dir, "old-path")
	if err := fs.MakeJunction(link, target); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(link, "note.md")); err != nil || string(b) != "x" {
		t.Fatalf("read through the junction: %q %v", b, err)
	}
	got, err := fs.JunctionTarget(link)
	if err != nil || !strings.EqualFold(filepath.Clean(got), filepath.Clean(target)) {
		t.Fatalf("junction target %q %v, want %q", got, err, target)
	}
	if exists, isDir, isReparse, err := fs.Stat(link); err != nil || !exists || !isDir || !isReparse {
		t.Fatalf("stat of the junction: %v %v %v %v", exists, isDir, isReparse, err)
	}
	if err := fs.RemoveDir(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); !os.IsNotExist(err) {
		t.Fatalf("the junction is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "note.md")); err != nil {
		t.Fatalf("removing the junction touched the vault: %v", err)
	}
}

func TestSecureDirCreatesAProtectedFolder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "JulesSolutions")
	if err := secureDir(p, testSDDL(t), testOwners(t)); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	ctl, _, err := sd.Control()
	if err != nil || ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("the DACL is not protected (control %#x, %v)", ctl, err)
	}
	// again: an existing folder of an accepted owner is accepted
	if err := secureDir(p, testSDDL(t), testOwners(t)); err != nil {
		t.Fatalf("second call: %v", err)
	}
	// an owner it does not accept is refused
	if err := secureDir(p, testSDDL(t), map[string]bool{sidSystem: true}); err == nil {
		t.Fatal("a folder of another owner is accepted")
	}
}

func TestSecureDirAndCheckTreeRefuseWhatWasPlanted(t *testing.T) {
	root := t.TempDir()
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	// the data folder planted as a junction
	planted := filepath.Join(root, "JulesSolutions")
	if err := (winAliasFS{}).MakeJunction(planted, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := secureDir(planted, testSDDL(t), testOwners(t)); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a junction at the data folder is accepted: %v", err)
	}
	// inside a real folder: a file with a second name, and a junction
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "setup-state-machine.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkTree(dir, testOwners(t), 2); err != nil {
		t.Fatalf("permit: a plain folder with a plain file is refused: %v", err)
	}
	victim := filepath.Join(elsewhere, "victim.txt")
	if err := os.WriteFile(victim, []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, filepath.Join(dir, "runs", "0123456789abcdef.json")); err != nil {
		t.Fatal(err)
	}
	if err := checkTree(dir, testOwners(t), 2); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Fatalf("a hard link in runs is accepted: %v", err)
	}
	os.Remove(filepath.Join(dir, "runs", "0123456789abcdef.json"))
	if err := (winAliasFS{}).MakeJunction(filepath.Join(dir, "runs", "sub"), elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := checkTree(dir, testOwners(t), 2); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a junction in runs is accepted: %v", err)
	}
}

// Finding 8 of the review of #13: below the root, an entry owned by an account the owner map does not accept is
// refused (contracts section 1, "a foreign owner"). The tree is the same in both calls; only the map differs.
func TestCheckTreeRefusesAnEntryAnotherOwnerHolds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(dir, "runs", "0123456789abcdef.json")
	if err := os.WriteFile(planted, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(planted, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	o, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	owner := o.String() // this test's account, or the Administrators when it runs elevated
	permit := map[string]bool{owner: true}
	if err := checkTree(dir, permit, 2); err != nil {
		t.Fatalf("permit: a tree of an accepted owner is refused: %v", err)
	}
	others := map[string]bool{}
	for s := range testOwners(t) {
		if s != owner {
			others[s] = true
		}
	}
	err = checkTree(dir, others, 2)
	if err == nil || !strings.Contains(err.Error(), "belongs to "+owner) {
		t.Fatalf("an entry of %s is accepted by an owner map without it: %v", owner, err)
	}
}

func TestConsoleFindsTheSignedInUser(t *testing.T) {
	c, err := systemEnv{}.Console()
	if err != nil {
		t.Skipf("no user at this machine's console (a CI runner): %v", err)
	}
	if !sidPattern.MatchString(c.UserSID) {
		t.Fatalf("console user %q is no account SID", c.UserSID)
	}
	if fi, err := os.Stat(c.ProfileDir); err != nil || !fi.IsDir() {
		t.Fatalf("profile folder %s: %v", c.ProfileDir, err)
	}
	found := false
	for _, p := range c.Profiles {
		if samePath(p, c.ProfileDir) {
			found = true
		}
	}
	if !found || !strictlyUnder(c.UsersRoot, c.ProfileDir) {
		t.Fatalf("profiles %v, root %s, hers %s", c.Profiles, c.UsersRoot, c.ProfileDir)
	}
}

// A step of the administrator phase stands in System32, wherever the program was started.
func TestAStepRunsInSystem32(t *testing.T) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	out, code, err := NewSystemEnv().Exec(context.Background(), filepath.Join(sys, "cmd.exe"), []string{"/d", "/c", "cd"}, []string{"SystemRoot=" + filepath.Dir(sys)})
	if got := strings.TrimSpace(string(out)); err != nil || code != 0 || !strings.EqualFold(got, sys) {
		t.Errorf("a step stands in %q (exit %d, %v), want %s", got, code, err, sys)
	}
}

// Finding 6 of the #10 review: a machine-scope step takes nothing from the environment it was started from but the
// account facts in winenv.AccountVars; the system folders, PATH, the module path and TEMP are built, not inherited.
func TestBuildStepEnvTakesNothingFromHerEnvironment(t *testing.T) {
	environ := []string{
		`Path=C:\Users\anna\bin;C:\Windows\System32`, `PSModulePath=C:\Users\anna\Documents\WindowsPowerShell\Modules`,
		`JULES_PROFILE_BUNDLE=C:\Users\anna\bundle`, `JULES_SETUP_STATE=C:\Users\anna\state.json`,
		`JULES_SETUP_PATH_EXCLUDE=C:\Windows\System32`, `ProgramData=C:\Users\anna\pd`, `SystemRoot=C:\Users\anna\win`,
		`ComSpec=C:\Users\anna\cmd.exe`, `TEMP=C:\Users\anna\tmp`, `PATHEXT=.PS1;.EXE`, `=C:=C:\`,
	}
	for _, a := range winenv.AccountVars { // permit: every account fact the code lets through, from its own list
		environ = append(environ, a+"=from-"+strings.ToLower(a))
	}
	sys, tmp := `C:\Windows\System32`, `C:\ProgramData\Jules Solutions\engine\tmp`
	got := buildStepEnv(environ, winenv.Folders{System: sys, ProgramFiles: `C:\Program Files`, ProgramFilesX86: `C:\Program Files (x86)`,
		CommonFiles: `C:\Program Files\Common Files`, ProgramData: `C:\ProgramData`}, tmp, `C:\Program Files\Jules Solutions`)
	vals := map[string]string{}
	for _, kv := range got {
		name, val, _ := strings.Cut(kv, "=")
		key := strings.ToUpper(name)
		if _, dup := vals[key]; dup {
			t.Errorf("%s set twice", name)
		}
		vals[key] = val
		if strings.Contains(strings.ToLower(val), `\users\anna`) {
			t.Errorf("%s comes from her environment: %s", name, val)
		}
		if strings.HasPrefix(key, "JULES_") && kv != "JULES_ENGINE_MACHINE=1" {
			t.Errorf("%s reaches the step", kv)
		}
	}
	for _, a := range winenv.AccountVars {
		if vals[strings.ToUpper(a)] != "from-"+strings.ToLower(a) {
			t.Errorf("the account fact %s is missing: %q", a, vals[strings.ToUpper(a)])
		}
	}
	want := map[string]string{
		"PATH":                               `C:\Windows\System32;C:\Windows;C:\Windows\System32\Wbem;C:\Windows\System32\WindowsPowerShell\v1.0;C:\Windows\System32\OpenSSH;C:\Program Files\Jules Solutions`,
		"PSMODULEPATH":                       `C:\Windows\System32\WindowsPowerShell\v1.0\Modules;C:\Program Files\WindowsPowerShell\Modules\`,
		"SYSTEMROOT":                         `C:\Windows`,
		"COMSPEC":                            `C:\Windows\System32\cmd.exe`,
		"PROGRAMDATA":                        `C:\ProgramData`,
		"TEMP":                               tmp,
		"TMP":                                tmp,
		"PATHEXT":                            ".COM;.EXE;.BAT;.CMD",
		"JULES_ENGINE_MACHINE":               "1",
		"NODEFAULTCURRENTDIRECTORYINEXEPATH": "1",
	}
	for k, v := range want {
		if vals[k] != v {
			t.Errorf("%s = %q, want %q", k, vals[k], v)
		}
	}
}

func TestStepEnvOnThisMachine(t *testing.T) {
	data := t.TempDir()
	env, err := systemEnv{}.StepEnv(data, `C:\Program Files\Jules Solutions`)
	if err != nil {
		t.Fatal(err)
	}
	sys, _ := windows.GetSystemDirectory()
	var path, temp string
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "PATH":
			path = val
		case "TEMP":
			temp = val
		}
	}
	if !strings.HasPrefix(path, sys+";") || temp != filepath.Join(data, "engine", "tmp") {
		t.Fatalf("PATH %q, TEMP %q", path, temp)
	}
	if fi, err := os.Stat(temp); err != nil || !fi.IsDir() {
		t.Fatalf("TEMP folder: %v", err)
	}
}

// Finding 9 of the review of #13: the elevated phase refuses a token that is not elevated, or not an administrator's.
func TestCheckElevatedRefusesWhatIsNotAnElevatedAdministrator(t *testing.T) {
	yes := func() (bool, error) { return true, nil }
	no := func() (bool, error) { return false, nil }
	if err := checkElevated(true, yes); err != nil {
		t.Fatalf("permit: an elevated administrator is refused: %v", err)
	}
	if err := checkElevated(false, yes); err == nil || !strings.Contains(err.Error(), "not elevated") {
		t.Fatalf("an unelevated token is accepted: %v", err)
	}
	if err := checkElevated(true, no); err == nil {
		t.Fatal("an elevated token without the Administrators is accepted")
	}
	// this test process: refused unless it runs elevated (a CI runner does; a desktop test run does not)
	elevatedNow := windows.GetCurrentProcessToken().IsElevated()
	err := systemEnv{}.CheckElevated()
	t.Logf("this process is elevated: %v; CheckElevated: %v", elevatedNow, err)
	if !elevatedNow && err == nil {
		t.Fatal("CheckElevated accepts this unelevated process")
	}
}

// Finding 10 of the review of #13: %ProgramFiles%\Jules Solutions gets the data folder's checks. A folder another owner
// holds, or one with something planted below it, is refused; a fresh one gets a protected DACL.
func TestInstallDirIsProtectedAndRefusesWhatWasPlanted(t *testing.T) {
	parent := t.TempDir()
	dir, err := installDirAt(parent, testSDDL(t), testOwners(t))
	if err != nil {
		t.Fatalf("permit: a fresh install folder: %v", err)
	}
	if dir != filepath.Join(parent, "Jules Solutions") {
		t.Fatalf("install folder %s", dir)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if ctl, _, err := sd.Control(); err != nil || ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("the install folder's DACL is not protected (control %#x, %v)", ctl, err)
	}
	o, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(dir, "engine", "1.2.3", "mcp", "server")
	if err := os.MkdirAll(steps, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(steps, "server.ps1"), []byte("# engine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := installDirAt(parent, testSDDL(t), testOwners(t)); err != nil {
		t.Fatalf("permit: an install folder holding an engine copy: %v", err)
	}
	elsewhere := filepath.Join(parent, "elsewhere")
	if err := os.Mkdir(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	// a link planted in the deepest folder of the engine copy
	link := filepath.Join(steps, "lib")
	if err := (winAliasFS{}).MakeJunction(link, elsewhere); err != nil {
		t.Fatal(err)
	}
	if _, err := installDirAt(parent, testSDDL(t), testOwners(t)); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a link in the engine copy is accepted: %v", err)
	}
	if err := (winAliasFS{}).RemoveDir(link); err != nil {
		t.Fatal(err)
	}
	// a file with a second name
	victim := filepath.Join(elsewhere, "victim.ps1")
	if err := os.WriteFile(victim, []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, filepath.Join(steps, "planted.ps1")); err != nil {
		t.Fatal(err)
	}
	if _, err := installDirAt(parent, testSDDL(t), testOwners(t)); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Fatalf("a hard link in the engine copy is accepted: %v", err)
	}
	os.Remove(filepath.Join(steps, "planted.ps1"))
	// an existing folder another owner holds
	others := map[string]bool{}
	for s := range testOwners(t) {
		if s != o.String() {
			others[s] = true
		}
	}
	if _, err := installDirAt(parent, testSDDL(t), others); err == nil || !strings.Contains(err.Error(), "belongs to") {
		t.Fatalf("an install folder of %s is accepted by an owner map without it: %v", o, err)
	}
	// the install folder itself a link
	parent2 := t.TempDir()
	if err := (winAliasFS{}).MakeJunction(filepath.Join(parent2, "Jules Solutions"), elsewhere); err != nil {
		t.Fatal(err)
	}
	if _, err := installDirAt(parent2, testSDDL(t), testOwners(t)); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("an install folder that is a link is accepted: %v", err)
	}
}

// The real install folder's DACL: SYSTEM, the Administrators and TrustedInstaller full control; the Users read and
// run, nothing more; protected.
func TestInstallSDDLLetsNoUserWrite(t *testing.T) {
	sd, err := windows.SecurityDescriptorFromString(installSDDL)
	if err != nil {
		t.Fatal(err)
	}
	if ctl, _, err := sd.Control(); err != nil || ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("not protected: %#x %v", ctl, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]windows.ACCESS_MASK{}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatalf("ACE %d is of type %d", i, ace.Header.AceType)
		}
		got[(*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()] = ace.Mask
	}
	const full = windows.ACCESS_MASK(0x1f01ff) // FILE_ALL_ACCESS
	want := map[string]windows.ACCESS_MASK{sidSystem: full, sidAdministrators: full, sidTrustedInstaller: full, "S-1-5-32-545": 0x1200a9}
	if len(got) != len(want) {
		t.Fatalf("ACEs %v, want %v", got, want)
	}
	for sid, m := range want {
		if got[sid] != m {
			t.Errorf("%s has %#x, want %#x", sid, got[sid], m)
		}
	}
}

// Finding 12 of the review of #13: the elevated phase reads the plan from its own path only. A link at the path or
// in a folder above it, a folder and a file with a second name are refused; the plain file is read.
func TestReadPlanReadsTheFileAtItsOwnPathOnly(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(good, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := readLimited(good, MaxPlanBytes); err != nil || string(b) != `[]` {
		t.Fatalf("permit: the plan file itself: %q %v", b, err)
	}
	if short, err := shortPath(good); err == nil && short != good {
		if b, err := readLimited(short, MaxPlanBytes); err != nil || string(b) != `[]` {
			t.Fatalf("permit: the plan by its short name %s: %q %v", short, b, err)
		}
	}
	protected := filepath.Join(dir, "admins-only")
	if err := os.Mkdir(protected, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(protected, "secret.json")
	if err := os.WriteFile(secret, []byte(`[{"step":"10","args":{}}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(dir, "plans")
	if err := (winAliasFS{}).MakeJunction(junction, protected); err != nil {
		t.Fatal(err)
	}
	refused := map[string]string{
		filepath.Join(junction, "secret.json"): "through a link",
		junction:                               "is a link",
		protected:                              "is a folder",
	}
	if err := os.Symlink(secret, filepath.Join(dir, "symlink.json")); err == nil {
		refused[filepath.Join(dir, "symlink.json")] = "is a link"
	} else {
		t.Logf("no file symbolic link case, this account may not create one: %v", err)
	}
	for p, want := range refused {
		if b, err := readLimited(p, MaxPlanBytes); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: read %q, %v; want a refusal %q", p, b, err, want)
		}
	}
	if err := os.Link(secret, filepath.Join(dir, "linked.json")); err != nil {
		t.Fatal(err)
	}
	if b, err := readLimited(filepath.Join(dir, "linked.json"), MaxPlanBytes); err == nil || !strings.Contains(err.Error(), "second name") {
		t.Errorf("a plan with a second name: read %q, %v", b, err)
	}
}

func shortPath(p string) (string, error) {
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}
