//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The program's own file, held so that what lands in %ProgramFiles%\Jules Solutions is the program UAC started, not
// whatever file sits at its path by then (review of #13, finding 2; r2, finding 1).
//
// Why not a path: os.Executable (GetModuleFileName) keeps the path the program was started from. Windows lets a running
// program's file be renamed, and the folders above it too, so a program running as her can move the download, or its
// folder, aside and put its own file at that path; reading the path again copies that file.
//
// Why not a name either: GetMappedFileName on the module's base names the file the image is mapped from, and it
// follows a rename of that file, but not a rename of a folder above it (r2's probe B: the folder moved aside, a file
// of the program's name planted in a new folder of the old name, and the old name still reported).
//
// What proves it instead is the file's identity: the name only finds a candidate. The candidate is opened with
// FILE_SHARE_READ only, so while the handle is open nobody can write it, rename it, delete it or rename a folder above
// it (TestAFileHeldWithoutDeleteSharingKeepsItsPath). The held file is then mapped as data, and the memory manager is
// asked whether that view and the program's image are views of the same file (NtAreMappedFilesTheSame: it compares
// the file streams' section object pointers, which a name, a rename, a copy of the same bytes or a planted file
// cannot share). Only then is the handle the image's file; the image's bytes cannot change while it is mapped
// (Windows refuses to open a mapped image for writing). Anything else refuses: nothing is copied.
//
// NtAreMappedFilesTheSame is exported by ntdll and not in the SDK's documentation; what this code relies on is
// measured by TestImageIdentity (the image's own file passes; a copy of its bytes and another file are refused) and
// TestHoldSelfRefusesAFilePlantedAfterTheFolderMoved (r2's probe B).

var (
	modpsapi                    = windows.NewLazySystemDLL("psapi.dll")
	procGetMappedFileNameW      = modpsapi.NewProc("GetMappedFileNameW")
	modntdll                    = windows.NewLazySystemDLL("ntdll.dll")
	procNtAreMappedFilesTheSame = modntdll.NewProc("NtAreMappedFilesTheSame")
)

const (
	volumeNameNT   = 0x2 // GetFinalPathNameByHandle: \Device\HarddiskVolumeN\..., the form GetMappedFileName returns
	fileNameOpened = 0x8 // the name as the file system tracks the open, not normalized (GetMappedFileName's form)
)

// imageBase is the address this process's image is mapped at.
func imageBase() (uintptr, error) {
	var base windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &base); err != nil {
		return 0, fmt.Errorf("the program's own module: %w", err)
	}
	return uintptr(base), nil
}

// imageName is the NT path the file system reports for the file this process's image is mapped from: a candidate to
// open, never a proof (it does not follow a folder renamed above the file).
func imageName() (string, error) {
	base, err := imageBase()
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	r, _, e := procGetMappedFileNameW.Call(uintptr(windows.CurrentProcess()), base, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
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

// holdFile opens the plain file at the NT path nt so that, while it is open, nobody can write, rename or delete it, nor
// rename a folder above it. The caller closes it.
func holdFile(nt string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(`\\?\GLOBALROOT` + nt)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if err != nil {
		return nil, fmt.Errorf("%s, opened so nobody can change it: %w", nt, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%s is not a plain file: nothing is copied", nt)
	}
	return os.NewFile(uintptr(h), nt), nil
}

// sameFileAsImage is nil only when the file f holds is the file the image at base is mapped from, by the memory
// manager's identity of the file, whatever either is named now.
func sameFileAsImage(f *os.File, base uintptr) error {
	if err := procNtAreMappedFilesTheSame.Find(); err != nil {
		return fmt.Errorf("this Windows cannot compare the program's file with its image: %w", err)
	}
	m, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		return fmt.Errorf("%s, mapped to compare it with the running image: %w", f.Name(), err)
	}
	defer windows.CloseHandle(m)
	view, err := windows.MapViewOfFile(m, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		return fmt.Errorf("%s, mapped to compare it with the running image: %w", f.Name(), err)
	}
	defer windows.UnmapViewOfFile(view)
	if st, _, _ := procNtAreMappedFilesTheSame.Call(base, view); st != 0 {
		return fmt.Errorf("%s is not the file the running program was started from (%v): nothing is copied", f.Name(), windows.NTStatus(uint32(st)))
	}
	return nil
}

// openImage holds the file this process runs from: the candidate name reports, opened so it cannot change or move,
// returned only when it is the file the image at base is mapped from. The caller closes it.
func openImage(name func() (string, error), base func() (uintptr, error)) (*os.File, error) {
	b, err := base()
	if err != nil {
		return nil, err
	}
	n, err := name()
	if err != nil {
		return nil, err
	}
	f, err := holdFile(n)
	if err != nil {
		return nil, fmt.Errorf("the program's own file: %w", err)
	}
	if err := sameFileAsImage(f, b); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
