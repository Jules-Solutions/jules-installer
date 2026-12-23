//go:build !windows

package gate

import (
	"errors"
	"fmt"
	"io"
	"time"
)

// errWindowsOnly: the gate exists on Windows; macOS gets its own (t60).
var errWindowsOnly = errors.New("the support gate runs on Windows only")

func callGate(Request, time.Duration) (Response, error) { return Response{}, errWindowsOnly }

// ServiceInstalled: the gate's service exists on Windows only.
func ServiceInstalled() (bool, error) { return false, errWindowsOnly }

func runService(stderr io.Writer) int {
	fmt.Fprintln(stderr, "gate run:", errWindowsOnly)
	return ExitUnavailable
}

func runGuard(stderr io.Writer) int {
	fmt.Fprintln(stderr, "gate guard:", errWindowsOnly)
	return ExitUnavailable
}
