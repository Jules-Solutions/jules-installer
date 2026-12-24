package winenv

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// AccountVars are the variables Build takes over from environ: facts about the account and the machine, no path a
// program or module is loaded from.
var AccountVars = []string{"USERNAME", "USERDOMAIN", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE", "HOMEPATH",
	"COMPUTERNAME", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER", "OS"}

// Folders are Windows' own folders.
type Folders struct {
	System          string // C:\Windows\System32
	ProgramFiles    string
	ProgramFilesX86 string
	CommonFiles     string // %CommonProgramFiles%
	ProgramData     string
}

// KnownFolders asks Windows for its folders, not a variable.
func KnownFolders() (f Folders, err error) {
	if f.System, err = windows.GetSystemDirectory(); err != nil {
		return Folders{}, err
	}
	for id, to := range map[*windows.KNOWNFOLDERID]*string{
		windows.FOLDERID_ProgramFiles:       &f.ProgramFiles,
		windows.FOLDERID_ProgramFilesX86:    &f.ProgramFilesX86,
		windows.FOLDERID_ProgramFilesCommon: &f.CommonFiles,
		windows.FOLDERID_ProgramData:        &f.ProgramData,
	} {
		if *to, err = windows.KnownFolderPath(id, 0); err != nil {
			return Folders{}, err
		}
	}
	return f, nil
}

// Build is the environment for a program: the account's facts from environ, everything else from f; tmp as TEMP, and
// path after Windows' own folders on PATH.
//
// PSModulePath has Windows' own module folders alone, System32 first. To a value that is the same text as the machine's
// own, Windows PowerShell adds the account's module folder. The backslash at the end keeps it from ever being the same.
//
// NoDefaultCurrentDirectoryInExePath keeps cmd.exe from taking a program out of the current folder for a bare name.
func (f Folders) Build(environ []string, tmp string, path ...string) []string {
	win := filepath.Dir(f.System)
	env := []string{}
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		for _, a := range AccountVars {
			if strings.EqualFold(name, a) {
				env = append(env, kv)
			}
		}
	}
	path = append([]string{f.System, win, filepath.Join(f.System, "Wbem"), filepath.Join(f.System, "WindowsPowerShell", "v1.0"),
		filepath.Join(f.System, "OpenSSH")}, path...)
	return append(env,
		"SystemRoot="+win, "windir="+win, "SystemDrive="+win[:2], "ComSpec="+filepath.Join(f.System, "cmd.exe"),
		"ProgramFiles="+f.ProgramFiles, "ProgramW6432="+f.ProgramFiles, "ProgramFiles(x86)="+f.ProgramFilesX86,
		"CommonProgramFiles="+f.CommonFiles, "ProgramData="+f.ProgramData, "ALLUSERSPROFILE="+f.ProgramData,
		"PATH="+strings.Join(path, ";"), "PATHEXT=.COM;.EXE;.BAT;.CMD",
		"PSModulePath="+filepath.Join(f.System, "WindowsPowerShell", "v1.0", "Modules")+";"+filepath.Join(f.ProgramFiles, "WindowsPowerShell", "Modules")+`\`,
		"TEMP="+tmp, "TMP="+tmp, "NoDefaultCurrentDirectoryInExePath=1")
}

// tempSDDL: a program's temporary folder belongs to the Administrators, and only they and SYSTEM open it.
const tempSDDL = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// Command is the program exe, named by its full path and started in System32. It inherits no variable of this process:
// its environment is Build's alone. TEMP is a fresh folder of the Administrators, made for this one program; done
// removes it and is called when the program has ended. A process without administrator rights cannot make that folder
// and gets an error.
func Command(ctx context.Context, exe string, args ...string) (cmd *exec.Cmd, done func(), err error) {
	if !filepath.IsAbs(exe) {
		return nil, nil, fmt.Errorf("%q is not the full path of a program", exe)
	}
	f, err := KnownFolders()
	if err != nil {
		return nil, nil, fmt.Errorf("Windows' own folders: %w", err)
	}
	tmp, err := adminTemp(filepath.Join(filepath.Dir(f.System), "Temp"))
	if err != nil {
		return nil, nil, fmt.Errorf("a temporary folder of the administrators: %w", err)
	}
	cmd = exec.CommandContext(ctx, exe, args...)
	cmd.Env = f.Build(nil, tmp)
	cmd.Dir = f.System
	return cmd, func() { removeTemp(tmp) }, nil
}

// adminTemp makes a new folder in parent. It has tempSDDL from its first moment, and a name that is taken is an error,
// so it is never a folder that someone else made.
func adminTemp(parent string) (string, error) {
	sd, err := windows.SecurityDescriptorFromString(tempSDDL)
	if err != nil {
		return "", err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	p := filepath.Join(parent, "jules-"+rand.Text())
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		return "", &os.PathError{Op: "mkdir", Path: p, Err: err}
	}
	return p, nil
}

// removeTemp removes a program's temporary folder. A helper of the program can hold a file in it for a moment longer;
// what is still held after that stays, for administrators only, where Windows clears up old files itself.
func removeTemp(p string) {
	for i := 0; os.RemoveAll(p) != nil && i < 10; i++ {
		time.Sleep(200 * time.Millisecond)
	}
}
