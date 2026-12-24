package proc

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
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
	if strings.Contains(string(in), "environment") {
		_, _ = os.Stdout.WriteString(strings.Join(os.Environ(), "\n"))
		os.Exit(0)
	}
	if strings.Contains(string(in), "key") {
		_, _ = os.Stderr.WriteString("dck_" + strings.Repeat("0123456789abcdef", 4) + " " + strings.Repeat("z", stderrKeep-41) + " the end")
		os.Exit(3)
	}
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

// A program the installer starts gets its environment, without the variables
// the window's library sets in this process: read by a real child.
func TestChildGetsNoWebView2Variables(t *testing.T) {
	bin, args := helper(t)
	t.Setenv("PROC_KEPT", "WEBVIEW2_USER_DATA_FOLDER") // a value is not a name
	t.Setenv("WEBVIEW2_OF_ANOTHER_PROGRAM", "kept")
	for _, name := range WebView2Env {
		t.Setenv(name, "ours")
	}
	out, err := Exec{}.Run(context.Background(), bin, args, []byte("environment"))
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Split(string(out), "\n")
	for _, want := range []string{"PROC_KEPT=WEBVIEW2_USER_DATA_FOLDER", "WEBVIEW2_OF_ANOTHER_PROGRAM=kept"} {
		if !slices.Contains(env, want) {
			t.Errorf("the child has no %s", want)
		}
	}
	for _, name := range WebView2Env {
		if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), name+"=") }) {
			t.Errorf("the child has %s", name)
		}
	}
	if len(WebView2Env) == 0 {
		t.Error("no names: nothing was checked")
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

// What a program printed before it failed is masked before it is cut: the cut would take a key's beginning away, and its
// end alone has no shape to mask it by.
func TestExitErrorIsMaskedBeforeTheCut(t *testing.T) {
	bin, args := helper(t)
	_, err := Exec{}.Run(context.Background(), bin, args, []byte("key"))
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want *ExitError", err)
	}
	if !strings.Contains(ee.Error(), "the end") || strings.Contains(ee.Error(), "0123456789abcdef") {
		t.Errorf("error %.80q...; want its end, and no part of the key", ee.Error())
	}
}
