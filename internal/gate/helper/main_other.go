//go:build !windows

package helper

import (
	"errors"
	"io"
	"log"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

// errWindowsOnly: her helper exists on Windows only, beside the gate.
var errWindowsOnly = errors.New("the support gate runs on Windows only")

// Main: her helper exists on Windows only, beside the gate.
func Main(stderr io.Writer) int {
	log.New(stderr, "gate helper: ", 0).Println(errWindowsOnly)
	return gate.ExitUnavailable
}
