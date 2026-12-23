//go:build windows

package console

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole         = kernel32.NewProc("AttachConsole")
	procAllocConsole          = kernel32.NewProc("AllocConsole")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
)

// attachParentProcess is ATTACH_PARENT_PROCESS, (DWORD)-1.
const attachParentProcess = ^uintptr(0)

type winSystem struct{}

func osSystem() system { return winSystem{} }

// processes is how many processes share the program's console: 0 when it
// has none. A console without a window (CREATE_NO_WINDOW) counts as one.
func processes() int {
	var ids [4]uint32 // too small for a busy console: the call then returns the count it needs
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	return int(n)
}

func (winSystem) HasConsole() bool { return processes() > 0 }

func (winSystem) Alone() bool { return processes() == 1 }

func (winSystem) Free() bool {
	ok, _, _ := procFreeConsole.Call()
	return ok != 0
}

func (winSystem) AttachParent() bool {
	ok, _, _ := procAttachConsole.Call(attachParentProcess)
	return ok != 0
}

func (winSystem) Alloc() bool {
	ok, _, _ := procAllocConsole.Call()
	return ok != 0
}

// std is the standard handle id and the os variable of a stream.
func std(s Stream) (uint32, **os.File, string) {
	switch s {
	case Stdin:
		return windows.STD_INPUT_HANDLE, &os.Stdin, "CONIN$"
	case Stdout:
		return windows.STD_OUTPUT_HANDLE, &os.Stdout, "CONOUT$"
	}
	return windows.STD_ERROR_HANDLE, &os.Stderr, "CONOUT$"
}

// Usable checks the handle the os.File holds, which Go took from the
// process's start: attaching to a console sets the standard handles that
// were empty, but not the os.File made from them before.
func (winSystem) Usable(s Stream) bool {
	_, f, _ := std(s)
	if *f == nil {
		return false
	}
	h := windows.Handle((*f).Fd())
	if h == 0 || h == windows.InvalidHandle {
		return false
	}
	t, err := windows.GetFileType(h)
	return err == nil && t != windows.FILE_TYPE_UNKNOWN
}

func (winSystem) Reopen(s Stream) error {
	id, f, name := std(s)
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	if err := windows.SetStdHandle(id, h); err != nil {
		windows.CloseHandle(h)
		return err
	}
	*f = os.NewFile(uintptr(h), name)
	return nil
}
