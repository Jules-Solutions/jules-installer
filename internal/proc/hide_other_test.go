//go:build !windows

package proc

import (
	"os/exec"
	"testing"
)

func checkHidden(*testing.T, *exec.Cmd) {}
