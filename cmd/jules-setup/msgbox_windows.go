//go:build windows

package main

import (
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// messageBox shows a native message box with an OK button and waits for it.
func messageBox(title, text string) error {
	t, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	c, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	withCommonControls(func() {
		_, err = windows.MessageBox(0, t, c, windows.MB_OK|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	})
	return err
}

// actCtx is Windows' ACTCTXW.
type actCtx struct {
	size, flags       uint32
	source            *uint16
	arch, lang        uint16
	assemblyDirectory *uint16
	resource          uintptr
	application       *uint16
	module            windows.Handle
}

// withCommonControls runs f with Common Controls 6, the look Windows' own message boxes have; without it they look as in
// Windows 2000. The program's manifest does not ask for it (internal/dllpath). This asks with a manifest of Windows' own,
// the one shell32.dll has for its windows, out of System32. Where Windows gives none, f runs all the same.
func withCommonControls(f func()) {
	const (
		assemblyDirectoryValid = 0x4
		resourceNameValid      = 0x8
		shellManifest          = 124
	)
	runtime.LockOSThread() // Windows keeps the look per thread
	defer runtime.UnlockOSThread()
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	if sys, err := windows.GetSystemDirectory(); err == nil {
		source, _ := windows.UTF16PtrFromString(filepath.Join(sys, "shell32.dll"))
		dir, _ := windows.UTF16PtrFromString(sys)
		c := actCtx{flags: assemblyDirectoryValid | resourceNameValid, source: source, assemblyDirectory: dir, resource: shellManifest}
		c.size = uint32(unsafe.Sizeof(c))
		h, _, _ := kernel32.NewProc("CreateActCtxW").Call(uintptr(unsafe.Pointer(&c)))
		if windows.Handle(h) != windows.InvalidHandle {
			defer kernel32.NewProc("ReleaseActCtx").Call(h)
			var cookie uintptr
			if ok, _, _ := kernel32.NewProc("ActivateActCtx").Call(h, uintptr(unsafe.Pointer(&cookie))); ok != 0 {
				defer kernel32.NewProc("DeactivateActCtx").Call(0, cookie)
			}
		}
	}
	f()
}
