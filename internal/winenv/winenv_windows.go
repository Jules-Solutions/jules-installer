package winenv

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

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
// PSModulePath has Windows' own module folders alone, System32 first. That order matters: given the machine's own value,
// Windows PowerShell puts the account's module folder before it.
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
		"PSModulePath="+filepath.Join(f.System, "WindowsPowerShell", "v1.0", "Modules")+";"+filepath.Join(f.ProgramFiles, "WindowsPowerShell", "Modules"),
		"TEMP="+tmp, "TMP="+tmp)
}

// Command is the program exe, named by its full path and started in System32. It inherits no variable of this process:
// its environment is Build's alone. TEMP is the machine's own, the one Windows' services use.
func Command(ctx context.Context, exe string, args ...string) (*exec.Cmd, error) {
	if !filepath.IsAbs(exe) {
		return nil, fmt.Errorf("%q is not the full path of a program", exe)
	}
	f, err := KnownFolders()
	if err != nil {
		return nil, fmt.Errorf("Windows' own folders: %w", err)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = f.Build(nil, filepath.Join(filepath.Dir(f.System), "Temp"))
	cmd.Dir = f.System
	return cmd, nil
}
