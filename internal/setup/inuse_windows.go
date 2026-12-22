//go:build windows

package setup

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// programsRunningIn names the programs that run from one of paths, or from a file below it. Processes this user may not look at (other
// accounts' and the system's) are left out: they do not run this user's jules-local.
func programsRunningIn(paths ...string) []string {
	// Both sides may hold a short name (C:\Users\RUNNER~1): the folder as it was given, and a process as it was started.
	seen := map[string]string{}
	long := func(path string) string {
		if _, ok := seen[path]; !ok {
			p, err := filepath.EvalSymlinks(path)
			if err != nil {
				p = filepath.Clean(path)
			}
			seen[path] = strings.ToLower(p)
		}
		return seen[path]
	}
	var roots []string
	for _, d := range paths {
		roots = append(roots, long(d))
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var found []string
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		image := imagePath(e.ProcessID)
		if image == "" {
			continue
		}
		image = long(image)
		for _, r := range roots {
			if image == r || strings.HasPrefix(image, r+string(os.PathSeparator)) {
				found = append(found, windows.UTF16ToString(e.ExeFile[:]))
				break
			}
		}
	}
	return found
}

// imagePath is the file a process runs from, spelled as it was started, or "" when this user may not ask.
func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}
