// Package proc runs the external programs the installer calls (op, and later
// powershell.exe for the engine steps). Three rules hold for every call:
//
//   - From the window build (subsystem GUI), a console program would open a
//     console window of its own; on Windows every command is started with
//     CREATE_NO_WINDOW.
//   - Input that must not be an argument (her key) goes on stdin, from memory.
//   - What the window's library sets in this process stays in it (Environ).
package proc

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/runlog"
)

// WebView2Env are the variables that go-webview2 sets in the process as soon
// as the program starts. They keep a PC's own settings out of the window, and
// a program with a WebView2 of its own would lose its settings to them.
var WebView2Env = []string{
	"WEBVIEW2_PIPE_FOR_SCRIPT_DEBUGGER",
	"WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
	"WEBVIEW2_RELEASE_CHANNEL_PREFERENCE",
	"WEBVIEW2_BROWSER_EXECUTABLE_FOLDER",
	"WEBVIEW2_USER_DATA_FOLDER",
}

// Environ is the environment for a program the installer starts: its own,
// without WebView2Env. Page 8 opens her terminal, and whatever she starts
// there inherits it. OpenURL cannot pass an environment (ShellExecute takes
// none); it starts her browser, which does not read them.
func Environ() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(WebView2Env, func(v string) bool { return strings.EqualFold(v, name) })
	})
}

// Runner runs bin with args, feeds stdin (nil: none) and returns stdout. A
// program that exits non-zero returns its stdout and an *ExitError.
type Runner interface {
	Run(ctx context.Context, bin string, args []string, stdin []byte) ([]byte, error)
}

// Exec is the Runner that starts real processes.
type Exec struct{}

// stderrKeep is how much of a failing program's stderr goes into its error.
const stderrKeep = 2048

// Run implements Runner.
func (Exec) Run(ctx context.Context, bin string, args []string, stdin []byte) ([]byte, error) {
	cmd := Command(ctx, bin, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.Bytes(), &ExitError{Program: filepath.Base(bin), Err: err, Stderr: tail(runlog.Mask(errb.String()), stderrKeep)}
	}
	return out.Bytes(), nil
}

// Command is exec.CommandContext with the console window hidden on Windows,
// and with Environ.
func Command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = Environ()
	hide(cmd)
	return cmd
}

// ExitError is a program that failed to start or exited non-zero. Stderr is
// the tail of what it printed, masked before the cut: it goes to the log, and
// half a secret has no shape left to mask it by.
type ExitError struct {
	Program string
	Err     error
	Stderr  string
}

func (e *ExitError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("%s: %v", e.Program, e.Err)
	}
	return fmt.Sprintf("%s: %v: %s", e.Program, e.Err, e.Stderr)
}

func (e *ExitError) Unwrap() error { return e.Err }

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "..." + s[len(s)-n:]
	}
	return s
}
