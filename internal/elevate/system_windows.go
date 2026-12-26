//go:build windows

package elevate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/Jules-Solutions/jules-installer/internal/winenv"
)

var (
	modwtsapi32                     = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInformationW = modwtsapi32.NewProc("WTSQuerySessionInformationW")
	modshell32                      = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW             = modshell32.NewProc("ShellExecuteExW")
)

const (
	wtsUserName            = 5
	wtsDomainName          = 7
	profileListKey         = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`
	sidAdministrators      = "S-1-5-32-544"
	sidSystem              = "S-1-5-18"
	fsctlSetReparsePoint   = 0x000900A4
	ioReparseTagMountPoint = 0xA0000003
	fileReadAttributes     = 0x80
	fileDeleteChild        = 0x40
	waitTimeout            = 0x102
	seeMaskNoCloseProcess  = 0x40
	seeMaskNoAsync         = 0x100
	seeMaskNoZoneChecks    = 0x00800000
	// FILE_GENERIC_READ | FILE_GENERIC_EXECUTE: what she gets on the data folder
	readExecute         = "0x1200a9"
	sidTrustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	// installSDDL is %ProgramFiles%\Jules Solutions' protected DACL (review of #13, finding 10): SYSTEM, the
	// Administrators and TrustedInstaller change it, every user reads and runs what is in it (the program the gate
	// service runs, the engine copy).
	installSDDL = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sidTrustedInstaller + ")(A;OICI;" + readExecute + ";;;BU)"
	// installTreeDepth reaches the deepest file of the engine copy: engine\<version>\mcp\<folder>\<file>.
	installTreeDepth = 6
)

// adminOwners are the owners a folder of the elevated phase may have: what Administrators and SYSTEM create.
var adminOwners = map[string]bool{sidAdministrators: true, sidSystem: true}

type systemEnv struct{}

// NewSystemEnv is the real machine.
func NewSystemEnv() Env { return systemEnv{} }

// CheckElevated: this process's token is elevated and holds the Administrators group enabled (a SYSTEM service's token
// does too). A standard user's start with UAC switched off, or --elevated typed by hand, stops here and creates nothing.
func (systemEnv) CheckElevated() error {
	return checkElevated(windows.GetCurrentProcessToken().IsElevated(), func() (bool, error) {
		admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			return false, err
		}
		return windows.Token(0).IsMember(admins) // 0: this thread's token, as CheckTokenMembership reads it
	})
}

func checkElevated(elevated bool, isAdmin func() (bool, error)) error {
	if !elevated {
		return errors.New("this process is not elevated: the elevated phase starts only through the administrator prompt, nothing was created")
	}
	ok, err := isAdmin()
	if err != nil {
		return fmt.Errorf("membership of the Administrators: %w", err)
	}
	if !ok {
		return errors.New("this process does not act as an administrator: nothing was created")
	}
	return nil
}

// Console reads the user of the session this process runs in (WTSQuerySessionInformation works for an administrator; the
// session's token would need SeTcbPrivilege), turns it into a SID, and reads the profile folders from ProfileList.
func (systemEnv) Console() (Context, error) {
	// Her session is the one this process runs in: UAC starts the elevated process in the session where the prompt
	// was approved, also when an administrator typed the password for her, and also over Remote Desktop, where the
	// console session is someone else's or nobody's (review of #13, r1 finding 5).
	s, err := ownSession()
	if err != nil {
		return Context{}, err
	}
	user, err := wtsQuery(s, wtsUserName)
	if err != nil {
		return Context{}, fmt.Errorf("the session's user: %w", err)
	}
	if user == "" {
		return Context{}, errors.New("nobody is signed in in this program's session")
	}
	domain, err := wtsQuery(s, wtsDomainName)
	if err != nil {
		return Context{}, fmt.Errorf("the session's domain: %w", err)
	}
	sid, _, _, err := windows.LookupSID("", domain+`\`+user)
	if err != nil {
		return Context{}, fmt.Errorf("the SID of %s\\%s: %w", domain, user, err)
	}
	c := Context{UserSID: sid.String()}
	if c.ProfileDir, err = profileOf(c.UserSID); err != nil {
		return Context{}, err
	}
	if c.Profiles, c.UsersRoot, err = profiles(); err != nil {
		return Context{}, err
	}
	return c, nil
}

func wtsQuery(session uint32, class uint32) (string, error) {
	var buf *uint16
	var n uint32
	r, _, e := procWTSQuerySessionInformationW.Call(0, uintptr(session), uintptr(class), uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return "", e
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	return windows.UTF16PtrToString(buf), nil
}

func profileOf(sid string) (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, profileListKey+`\`+sid, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("no profile for %s: %w", sid, err)
	}
	defer k.Close()
	v, _, err := k.GetStringValue("ProfileImagePath")
	if err != nil {
		return "", err
	}
	if v, err = registry.ExpandString(v); err != nil {
		return "", err
	}
	return cleanWinPath(v)
}

func profiles() (all []string, root string, err error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, profileListKey, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, "", err
	}
	defer k.Close()
	r, _, err := k.GetStringValue("ProfilesDirectory")
	if err != nil {
		return nil, "", err
	}
	if r, err = registry.ExpandString(r); err != nil {
		return nil, "", err
	}
	if root, err = cleanWinPath(r); err != nil {
		return nil, "", err
	}
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil, "", err
	}
	for _, n := range names {
		if !sidPattern.MatchString(n) {
			continue
		}
		if p, err := profileOf(n); err == nil {
			all = append(all, p)
		}
	}
	return all, root, nil
}

func (systemEnv) InstallDir() (string, error) {
	pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return installDirAt(pf, installSDDL, adminOwners)
}

// installDirAt prepares <parent>\Jules Solutions as DataDir prepares its folder: created with sddl, or accepted only
// as a plain folder of one of owners and then given sddl, so a folder an earlier installer or tool left with a broader
// DACL does not keep it; then nothing planted anywhere below it (a link, a file with a second name, another owner).
func installDirAt(parent, sddl string, owners map[string]bool) (string, error) {
	dir := filepath.Join(parent, "Jules Solutions")
	if err := secureDir(dir, sddl, owners); err != nil {
		return "", err
	}
	if err := checkTree(dir, owners, installTreeDepth); err != nil {
		return "", err
	}
	return dir, nil
}

// DefaultDataDir is %ProgramData%\Jules Solutions, where the user phase reads a run's result.
func DefaultDataDir() (string, error) {
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(pd, DataFolderName), nil
}

func (systemEnv) DataDir(userSID string) (string, error) {
	if !sidPattern.MatchString(userSID) {
		return "", fmt.Errorf("%q is not an account SID", userSID)
	}
	dir, err := DefaultDataDir()
	if err != nil {
		return "", err
	}
	// The root: Administrators and SYSTEM, and she may open it (not inherited: gate\ sets its own, admin only).
	// engine\ (the machine state record, step 00's machine record) and runs\ (the results): she reads them.
	root := fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;%s;;;%s)", readExecute, userSID)
	sub := fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;%s;;;%s)", readExecute, userSID)
	if err := secureDir(dir, root, adminOwners); err != nil {
		return "", err
	}
	for _, s := range []string{"engine", "runs"} {
		if err := secureDir(filepath.Join(dir, s), sub, adminOwners); err != nil {
			return "", err
		}
	}
	if err := checkTree(dir, adminOwners, 2); err != nil {
		return "", err
	}
	return dir, nil
}

// SecureDir makes p a folder with the protected DACL sddl, refusing a reparse point at p and an owner other than the
// Administrators or SYSTEM (the support gate's gate\ folder uses it too).
func SecureDir(p, sddl string) error { return secureDir(p, sddl, adminOwners) }

// CheckTree refuses anything planted below dir (a reparse point, a hard-linked file, another owner), depth levels deep.
func CheckTree(dir string, depth int) error { return checkTree(dir, adminOwners, depth) }

// CheckDir refuses p as SecureDir and CheckTree would, and changes nothing. A folder that is not there passes.
func CheckDir(p string, depth int) error {
	exists, isDir, isReparse, err := statNoFollow(p)
	switch {
	case err != nil:
		return err
	case !exists:
		return nil
	case isReparse:
		return fmt.Errorf("%s is a link, not a folder", p)
	case !isDir:
		return fmt.Errorf("%s is a file, not a folder", p)
	}
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !adminOwners[owner.String()] {
		return fmt.Errorf("%s belongs to %s, not to the Administrators or SYSTEM", p, owner.String())
	}
	return checkTree(p, adminOwners, depth)
}

// secureDir makes p a folder with the protected DACL of sddl: created with it, or, if it exists, accepted only as a
// plain folder (no reparse point) owned by one of owners, then given that DACL.
func secureDir(p, sddl string, owners map[string]bool) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	exists, isDir, isReparse, err := statNoFollow(p)
	if err != nil {
		return err
	}
	if !exists {
		sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
		sa.Length = uint32(unsafe.Sizeof(*sa))
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		if err := windows.CreateDirectory(name, sa); err != nil {
			return fmt.Errorf("create %s: %w", p, err)
		}
	} else if isReparse {
		return fmt.Errorf("%s is a link, not a folder: someone prepared it; nothing is written there", p)
	} else if !isDir {
		return fmt.Errorf("%s is a file, not a folder", p)
	}
	osd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := osd.Owner()
	if err != nil {
		return err
	}
	if !owners[owner.String()] {
		return fmt.Errorf("%s belongs to %s, not to the Administrators or SYSTEM: nothing is written there", p, owner.String())
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// checkTree refuses anything planted below dir before its DACL was protected: a link, a file with a second hard
// link, or an entry another owner holds. depth bounds the walk (the data folder and its runs folder).
func checkTree(dir string, owners map[string]bool, depth int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		h, err := windows.CreateFile(name, windows.READ_CONTROL|fileReadAttributes,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		var info windows.ByHandleFileInformation
		err = windows.GetFileInformationByHandle(h, &info)
		var owner string
		if err == nil {
			var sd *windows.SECURITY_DESCRIPTOR
			if sd, err = windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION); err == nil {
				var o *windows.SID
				if o, _, err = sd.Owner(); err == nil {
					owner = o.String()
				}
			}
		}
		windows.CloseHandle(h)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
		switch {
		case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
			return fmt.Errorf("%s is a link: someone prepared it; nothing is written there", p)
		case !isDir && info.NumberOfLinks > 1:
			return fmt.Errorf("%s has a second name (a hard link): nothing is written there", p)
		case !owners[owner]:
			return fmt.Errorf("%s belongs to %s, not to the Administrators or SYSTEM", p, owner)
		}
		if isDir && depth > 1 {
			if err := checkTree(p, owners, depth-1); err != nil {
				return err
			}
		}
	}
	return nil
}

func statNoFollow(p string) (exists, isDir, isReparse bool, err error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false, false, false, err
	}
	a, err := windows.GetFileAttributes(name)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, false, false, nil
		}
		return false, false, false, err
	}
	return true, a&windows.FILE_ATTRIBUTE_DIRECTORY != 0, a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// openPlan opens the plan file itself (review of #13, finding 12; contracts section 1: no machine-scope path read
// through a reparse point). A link at its path is not followed, and the file must be reached by its own path: a link
// in a folder above it (a junction in her profile pointing at a folder only administrators read) is refused as well,
// as are a folder and a file with a second name. The file is held with FILE_SHARE_READ, so it cannot move while the
// name is compared.
func openPlan(p string) (*os.File, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), abs)
	why, err := planRefusal(h, abs)
	if err == nil && why != "" {
		err = fmt.Errorf("%s %s: nothing is read", abs, why)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func planRefusal(h windows.Handle, abs string) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	switch {
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return "is a link, not the plan", nil
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		return "is a folder, not the plan", nil
	case info.NumberOfLinks > 1:
		return "has a second name (a hard link)", nil
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // a drive letter, the long names
	if err != nil {
		return "", err
	}
	got := windows.UTF16ToString(buf[:n])
	if rest, ok := strings.CutPrefix(got, `\\?\UNC\`); ok {
		got = `\\` + rest
	} else {
		got = strings.TrimPrefix(got, `\\?\`)
	}
	want, err := longPath(abs) // the path as given, short (8.3) names spelt out; a link in it is not resolved
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(want)) {
		return "is reached through a link", nil
	}
	return "", nil
}

func longPath(p string) (string, error) {
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// HoldSelf holds the file this process runs from (openImage: proven by file identity to be the image UAC started,
// never whatever sits at its path now).
func (systemEnv) HoldSelf() (Self, error) {
	f, err := openImage(imageName, imageBase)
	if err != nil {
		return nil, err
	}
	return &heldImage{f: f}, nil
}

// heldImage is the program's own file, open without write or delete sharing until Close.
type heldImage struct{ f *os.File }

func (h *heldImage) Close() error {
	if h.f == nil {
		return nil
	}
	err := h.f.Close()
	h.f = nil
	return err
}

// CopyTo puts the held file at dst: kept when dst already has the same bytes (also when the program runs from dst),
// else the old one moved aside (a running gate service holds it open) and the new one written next to it, read back
// and checked against the sha256 of the held file, then renamed into place and checked once more.
func (h *heldImage) CopyTo(dst string) error {
	if h.f == nil {
		return errors.New("the program's own file is no longer held")
	}
	if _, err := h.f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("the program's own file: %w", err)
	}
	b, err := io.ReadAll(h.f)
	if err != nil {
		return fmt.Errorf("the program's own file: %w", err)
	}
	want := sha256.Sum256(b)
	if cur, err := os.ReadFile(dst); err == nil && sha256.Sum256(cur) == want {
		return nil
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	got, err := os.ReadFile(tmp)
	if err != nil || sha256.Sum256(got) != want {
		os.Remove(tmp)
		return fmt.Errorf("%s does not read back as written", tmp)
	}
	if _, err := os.Stat(dst); err == nil {
		old := dst + ".old"
		os.Remove(old)
		if err := os.Rename(dst, old); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	if got, err := os.ReadFile(dst); err != nil || sha256.Sum256(got) != want {
		return fmt.Errorf("%s does not read back as the program's own file", dst)
	}
	return nil
}

func (systemEnv) PowerShell() (string, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	p := filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(p); err != nil {
		return "", err
	}
	return p, nil
}

// StepEnv builds a machine-scope step's environment (review of #10, finding 6): the system folders from the known
// folders, not from variables her environment can set; a PATH of Windows' own folders and the program's admin-only
// folder (%ProgramFiles%\Jules Solutions); Windows' own module folders;
// TEMP in the protected engine folder; JULES_ENGINE_MACHINE, so the engine keeps the user PATH out and takes winget only
// from its administrator-only folder. No other JULES_* variable reaches the step.
func (systemEnv) StepEnv(dataDir, installDir string) ([]string, error) {
	f, err := winenv.KnownFolders()
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(dataDir, "engine", "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil { // inherits the engine folder's protected DACL
		return nil, err
	}
	return buildStepEnv(os.Environ(), f, tmp, installDir), nil
}

// buildStepEnv is StepEnv's assembly, apart from the system calls, so a test can read it.
func buildStepEnv(environ []string, f winenv.Folders, tmp, installDir string) []string {
	return append(f.Build(environ, tmp, installDir), "JULES_ENGINE_MACHINE=1")
}

// Exec runs a step hidden with exactly env (StepEnv), in System32: nothing of the calling process's environment reaches it,
// and it does not stand in the folder of the download.
func (systemEnv) Exec(ctx context.Context, exe string, args, env []string) ([]byte, int, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, -1, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env, cmd.Dir = env, sys
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.Bytes(), ee.ExitCode(), nil // a step's exit 1 is its result, not an error of ours
	}
	if err != nil {
		return out.Bytes(), -1, err
	}
	return out.Bytes(), 0, nil
}

// ---------------------------------------------------------------- the vault alias on the real file system

type winAliasFS struct{}

func systemAliasFS() AliasFS { return winAliasFS{} }

func (winAliasFS) Stat(p string) (bool, bool, bool, error) { return statNoFollow(p) }

func (winAliasFS) JunctionTarget(p string) (string, error) {
	t, err := os.Readlink(p)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(t, `\??\`), nil
}

// Mkdir makes a folder that belongs to the Administrators, whoever of them is asked, and takes its rights from the
// folder it is in.
func (winAliasFS) Mkdir(p string) error {
	sd, err := windows.SecurityDescriptorFromString("O:BA")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	if err := windows.CreateDirectory(name, sa); err != nil {
		return fmt.Errorf("create %s: %w", p, err)
	}
	return nil
}

func (winAliasFS) RemoveDir(p string) error {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	return windows.RemoveDirectory(name) // on a junction: the junction, never what it points to
}

func (winAliasFS) Hold(p string) (func(), error) {
	h, err := openFolder(p)
	if err != nil {
		return nil, err
	}
	if err := adminsAlone(h, p); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

// openFolder opens the folder to read it, and shares it with nobody who wants to move or delete it. Windows asks that
// only of those who opened it to read or write: a look at its attributes alone would hold nothing.
func openFolder(p string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", p, err)
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	if a := info.FileAttributes; err == nil && (a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0) {
		err = fmt.Errorf("%s is not a plain folder", p)
	}
	if err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

// folderOwners own the folders above the link, and nobody else may change them: Windows' own accounts and those with
// administrator's rights.
var folderOwners = map[string]bool{sidAdministrators: true, sidSystem: true, sidTrustedInstaller: true}

// toChange are the rights to change a folder: what is in it, what it is, where it is, and who has which right.
const toChange = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES |
	fileDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL

// adminsAlone refuses the open folder unless administrators alone may change it. An entry that counts only for what is
// made in the folder is read like any other: the step makes folders there.
func adminsAlone(h windows.Handle, p string) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if !folderOwners[owner.String()] {
		return fmt.Errorf("%s belongs to %s, not to the Administrators or SYSTEM: nothing is written there", p, owner)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if dacl == nil {
		return fmt.Errorf("%s can be changed by everybody: nothing is written there", p)
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return fmt.Errorf("%s has an entry of type %d among its rights: nothing is written there", p, ace.Header.AceType)
		}
		if who := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String(); ace.Mask&toChange != 0 && !folderOwners[who] {
			return fmt.Errorf("%s can be changed by %s, not by administrators alone: nothing is written there", p, who)
		}
	}
	return nil
}

// MakeJunction creates the folder link and makes it a mount point (a directory junction) to target, natively: no
// shell parses the paths.
func (fs winAliasFS) MakeJunction(link, target string) error {
	if err := fs.Mkdir(link); err != nil {
		return err
	}
	if err := pointTo(link, target, 0); err != nil {
		os.Remove(link)
		return fmt.Errorf("junction %s: %w", link, err)
	}
	return nil
}

// pointTo makes the empty folder p a junction to target; share is what others may do with p meanwhile.
func pointTo(p, target string, share uint32) error {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	buf := mountPointBuffer(`\??\`+target, target)
	var n uint32
	return windows.DeviceIoControl(h, fsctlSetReparsePoint, &buf[0], uint32(len(buf)), nil, 0, &n, nil)
}

// mountPointBuffer is a REPARSE_DATA_BUFFER for IO_REPARSE_TAG_MOUNT_POINT: the substitute name, then the print
// name, each followed by a NUL.
func mountPointBuffer(sub, print string) []byte {
	s := utf16.Encode([]rune(sub))
	p := utf16.Encode([]rune(print))
	pathBytes := (len(s) + 1 + len(p) + 1) * 2
	buf := make([]byte, 8+8+pathBytes)
	binary.LittleEndian.PutUint32(buf[0:], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:], uint16(8+pathBytes))
	binary.LittleEndian.PutUint16(buf[8:], 0)                     // SubstituteNameOffset
	binary.LittleEndian.PutUint16(buf[10:], uint16(len(s)*2))     // SubstituteNameLength
	binary.LittleEndian.PutUint16(buf[12:], uint16((len(s)+1)*2)) // PrintNameOffset
	binary.LittleEndian.PutUint16(buf[14:], uint16(len(p)*2))     // PrintNameLength
	off := 16
	for _, c := range s {
		binary.LittleEndian.PutUint16(buf[off:], c)
		off += 2
	}
	off += 2
	for _, c := range p {
		binary.LittleEndian.PutUint16(buf[off:], c)
		off += 2
	}
	return buf
}

// ---------------------------------------------------------------- the relaunch, from the user phase

type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

// Relaunch starts this program with runas and --elevated <plan>, the one administrator prompt, and waits for it. It
// returns the elevated phase's exit code, or ErrCancelled when she or the administrator said no. While another elevated
// run is at work it returns ErrRunning, without a prompt where it can tell before.
func Relaunch(ctx context.Context, planPath string) (int, error) {
	if Working() {
		return -1, ErrRunning
	}
	exe, err := os.Executable()
	if err != nil {
		return -1, err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return -1, err
	}
	params, err := windows.UTF16PtrFromString("--elevated " + syscall.EscapeArg(planPath))
	if err != nil {
		return -1, err
	}
	sys, err := windows.GetSystemDirectory() // the elevated phase does not stand in the folder of the download
	if err != nil {
		return -1, err
	}
	dir, err := windows.UTF16PtrFromString(sys)
	if err != nil {
		return -1, err
	}
	// No zone check: the download carries the mark of the web, and the Attachment Manager's warning would be a second
	// prompt before UAC's. The mark itself stays on the file (page 1 reads it).
	sei := shellExecuteInfo{fMask: seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskNoZoneChecks, lpVerb: verb, lpFile: file, lpParameters: params, lpDirectory: dir}
	sei.cbSize = uint32(unsafe.Sizeof(sei))
	if r, _, e := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei))); r == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) {
			return -1, ErrCancelled
		}
		return -1, e
	}
	if sei.hProcess == 0 {
		return -1, errors.New("the elevated program started without a process handle")
	}
	defer windows.CloseHandle(sei.hProcess)
	for {
		ev, err := windows.WaitForSingleObject(sei.hProcess, 500)
		if err != nil {
			return -1, err
		}
		if ev != waitTimeout {
			break
		}
		if ctx.Err() != nil {
			return -1, ctx.Err() // the elevated phase finishes on its own; the user phase stops waiting
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(sei.hProcess, &code); err != nil {
		return -1, err
	}
	return int(code), exitError(int(code))
}

// ownSession is the Remote Desktop Services session this process runs in; session 0 (services) has nobody signed in.
func ownSession() (uint32, error) {
	var s uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &s); err != nil {
		return 0, fmt.Errorf("this program's session: %w", err)
	}
	if s == 0 {
		return 0, errors.New("this program runs in session 0, where nobody is signed in")
	}
	return s, nil
}
