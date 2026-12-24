package stages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A step's error text as Windows PowerShell really prints it: it breaks lines at the console's width, in the middle of a
// key too, and shortens an error's value to its last letters. No part of the key's own letters may reach the log.
func TestPowerShellErrorsAreMasked(t *testing.T) {
	const key = "dck_live_Ab3dEf6hIj9kLm2nOp5qRs8tUv1wXy4zAb3dEf6hIj9kLm2nOp5qRs8t" // made up
	script := filepath.Join(t.TempDir(), "step.ps1")
	if err := os.WriteFile(script, []byte("$k = '"+key+"'\r\n"+
		"foreach ($n in 0..15) { $x = 'x' * (7 * $n); Write-Error -Message \"$x$k was refused\" -ErrorId \"$x$k\" -TargetObject \"$x$k\" }\r\n"+
		"[Console]::Error.WriteLine('the end')\r\nexit 1\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ps, err := windowsPowerShell()
	if err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PSMODULEPATH=") {
			env = append(env, kv)
		}
	}
	exit, stderr, err := execStep(ctx(t), ps, []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script}, env, func(string) {})
	if err != nil || exit != 1 || !strings.Contains(stderr, "the end") || !strings.Contains(stderr, "FullyQualifiedErrorId") {
		t.Fatalf("exit %d, %v, stderr %q", exit, err, stderr)
	}
	joined := strings.Join(strings.Fields(stderr), "")
	for i := len("dck_live_"); i+6 <= len(key); i++ {
		if strings.Contains(joined, key[i:i+6]) {
			t.Fatalf("a part of the key (%s) is left: %q", key[i:i+6], stderr)
		}
	}
}
