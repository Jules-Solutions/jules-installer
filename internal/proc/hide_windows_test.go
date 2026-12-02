//go:build windows

package proc

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func checkHidden(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	a := cmd.SysProcAttr
	if a == nil || !a.HideWindow || a.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Errorf("SysProcAttr = %+v, want HideWindow and CREATE_NO_WINDOW", a)
	}
}
