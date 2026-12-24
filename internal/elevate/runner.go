package elevate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// Exit codes of the elevated phase, read by the user phase from the relaunched process.
const (
	ExitOK        = 0 // every entry ran and reported no miss
	ExitStepError = 1 // the plan ran, and at least one entry failed (the result file says which)
	ExitRefused   = 2 // the plan was refused before its first step (the result file says why)
	ExitNoStart   = 3 // nothing ran and no result file could be written safely (stderr says why)
	ExitRunning   = 4 // nothing ran: another elevated run is at work
)

// ResultVersion is the result file's format.
const ResultVersion = 1

// StepResult is what one plan entry did.
type StepResult struct {
	Step      string        `json:"step"`
	Exit      int           `json:"exit"`
	Lines     []engine.Line `json:"lines"`
	Malformed int           `json:"malformed,omitempty"`
	Error     string        `json:"error,omitempty"`
}

// Result is the run's result file: %ProgramData%\Jules Solutions\runs\<run id>.json, written by the elevated phase,
// readable by Administrators, SYSTEM and her.
type Result struct {
	V        int          `json:"v"`
	RunID    string       `json:"run_id"`
	UserSID  string       `json:"user_sid,omitempty"`
	Version  string       `json:"version"`
	Started  time.Time    `json:"started"`
	Finished time.Time    `json:"finished"`
	Refused  *Refusal     `json:"refused,omitempty"`
	Steps    []StepResult `json:"steps"`
}

// Env is the machine the elevated phase runs on: the Windows one is real (NewSystemEnv), tests use a fake.
type Env interface {
	// CheckElevated refuses a process that does not run elevated as an administrator. The elevated phase asks it before
	// it creates anything: started without elevation it would plant a %ProgramData% folder she owns, which every later
	// elevated run then refuses (review of #13, finding 9).
	CheckElevated() error
	// Console determines her from the session this process runs in (the one where the prompt was approved, over Remote
	// Desktop too): SID, profile folder, every profile folder.
	Console() (Context, error)
	// InstallDir is %ProgramFiles%\Jules Solutions: write for Administrators and SYSTEM only.
	InstallDir() (string, error)
	// DataDir prepares %ProgramData%\Jules Solutions and its runs folder for this run: a real folder owned by
	// Administrators or SYSTEM, nothing planted in it, a protected DACL that lets her read. It refuses otherwise.
	DataDir(userSID string) (string, error)
	// Lock takes the one lock of an elevated run in dataDir until the closer is closed; ErrRunning while another run
	// holds it (lock.go).
	Lock(dataDir, userSID string) (io.Closer, error)
	// HoldSelf holds the file this process was started from, proven by its identity to be the image UAC approved and
	// held so nobody can change or move it: never whatever file sits at the program's path by then (a program running
	// as her can rename a running download or its folder). The elevated phase takes it as its first act and closes
	// it once the copy is done (review of #13, r2 finding 1).
	HoldSelf() (Self, error)
	// PowerShell is Windows PowerShell 5.1 by its absolute path in System32.
	PowerShell() (string, error)
	// StepEnv is the environment of a machine-scope step: built from the system (known folders, an administrator-only
	// PATH, a temp folder in the protected data folder), nothing taken from her environment.
	StepEnv(dataDir, installDir string) ([]string, error)
	// Exec runs a step with exactly env and returns its stdout and exit code.
	Exec(ctx context.Context, exe string, args, env []string) (stdout []byte, exit int, err error)
}

// Self is the program's own file as HoldSelf holds it.
type Self interface {
	// CopyTo puts the held file at dst, verified by its sha256; kept when dst already has the same bytes.
	CopyTo(dst string) error
	Close() error
}

// Runner runs a validated plan: the engine's scripts from the admin-only copy, checked against the binary's manifest
// before each one, then the Go machine tasks, all in this process.
type Runner struct {
	EngineDir  string
	Manifest   engine.Manifest
	PowerShell string
	Exec       func(ctx context.Context, exe string, args, env []string) ([]byte, int, error)
	Env        []string // the step environment (Env.StepEnv)
	Tasks      []MachineTask
	// NotPrepared holds the tasks whose Prepare failed: they do not run.
	NotPrepared map[string]error
}

// Preparer is a MachineTask that must act before the program is copied into %ProgramFiles% (the support gate stops
// its service, which runs from that copy). Prepare runs only for a task the plan names, after the plan was accepted.
type Preparer interface {
	Prepare(ctx context.Context, args map[string]string, c Context) error
}

// Explained is an error of Prepare that she can be told about: the line goes into the step's result, so her window
// shows its text from the catalog.
type Explained interface {
	error
	Line() engine.Line
}

// Run runs every entry of a plan Validate accepted, in its order, and returns what each did. An entry that fails
// does not stop the next one: each is a separate change with its own undo.
func (r Runner) Run(ctx context.Context, p Plan, c Context) []StepResult {
	byStep := map[string]MachineTask{}
	for _, t := range r.Tasks {
		byStep[t.Step()] = t
	}
	out := make([]StepResult, 0, len(p))
	for _, e := range p {
		res := StepResult{Step: e.Step, Lines: []engine.Line{}}
		if s, ok := scriptSteps[e.Step]; ok {
			if err := engine.Verify(r.Manifest, r.EngineDir); err != nil {
				res.Exit, res.Error = -1, "the engine copy differs from the program's; nothing ran: "+err.Error()
				out = append(out, res)
				continue
			}
			args := []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
				"-File", filepath.Join(r.EngineDir, "steps", s.Script),
				"-Report", "json", "-Scope", "Machine", "-TargetUserSid", c.UserSID, "-TargetProfile", c.ProfileDir}
			for _, name := range sortedKeys(e.Args) {
				if name == "TargetUserSid" || name == "TargetProfile" {
					continue // validated equal to what the elevated phase passes itself
				}
				if s.Switches[name] {
					args = append(args, "-"+name) // validated "true"
					continue
				}
				args = append(args, "-"+name, e.Args[name])
			}
			stdout, code, err := r.Exec(ctx, r.PowerShell, args, r.Env)
			res.Lines, res.Malformed = engine.ParseOutput(stdout)
			if res.Lines == nil {
				res.Lines = []engine.Line{}
			}
			res.Exit = code
			if err != nil {
				res.Error = err.Error()
				if res.Exit == 0 {
					res.Exit = -1
				}
			}
		} else if t, ok := byStep[e.Step]; ok {
			if perr, failed := r.NotPrepared[e.Step]; failed {
				res.Exit, res.Error = -1, "not prepared; nothing ran: "+perr.Error()
				var x Explained
				if errors.As(perr, &x) {
					res.Lines = append(res.Lines, x.Line())
				}
				out = append(out, res)
				continue
			}
			err := t.Run(ctx, e.Args, c, func(l engine.Line) { res.Lines = append(res.Lines, l) })
			if err != nil {
				res.Exit, res.Error = 1, err.Error()
			}
		} else {
			res.Exit, res.Error = -1, "not a machine-scope step" // Validate refuses this; kept for safety
		}
		out = append(out, res)
	}
	return out
}

// Elevated is the --elevated <plan> mode: everything the admin phase does, in order.
type Elevated struct {
	Env     Env
	Tasks   []MachineTask
	Version string
	Engine  func() (fs.FS, engine.Manifest, error) // nil: the embedded engine
	Now     func() time.Time
	Stderr  io.Writer
}

// Run reads the plan once into memory, determines her, refuses the whole plan on any entry outside the allow-list,
// installs the program and the engine's scripts into the admin-only folder, runs the plan and writes the result.
func (x Elevated) Run(ctx context.Context, planPath string) int {
	now, stderr := x.Now, x.Stderr
	if now == nil {
		now = time.Now
	}
	if stderr == nil {
		stderr = io.Discard
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, format+"\n", a...)
		return ExitNoStart
	}
	// First act: hold the program's own file, proven to be the running image, before anything else can take time; it
	// stays held, unchangeable and unmovable, until the copy into %ProgramFiles% is done (review of #13, r2 finding 1).
	self, err := x.Env.HoldSelf()
	if err != nil {
		return fail("not started: the program's own file: %v", err)
	}
	defer self.Close()
	if err := x.Env.CheckElevated(); err != nil {
		return fail("not started: %v", err)
	}
	planBytes, err := readLimited(planPath, MaxPlanBytes)
	if err != nil {
		return fail("plan: %v", err)
	}
	res := Result{V: ResultVersion, RunID: RunID(planBytes), Version: x.Version, Started: now().UTC(), Steps: []StepResult{}}
	c, err := x.Env.Console()
	if err != nil {
		return fail("her account: %v", err)
	}
	res.UserSID = c.UserSID
	dataDir, err := x.Env.DataDir(c.UserSID)
	if err != nil {
		return fail("%%ProgramData%%: %v", err)
	}
	// One elevated run at a time, from before the first look at the PC until the result is written.
	lock, err := x.Env.Lock(dataDir, c.UserSID)
	if errors.Is(err, ErrRunning) {
		fmt.Fprintln(stderr, err)
		return ExitRunning
	}
	if err != nil {
		return fail("%%ProgramData%%: %v", err)
	}
	defer lock.Close()
	resultPath := filepath.Join(dataDir, "runs", res.RunID+".json")
	finish := func(code int) int {
		res.Finished = now().UTC()
		if err := writeResult(resultPath, res); err != nil {
			fmt.Fprintf(stderr, "result: %v\n", err)
			return ExitNoStart
		}
		return code
	}
	p, err := ParsePlan(planBytes)
	if err == nil {
		err = Validate(p, c, x.Tasks)
	}
	if err != nil {
		var r *Refusal
		if !errors.As(err, &r) {
			r = &Refusal{Index: -1, Reason: err.Error()}
		}
		if r.Detail != "" {
			fmt.Fprintf(stderr, "plan: %s\n", r.Detail)
		}
		res.Refused = r
		return finish(ExitRefused)
	}
	notPrepared := map[string]error{}
	for _, e := range p {
		for _, t := range x.Tasks {
			if pr, ok := t.(Preparer); ok && t.Step() == e.Step {
				if err := pr.Prepare(ctx, e.Args, c); err != nil {
					notPrepared[e.Step] = err
				}
			}
		}
	}
	installDir, err := x.Env.InstallDir()
	if err != nil {
		return fail("%%ProgramFiles%%: %v", err)
	}
	if err := self.CopyTo(filepath.Join(installDir, "jules-installer.exe")); err != nil {
		return fail("copy of the program: %v", err)
	}
	self.Close() // the copy is in place and checked; the deferred Close does nothing more
	stepEnv, err := x.Env.StepEnv(dataDir, installDir)
	if err != nil {
		return fail("step environment: %v", err)
	}
	load := x.Engine
	if load == nil {
		load = engine.Embedded
	}
	fsys, m, err := load()
	if err != nil {
		return fail("engine: %v", err)
	}
	vdir, err := engine.VersionDir(x.Version, m)
	if err != nil {
		return fail("engine: %v", err)
	}
	engineDir := filepath.Join(installDir, "engine", vdir)
	if _, err := engine.Extract(fsys, m, engineDir); err != nil {
		return fail("engine copy: %v", err)
	}
	ps, err := x.Env.PowerShell()
	if err != nil {
		return fail("PowerShell: %v", err)
	}
	res.Steps = Runner{EngineDir: engineDir, Manifest: m, PowerShell: ps, Exec: x.Env.Exec, Env: stepEnv, Tasks: x.Tasks, NotPrepared: notPrepared}.Run(ctx, p, c)
	code := ExitOK
	for _, s := range res.Steps {
		if s.Exit != 0 || s.Error != "" {
			code = ExitStepError
		}
	}
	return finish(code)
}

// readLimited reads the plan file at p, at most max bytes, through openPlan: the file itself, never a link's target.
func readLimited(p string, max int64) ([]byte, error) {
	f, err := openPlan(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("more than %d bytes", max)
	}
	return b, nil
}
