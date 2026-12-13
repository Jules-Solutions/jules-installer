package stages

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// Steps runs one engine step in her scope (contracts.md section 1) and hands every line it prints to line, as it
// comes. exit is the step's own code (0 done, 1 a FEHLT line names what failed); stderr is the tail of what the
// process printed there, for the log. err is set when the step could not be run at all, or ctx ended.
type Steps interface {
	Run(ctx context.Context, script string, args []string, line func(string)) (exit int, stderr string, err error)
}

// InstallerDir is %LOCALAPPDATA%\JulesSolutions\installer: the program's own folder of her side. Everything the
// program writes before her consent goes under %LOCALAPPDATA%\JulesSolutions (REQ-GI-003).
func InstallerDir() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("stages: LOCALAPPDATA is not set")
	}
	return filepath.Join(base, "JulesSolutions", "installer"), nil
}

// Engine is Steps on her PC. The engine compiled into the program is written to her user-scope copy,
// %LOCALAPPDATA%\JulesSolutions\installer\engine\<version>, and checked file by file against the program's manifest
// before every step (engine.Extract writes what is missing or differs, then reads each file back). The step runs
// with Windows PowerShell 5.1 from System32, hidden, as her:
//
//	powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File <copy>\steps\<script> -Report json -Scope User <args>
type Engine struct {
	Version string // the program's version (pkg/version): names the copy's folder
	// Temp, when set, is the step's TEMP and TMP, and the folder of Windows PowerShell's module analysis cache.
	// Pages 3 and 4 run before her consent, so their steps keep their temporary files (step 00's probe script) and
	// that cache inside %LOCALAPPDATA%\JulesSolutions too.
	Temp string
	Log  Logf
	// Exec runs the step with exactly env; nil starts powershell.exe (proc.Command, no console window).
	Exec func(ctx context.Context, exe string, args, env []string, line func(string)) (exit int, stderr string, err error)
	// Load is the engine; nil is the one compiled into the program.
	Load func() (fs.FS, engine.Manifest, error)

	mu sync.Mutex // one extraction at a time
}

// Run implements Steps.
func (e *Engine) Run(ctx context.Context, script string, args []string, line func(string)) (int, string, error) {
	dir, m, err := e.copy()
	if err != nil {
		return 0, "", err
	}
	if _, ok := m["steps/"+script]; !ok || strings.ContainsAny(script, `/\:`) {
		return 0, "", fmt.Errorf("stages: %q is not a step of the engine", script)
	}
	ps, err := windowsPowerShell()
	if err != nil {
		return 0, "", err
	}
	env := os.Environ()
	if e.Temp != "" {
		if err := os.MkdirAll(e.Temp, 0o755); err != nil {
			return 0, "", fmt.Errorf("stages: temp folder: %w", err)
		}
		env = withEnv(env, "TEMP", e.Temp)
		env = withEnv(env, "TMP", e.Temp)
		// Windows PowerShell keeps a module analysis cache in %LOCALAPPDATA%\Microsoft\Windows\PowerShell; before
		// her consent it goes into our temp folder too (REQ-GI-003). winget's own logs, from step 00's
		// `winget --version`, are not ours to move: the VM diff (t50) names them.
		env = withEnv(env, "PSModuleAnalysisCachePath", filepath.Join(e.Temp, "ModuleAnalysisCache"))
	}
	argv := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", filepath.Join(dir, "steps", script), "-Report", "json", "-Scope", "User"}, args...)
	run := e.Exec
	if run == nil {
		run = execStep
	}
	e.Log.printf("engine: step %s %s", script, strings.Join(args, " "))
	exit, stderr, err := run(ctx, ps, argv, env, line)
	if err != nil {
		return exit, stderr, fmt.Errorf("stages: step %s: %w", script, err)
	}
	e.Log.printf("engine: step %s ended with %d", script, exit)
	return exit, stderr, nil
}

// copy writes and checks her copy of the engine.
func (e *Engine) copy() (string, engine.Manifest, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	load := e.Load
	if load == nil {
		load = engine.Embedded
	}
	fsys, m, err := load()
	if err != nil {
		return "", nil, err
	}
	v, err := engine.VersionDir(e.Version, m)
	if err != nil {
		return "", nil, err
	}
	base, err := InstallerDir()
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(base, "engine", v)
	if _, err := engine.Extract(fsys, m, dir); err != nil {
		return "", nil, err
	}
	return dir, m, nil
}

// windowsPowerShell is Windows PowerShell 5.1 by its absolute path: a fresh Windows has nothing else, and no folder
// on her PATH is searched for it.
func windowsPowerShell() (string, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		return "", errors.New("stages: SystemRoot is not set")
	}
	return filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), nil
}

// withEnv sets one variable in an environment list, case-insensitively as Windows names them.
func withEnv(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, name) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, name+"="+value)
}

// stderrKeep bounds the stderr kept for the log.
const stderrKeep = 4096

// maxLine bounds one line of a step's output; a ##JS line is a few hundred bytes.
const maxLine = 1 << 20

// execStep runs powershell.exe and streams its stdout line by line.
func execStep(ctx context.Context, exe string, args, env []string, line func(string)) (int, string, error) {
	cmd := proc.Command(ctx, exe, args...)
	cmd.Env = env
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, "", err
	}
	if err := cmd.Start(); err != nil {
		return 0, "", err
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	for sc.Scan() {
		line(sc.Text())
	}
	scanErr := sc.Err()
	_, _ = io.Copy(io.Discard, out) // a line over maxLine stops the scanner: drain, so the step never blocks on a full pipe
	err = cmd.Wait()
	stderr := strings.TrimSpace(errb.String())
	if len(stderr) > stderrKeep {
		stderr = "..." + stderr[len(stderr)-stderrKeep:]
	}
	if ctx.Err() != nil {
		return 0, stderr, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), stderr, nil
	}
	if err != nil {
		return 0, stderr, err
	}
	if scanErr != nil {
		return 0, stderr, fmt.Errorf("reading the output: %w", scanErr)
	}
	return 0, stderr, nil
}
