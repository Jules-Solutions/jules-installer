//go:build !windows

package proc

import "errors"

// systemOpen: the window, the only caller, is built for Windows alone.
func systemOpen(string) error {
	return errors.New("proc: opening the browser is built for Windows only")
}
