package stages

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// Step is one run of an engine step or a profile step in her scope (contracts.md section 1).
type Step struct {
	ID     string   // the step's number, "20", "45", "30": the order of undo
	Script string   // an engine step, by its file name under steps\ ("45-Install-JulesLocal.ps1")
	File   string   // or a profile step, by its absolute path in the unpacked profile bundle
	Args   []string // after -Report json -Scope User
	// Refs are environment variables whose values are 1Password secret references (op://vault/item/field), never a
	// secret: the step then runs under `op run`, which hands the step the values and masks them in its output. The
	// key never passes through this program's memory.
	Refs map[string]string
}

// Runner runs steps after her consent: the engine's steps from its checked copy, and the profile's steps from the
// unpacked bundle with the engine's library (-EngineLib).
type Runner interface {
	RunStep(ctx context.Context, s Step, line func(string)) (exit int, stderr string, err error)
	// Lib is the engine library folder a profile step dot-sources (-EngineLib).
	Lib() (string, error)
}

var _ Runner = (*Engine)(nil)

// OpBin is the 1Password CLI, found in the PATH as it is when a step runs (page 5a installs it while the program
// runs).
var OpBin = "op"

// Lib implements Runner: <her copy of the engine>\lib.
func (e *Engine) Lib() (string, error) {
	dir, _, err := e.copy()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lib"), nil
}

// RunStep implements Runner.
func (e *Engine) RunStep(ctx context.Context, s Step, line func(string)) (int, string, error) {
	if (s.Script == "") == (s.File == "") {
		return 0, "", errors.New("stages: a step names an engine script or a profile file, one of them")
	}
	dir, m, err := e.copy()
	if err != nil {
		return 0, "", err
	}
	script, name := s.File, s.File
	if s.Script != "" {
		if _, ok := m["steps/"+s.Script]; !ok || strings.ContainsAny(s.Script, `/\:`) {
			return 0, "", fmt.Errorf("stages: %q is not a step of the engine", s.Script)
		}
		script, name = filepath.Join(dir, "steps", s.Script), s.Script
	} else if !filepath.IsAbs(s.File) {
		return 0, "", fmt.Errorf("stages: profile step %q is not an absolute path", s.File)
	}
	ps, err := windowsPowerShell()
	if err != nil {
		return 0, "", err
	}
	// Started from PowerShell 7, the program holds that one's module folders, and Windows PowerShell cannot load its own
	// modules with them. Without the variable it uses its own.
	env := slices.DeleteFunc(proc.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, "PSModulePath")
	})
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
	exe := ps
	argv := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", script, "-Report", "json", "-Scope", "User"}, s.Args...)
	if len(s.Refs) > 0 {
		names := make([]string, 0, len(s.Refs))
		for k, v := range s.Refs {
			if !strings.HasPrefix(v, "op://") {
				return 0, "", fmt.Errorf("stages: %s is not a 1Password reference", k)
			}
			env = withEnv(env, k, v)
			names = append(names, k)
		}
		sort.Strings(names)
		op, err := lookOp()
		if err != nil {
			return 0, "", err
		}
		exe, argv = op, append([]string{"run", "--", ps}, argv...)
		e.Log.printf("engine: step %s under op run (%s from 1Password)", name, strings.Join(names, ", "))
	}
	run := e.Exec
	if run == nil {
		run = execStep
	}
	e.Log.printf("engine: step %s %s", name, strings.Join(s.Args, " "))
	exit, stderr, err := run(ctx, exe, argv, env, line)
	if err != nil {
		return exit, stderr, fmt.Errorf("stages: step %s: %w", name, err)
	}
	e.Log.printf("engine: step %s ended with %d", name, exit)
	return exit, stderr, nil
}

// lookOp finds the 1Password CLI; a variable for the tests.
var lookOp = func() (string, error) { return lookFresh(OpBin) }
