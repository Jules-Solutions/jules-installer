//go:build windows

package proc

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// The registry keys Windows builds a new process's PATH from: the machine's
// entries first, then the user's.
const (
	machineEnv = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	userEnv    = `Environment`
)

// CurrentPath is the PATH a process started now would get: the machine and
// user entries as the registry holds them (an installer that ran since this
// process started has updated them there), then this process's own.
func CurrentPath() string {
	var parts []string
	for _, k := range []struct {
		root registry.Key
		sub  string
	}{{registry.LOCAL_MACHINE, machineEnv}, {registry.CURRENT_USER, userEnv}} {
		if v := registryPath(k.root, k.sub); v != "" {
			parts = append(parts, v)
		}
	}
	parts = append(parts, os.Getenv("PATH"))
	return strings.Join(parts, string(os.PathListSeparator))
}

// registryPath reads one Path value, with its %VARIABLES% expanded.
func registryPath(root registry.Key, sub string) string {
	k, err := registry.OpenKey(root, sub, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, typ, err := k.GetStringValue("Path")
	if err != nil {
		return ""
	}
	if typ == registry.EXPAND_SZ {
		if x, err := registry.ExpandString(v); err == nil {
			v = x
		}
	}
	return v
}

// candidates are the file names a program name stands for: op is op.exe.
func candidates(name string) []string {
	if filepath.Ext(name) != "" {
		return []string{name}
	}
	return []string{name + ".exe", name + ".com"}
}

func runnable(fi fs.FileInfo) bool { return fi.Mode().IsRegular() }
