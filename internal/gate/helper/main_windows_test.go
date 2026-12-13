//go:build windows

package helper

import (
	"os"
	"path/filepath"
	"testing"
)

// Her helper logs under her side's root, %LOCALAPPDATA%\JulesSolutions\
// (contracts.md section 1), in the gate's folder beside the window's.
func TestHelperLogPath(t *testing.T) {
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "JulesSolutions", "gate", "helper.log")
	if got := helperLogPath(); got != want {
		t.Errorf("helper log at %s, want %s", got, want)
	}
}
