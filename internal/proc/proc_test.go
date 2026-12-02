package proc

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestHelperProcess is the child the tests start (the os.Args[0] pattern): it
// echoes stdin in upper case, or fails with exit code 3 and a stderr line.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("PROC_HELPER") != "1" {
		return
	}
	in, _ := io.ReadAll(os.Stdin)
	if strings.Contains(string(in), "fail") {
		_, _ = os.Stderr.WriteString("helper: asked to fail\n")
		os.Exit(3)
	}
	_, _ = os.Stdout.WriteString(strings.ToUpper(string(in)))
	os.Exit(0)
}

func helper(t *testing.T) (string, []string) {
	t.Helper()
	t.Setenv("PROC_HELPER", "1")
	return os.Args[0], []string{"-test.run=^TestHelperProcess$"}
}

func TestRunFeedsStdin(t *testing.T) {
	bin, args := helper(t)
	out, err := Exec{}.Run(context.Background(), bin, args, []byte("on stdin"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "ON STDIN" {
		t.Errorf("stdout = %q, want %q", got, "ON STDIN")
	}
}

func TestRunReportsExit(t *testing.T) {
	bin, args := helper(t)
	_, err := Exec{}.Run(context.Background(), bin, args, []byte("fail"))
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want *ExitError", err)
	}
	if !strings.Contains(ee.Stderr, "asked to fail") {
		t.Errorf("stderr = %q", ee.Stderr)
	}
}

// On Windows every command starts with CREATE_NO_WINDOW: the window build has
// no console, and op or powershell would otherwise flash one.
func TestCommandHidesConsole(t *testing.T) {
	cmd := Command(context.Background(), "op", "account", "list")
	if runtime.GOOS != "windows" {
		if cmd.SysProcAttr != nil {
			t.Errorf("SysProcAttr set outside Windows: %+v", cmd.SysProcAttr)
		}
		return
	}
	checkHidden(t, cmd)
}
