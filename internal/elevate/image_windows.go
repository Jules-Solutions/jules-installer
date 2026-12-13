//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The program's own file, read so that what lands in %ProgramFiles%\Jules Solutions is the program UAC started, not
// whatever file sits at its path by then (review of #13, finding 2).
//
// Why not a path: os.Executable (GetModuleFileName) keeps the path the program was started from. Windows lets a running
// program's file be renamed, so a program running as her can move the download aside and put its own file at that path;
// reading the path again copies that file. Checking the path first and opening it after is the same race.
//
// What is read instead: the file the process image is mapped from, under the name the file system gives it now
// (GetMappedFileName on the module's base, which follows a rename). It is opened with FILE_SHARE_READ only, so while
// the handle is open nobody can write it, rename it, delete it or rename a folder above it (NTFS refuses to rename a
// folder that holds a file opened without FILE_SHARE_DELETE; TestAFileHeldWithoutDeleteSharingKeepsItsPath measures
// it). After the open, the file the handle holds must still have that name (GetFinalPathNameByHandle), and the image
// must still be mapped from that name. A name names one file at a time, and the held file can no longer move, so the
// held file is the image. The image's own bytes cannot change while it is mapped (Windows refuses to open a mapped
// image for writing). Anything else refuses: nothing is copied.

var (
	modpsapi               = windows.NewLazySystemDLL("psapi.dll")
	procGetMappedFileNameW = modpsapi.NewProc("GetMappedFileNameW")
)

const (
	volumeNameNT   = 0x2 // GetFinalPathNameByHandle: \Device\HarddiskVolumeN\..., the form GetMappedFileName returns
	fileNameOpened = 0x8 // the name as the file system tracks the open, not normalized (GetMappedFileName's form)
)

// imageName is the NT path of the file this process was loaded from, as the file system names it now.
func imageName() (string, error) {
	var base windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &base); err != nil {
		return "", fmt.Errorf("the program's own module: %w", err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	r, _, e := procGetMappedFileNameW.Call(uintptr(windows.CurrentProcess()), uintptr(base), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return "", fmt.Errorf("the name of the program's own file: %w", e)
	}
	if int(r) >= len(buf) {
		return "", errors.New("the name of the program's own file is too long")
	}
	return windows.UTF16ToString(buf[:r]), nil
}

// ntName is the NT path of the file h holds, as the file system tracks it.
func ntName(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameNT|fileNameOpened)
	if err != nil {
		return "", err
	}
	if int(n) >= len(buf) {
		return "", errors.New("the file's name is too long")
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// openImage opens the file name reports (imageName: the image this process runs from) so it cannot change or move,
// and returns it only when the held file is the one name still reports. The caller closes it.
func openImage(name func() (string, error)) (*os.File, error) {
	before, err := name()
	if err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(`\\?\GLOBALROOT` + before)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if err != nil {
		return nil, fmt.Errorf("the program's own file %s, opened so nobody can change it: %w", before, err)
	}
	f := os.NewFile(uintptr(h), before)
	held := false
	defer func() {
		if !held {
			f.Close()
		}
	}()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return nil, fmt.Errorf("%s is not a plain file: nothing is copied", before)
	}
	opened, err := ntName(h)
	if err != nil {
		return nil, err
	}
	after, err := name()
	if err != nil {
		return nil, err
	}
	if opened != before || after != before {
		return nil, fmt.Errorf("the program's own file moved while it was opened (%s; opened %s; now %s): nothing is copied", before, opened, after)
	}
	held = true
	return f, nil
}
