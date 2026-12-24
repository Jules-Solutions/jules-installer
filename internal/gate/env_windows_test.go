package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/winenv/winenvtest"
)

// The gate's PowerShell uses Windows' own modules, whatever the module path of the process says: setup runs the gate's
// reads in its own process (winenv has the control).
func TestGateUsesWindowsOwnModules(t *testing.T) {
	winenvtest.Elevated(t)
	dir := t.TempDir()
	for _, m := range []string{"NetSecurity", "ScheduledTasks"} {
		if err := os.Mkdir(filepath.Join(dir, m), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, m, m+".psm1"), []byte("# another module of the same name\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PSModulePath", dir+";"+os.Getenv("PSModulePath"))
	w, err := newWinSystem(Identity{}, "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := w.runPS(2*time.Minute, "Import-Module NetSecurity, ScheduledTasks; (Get-Module NetSecurity, ScheduledTasks | ForEach-Object ModuleBase) -join '|'")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ToLower(out); strings.Count(got, `\system32\windowspowershell\v1.0\modules\`) != 2 {
		t.Errorf("the modules come from %s", got)
	}
}
