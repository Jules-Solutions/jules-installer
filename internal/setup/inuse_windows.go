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
	var roots []string
	for _, d := range paths {
		// The process list has long names; a folder may be given with a short one (C:\Users\JULIAN~1).
		if p, err := filepath.EvalSymlinks(d); err == nil {
			d = p
		}
		roots = append(roots, strings.ToLower(filepath.Clean(d)))
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var found []string
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		image := strings.ToLower(imagePath(e.ProcessID))
		for _, r := range roots {
			if image != "" && (image == r || strings.HasPrefix(image, r+string(os.PathSeparator))) {
				found = append(found, windows.UTF16ToString(e.ExeFile[:]))
				break
			}
		}
	}
	return found
}

// imagePath is the file a process runs from, "" when this user may not ask.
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
