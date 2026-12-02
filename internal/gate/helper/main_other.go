//go:build !windows

package helper

import (
	"fmt"
	"io"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

// Main: her helper exists on Windows only, beside the gate.
func Main(stderr io.Writer) int {
	fmt.Fprintln(stderr, "gate helper: the support gate runs on Windows only")
	return gate.ExitUnavailable
}
