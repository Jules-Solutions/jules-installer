//go:build windows

package proc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The machine's Path is stored with %SystemRoot%; what the lookup searches
// is the expanded folder. Read-only: the test never writes the registry.
func TestRegistryPathIsExpanded(t *testing.T) {
	got := strings.ToLower(registryPath(registry.LOCAL_MACHINE, machineEnv))
	if got == "" {
		t.Fatal("the machine Path was not read")
	}
	want := strings.ToLower(filepath.Join(os.Getenv("SystemRoot"), "system32"))
	if strings.Contains(got, "%systemroot%") || !strings.Contains(got, want) {
		t.Errorf("machine Path %q: want %q, expanded", got, want)
	}
}
