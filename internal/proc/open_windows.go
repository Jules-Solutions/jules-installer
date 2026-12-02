//go:build windows

package proc

import "golang.org/x/sys/windows"

// systemOpen hands the address to Windows' shell, which opens her default
// browser: no child process of ours, no command line to parse.
func systemOpen(u string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(u)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}
