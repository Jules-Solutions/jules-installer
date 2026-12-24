package winenvtest

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// Elevated skips the test in a process without administrator rights, where winenv.Command starts nothing. GitHub's
// Windows machines have them, so there the test fails instead: none of these tests drops out of CI without a word.
func Elevated(t testing.TB) {
	t.Helper()
	if windows.GetCurrentProcessToken().IsElevated() {
		return
	}
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		t.Fatal("this process has no administrator rights: the test did not run")
	}
	t.Skip("winenv starts programs for a process with administrator rights only")
}
