//go:build windows

package winclip

import (
	"fmt"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

var (
	user32             = windows.NewLazySystemDLL("user32.dll")
	procOpenClipboard  = user32.NewProc("OpenClipboard")
	procEmptyClipboard = user32.NewProc("EmptyClipboard")
	procCloseClipboard = user32.NewProc("CloseClipboard")
)

// openWait bounds how long Empty waits for another program to close the
// clipboard.
const openWait = time.Second

// Empty empties the clipboard and places nothing on it.
func Empty() error {
	runtime.LockOSThread() // open and close on one thread
	defer runtime.UnlockOSThread()
	var err error
	for deadline := time.Now().Add(openWait); ; {
		r, _, e := procOpenClipboard.Call(0)
		if r != 0 {
			break
		}
		err = e
		if time.Now().After(deadline) {
			return fmt.Errorf("winclip: the clipboard stayed open in another program: %w", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	r, _, e := procEmptyClipboard.Call()
	procCloseClipboard.Call()
	if r == 0 {
		return fmt.Errorf("winclip: EmptyClipboard: %w", e)
	}
	return nil
}
