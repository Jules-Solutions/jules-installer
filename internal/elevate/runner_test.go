package elevate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// fakeEnv is the machine for the elevated phase's flow, in temp folders.
type fakeEnv struct {
	t        *testing.T
	ctx      Context
	install  string
	data     string
	copied   []string
	calls    [][]string
	envs     [][]string
	exitCode int
	onExec   func(args []string)
	// notElevated is CheckElevated's answer; consoles and dataDirs count the calls made after it
	notElevated        error
	consoles, dataDirs int
	// holdErr is HoldSelf's answer; order records hold, check, copy and close as they happen
	holdErr error
	order   []string
	// lockErr is Lock's answer; locked while the run holds it
	lockErr  error
	locked   bool
	onUnlock func()
}

func newFakeEnv(t *testing.T) *fakeEnv {
	root := t.TempDir()
	e := &fakeEnv{t: t, ctx: testContext(), install: filepath.Join(root, "Program Files", "Jules Solutions"), data: filepath.Join(root, "ProgramData", "JulesSolutions")}
	if err := os.MkdirAll(filepath.Join(e.data, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *fakeEnv) CheckElevated() error           { e.order = append(e.order, "check"); return e.notElevated }
func (e *fakeEnv) Console() (Context, error)      { e.consoles++; return e.ctx, nil }
func (e *fakeEnv) InstallDir() (string, error)    { return e.install, os.MkdirAll(e.install, 0o755) }
func (e *fakeEnv) DataDir(string) (string, error) { e.dataDirs++; return e.data, nil }
func (e *fakeEnv) Lock(dataDir, userSID string) (io.Closer, error) {
	if e.lockErr != nil {
		return nil, e.lockErr
	}
	if dataDir != e.data || userSID != e.ctx.UserSID || e.locked {
		e.t.Errorf("the lock in %s for %s, held already: %v", dataDir, userSID, e.locked)
	}
	e.order, e.locked = append(e.order, "lock"), true
	return fakeLock{e}, nil
}

type fakeLock struct{ e *fakeEnv }

func (l fakeLock) Close() error {
	l.e.order, l.e.locked = append(l.e.order, "unlock"), false
	if l.e.onUnlock != nil {
		l.e.onUnlock()
	}
	return nil
}

func (e *fakeEnv) HoldSelf() (Self, error) {
	if e.holdErr != nil {
		return nil, e.holdErr
	}
	e.order = append(e.order, "hold")
	return &fakeSelf{e: e}, nil
}
func (e *fakeEnv) PowerShell() (string, error) {
	return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil
}
func (e *fakeEnv) StepEnv(dataDir, installDir string) ([]string, error) {
	return []string{"JULES_ENGINE_MACHINE=1", "PATH=" + installDir, "TEMP=" + filepath.Join(dataDir, "engine", "tmp")}, nil
}
func (e *fakeEnv) Exec(_ context.Context, exe string, args, env []string) ([]byte, int, error) {
	e.calls = append(e.calls, append([]string{exe}, args...))
	e.envs = append(e.envs, env)
	if e.onExec != nil {
		e.onExec(args)
	}
	step := ""
	for i, a := range args {
		if a == "-File" {
			step = strings.SplitN(filepath.Base(args[i+1]), "-", 2)[0]
		}
	}
	out := "Schritt " + step + "\r\n##JS {\"v\":1,\"step\":\"" + step + "\",\"kind\":\"check\",\"id\":\"x\"}\r\n##JS {broken\r\n"
	return []byte(out), e.exitCode, nil
}

func writePlanFile(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func elevated(e *fakeEnv) Elevated {
	return Elevated{Env: e, Tasks: []MachineTask{VaultAlias{FS: newFakeFS(`C:\Users`, `C:\Users\anna`, `C:\Users\anna\Vault`, `C:\Users\anna\Vault\.git`)}},
		Version: "1.2.3", Now: func() time.Time { return time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC) }}
}

func TestElevatedRunsTheValidatedPlanFromTheAdminCopy(t *testing.T) {
	e := newFakeEnv(t)
	plan := `[{"step":"20","args":{"Only":"node,tailscale"}},{"step":"vault-alias","args":{"link":"C:\\Users\\altname\\Vault","target":"C:\\Users\\anna\\Vault"}}]`
	path := writePlanFile(t, plan)
	if code := elevated(e).Run(context.Background(), path); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if len(e.copied) != 1 || e.copied[0] != filepath.Join(e.install, "jules-installer.exe") {
		t.Fatalf("program copied to %v", e.copied)
	}
	if len(e.calls) != 1 {
		t.Fatalf("%d PowerShell runs, want 1", len(e.calls))
	}
	call := strings.Join(e.calls[0], " ")
	for _, want := range []string{"-Scope Machine", "-TargetUserSid " + annaSID, `-TargetProfile C:\Users\anna`, "-Only node,tailscale", "-Report json", "-NoProfile",
		filepath.Join(e.install, "engine", "1.2.3", "steps", "20-Install-Toolchain.ps1")} {
		if !strings.Contains(call, want) {
			t.Errorf("the step runs without %q: %s", want, call)
		}
	}
	// the step gets exactly the environment Env.StepEnv built, nothing of the calling process's
	want, _ := e.StepEnv(e.data, e.install)
	if len(e.envs) != 1 || strings.Join(e.envs[0], "\n") != strings.Join(want, "\n") {
		t.Errorf("the step's environment is %q, want %q", e.envs, want)
	}
	// the engine copy is the binary's own, file by file
	_, m, _ := engine.Embedded()
	if err := engine.Verify(m, filepath.Join(e.install, "engine", "1.2.3")); err != nil {
		t.Fatalf("the admin copy of the engine: %v", err)
	}
	r, err := ReadResult(e.data, RunID([]byte(plan)))
	if err != nil {
		t.Fatal(err)
	}
	if r.UserSID != annaSID || len(r.Steps) != 2 || r.Steps[0].Malformed != 1 || len(r.Steps[0].Lines) != 1 || r.Steps[1].Lines[0].Kind != "change" || r.Refused != nil {
		t.Fatalf("result %+v", r)
	}
}

func TestElevatedRefusesAForgedPlanBeforeAnythingRuns(t *testing.T) {
	e := newFakeEnv(t)
	plan := `[{"step":"10","args":{}},{"step":"20","args":{"Only":"node","Command":"calc"}}]`
	if code := elevated(e).Run(context.Background(), writePlanFile(t, plan)); code != ExitRefused {
		t.Fatalf("exit %d, want %d", code, ExitRefused)
	}
	if len(e.calls) != 0 || len(e.copied) != 0 {
		t.Fatalf("something ran: %d steps, copies %v", len(e.calls), e.copied)
	}
	r, err := ReadResult(e.data, RunID([]byte(plan)))
	if err != nil || r.Refused == nil || r.Refused.Index != 1 || r.Refused.Arg != "Command" || len(r.Steps) != 0 {
		t.Fatalf("result %+v %v", r, err)
	}
	// a plan naming another SID is refused the same way
	other := `[{"step":"10","args":{"TargetUserSid":"` + otherSID + `"}}]`
	if code := elevated(e).Run(context.Background(), writePlanFile(t, other)); code != ExitRefused || len(e.calls) != 0 {
		t.Fatalf("another SID: exit %d, %d runs", code, len(e.calls))
	}
}

func TestElevatedRunsNothingFromATamperedCopy(t *testing.T) {
	e := newFakeEnv(t)
	// the first step changes a script of the admin copy; the second step must not run from it
	e.onExec = func(args []string) {
		for i, a := range args {
			if a == "-File" {
				p := filepath.Join(filepath.Dir(args[i+1]), "20-Install-Toolchain.ps1")
				_ = os.WriteFile(p, []byte("Start-Process calc"), 0o644)
			}
		}
	}
	plan := `[{"step":"10","args":{}},{"step":"20","args":{"Only":"node"}}]`
	if code := elevated(e).Run(context.Background(), writePlanFile(t, plan)); code != ExitStepError {
		t.Fatalf("exit %d, want %d", code, ExitStepError)
	}
	if len(e.calls) != 1 {
		t.Fatalf("%d PowerShell runs, want 1 (step 20 must not run from the tampered copy)", len(e.calls))
	}
	r, _ := ReadResult(e.data, RunID([]byte(plan)))
	if len(r.Steps) != 2 || r.Steps[1].Exit != -1 || !strings.Contains(r.Steps[1].Error, "differs") {
		t.Fatalf("result %+v", r.Steps)
	}
}

// Finding 9 of the review of #13: started without elevation, the elevated phase stops before it creates anything (no
// data folder, no result file, no copy), instead of planting a %ProgramData% folder she owns.
func TestElevatedRefusesToStartUnelevatedBeforeCreatingAnything(t *testing.T) {
	e := newFakeEnv(t)
	e.notElevated = errors.New("this process is not elevated")
	var stderr strings.Builder
	x := elevated(e)
	x.Stderr = &stderr
	plan := `[{"step":"10","args":{}}]`
	if code := x.Run(context.Background(), writePlanFile(t, plan)); code != ExitNoStart {
		t.Fatalf("exit %d, want %d", code, ExitNoStart)
	}
	if e.consoles != 0 || e.dataDirs != 0 || len(e.copied) != 0 || len(e.calls) != 0 {
		t.Fatalf("an unelevated start went on: %d console reads, %d data folders, copies %v, %d steps", e.consoles, e.dataDirs, e.copied, len(e.calls))
	}
	if entries, _ := os.ReadDir(filepath.Join(e.data, "runs")); len(entries) != 0 {
		t.Fatalf("an unelevated start wrote %v", entries)
	}
	if !strings.Contains(stderr.String(), "not elevated") {
		t.Fatalf("stderr %q does not say why", stderr.String())
	}
	// permit: the same plan, elevated, runs
	e.notElevated = nil
	if code := x.Run(context.Background(), writePlanFile(t, plan)); code != ExitOK || e.dataDirs != 1 {
		t.Fatalf("elevated: exit %d, %d data folders", code, e.dataDirs)
	}
}

func TestElevatedReportsAFailingStep(t *testing.T) {
	e := newFakeEnv(t)
	e.exitCode = 1
	plan := `[{"step":"00","args":{}}]`
	if code := elevated(e).Run(context.Background(), writePlanFile(t, plan)); code != ExitStepError {
		t.Fatalf("exit %d, want %d", code, ExitStepError)
	}
}

// «Rückgängig machen» of the machine part: the plan gives -Uninstall as "true", and the step gets the bare switch.
// With a value after it, Windows PowerShell would bind "true" to the step's first positional parameter.
func TestElevatedPassesTheUndoSwitchBare(t *testing.T) {
	e := newFakeEnv(t)
	plan := `[{"step":"20","args":{"Only":"node,tailscale","` + UninstallArg + `":"true"}},{"step":"10","args":{"` + UninstallArg + `":"true"}}]`
	if code := elevated(e).Run(context.Background(), writePlanFile(t, plan)); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if len(e.calls) != 2 {
		t.Fatalf("%d PowerShell runs, want 2", len(e.calls))
	}
	for i, call := range e.calls {
		n := 0
		for j, a := range call {
			if a == "-"+UninstallArg {
				n++
				if j+1 < len(call) && call[j+1] == "true" {
					t.Errorf("run %d passes the switch with a value: %q", i, call)
				}
			}
			if a == "true" {
				t.Errorf("run %d passes the plan's value of the switch: %q", i, call)
			}
		}
		if n != 1 {
			t.Errorf("run %d has -%s %d times, want once: %q", i, UninstallArg, n, call)
		}
	}
	if call := strings.Join(e.calls[0], " "); !strings.Contains(call, "-Only node,tailscale") {
		t.Errorf("step 20's other argument is gone: %s", call)
	}
}

func TestWritePlanAndReadResultAgreeOnTheRunID(t *testing.T) {
	dir := t.TempDir()
	path, id, err := WritePlan(dir, Plan{{Step: "10", Args: map[string]string{}}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if id != RunID(b) {
		t.Fatalf("WritePlan's id %s, the file's %s", id, RunID(b))
	}
	if _, err := ReadResult(dir, "../x"); err == nil {
		t.Fatal("a run id with a path is read")
	}
}

// prepTask is a machine task that must act before the program is copied (the support gate's service stop).
type prepTask struct {
	env             *fakeEnv
	fail            error
	ran             bool
	copiesAtPrepare int
}

func (p *prepTask) Step() string                              { return "support" }
func (p *prepTask) Validate(map[string]string, Context) error { return nil }
func (p *prepTask) Prepare(context.Context, map[string]string, Context) error {
	p.copiesAtPrepare = len(p.env.copied)
	return p.fail
}
func (p *prepTask) Run(context.Context, map[string]string, Context, func(engine.Line)) error {
	p.ran = true
	return nil
}

func TestPrepareRunsBeforeTheCopyAndAFailureSkipsItsTask(t *testing.T) {
	for _, fail := range []error{nil, os.ErrPermission} {
		e := newFakeEnv(t)
		task := &prepTask{env: e, fail: fail}
		x := elevated(e)
		x.Tasks = append(x.Tasks, task)
		code := x.Run(context.Background(), writePlanFile(t, `[{"step":"support","args":{}}]`))
		if task.copiesAtPrepare != 0 || len(e.copied) != 1 {
			t.Fatalf("Prepare saw %d copies (want 0), %d copies after", task.copiesAtPrepare, len(e.copied))
		}
		if fail == nil && (!task.ran || code != ExitOK) {
			t.Fatalf("prepared: ran %v, exit %d", task.ran, code)
		}
		if fail != nil && (task.ran || code != ExitStepError) {
			t.Fatalf("not prepared: ran %v, exit %d", task.ran, code)
		}
	}
}

// explained is a refusal that she can be told about.
type explained struct{}

func (explained) Error() string { return "the firewall is off" }
func (explained) Line() engine.Line {
	return engine.Line{V: 1, Step: "support", Kind: "miss", ID: "x", TextKey: "engine.support.abgelehnt.firewall_aus"}
}

// A task that refuses in Prepare with a text for her: the line is in the result, which her window reads. Another
// error adds none.
func TestAnExplainedRefusalReachesTheResult(t *testing.T) {
	for _, fail := range []error{fmt.Errorf("wrapped: %w", explained{}), os.ErrPermission} {
		e := newFakeEnv(t)
		x := elevated(e)
		x.Tasks = append(x.Tasks, &prepTask{env: e, fail: fail})
		plan := writePlanFile(t, `[{"step":"support","args":{}}]`)
		if code := x.Run(context.Background(), plan); code != ExitStepError {
			t.Fatalf("exit %d", code)
		}
		b, err := os.ReadFile(plan)
		if err != nil {
			t.Fatal(err)
		}
		res, err := ReadResult(e.data, RunID(b))
		if err != nil || len(res.Steps) != 1 || !strings.Contains(res.Steps[0].Error, "not prepared") {
			t.Fatalf("result %+v (%v)", res, err)
		}
		lines := res.Steps[0].Lines
		if want := errors.As(fail, &explained{}); (len(lines) == 1 && lines[0].TextKey == "engine.support.abgelehnt.firewall_aus") != want {
			t.Errorf("%v: lines %+v", fail, lines)
		}
	}
}

// Finding 12 of the review of #13: a refused plan's result file says why without quoting the file; the decoder's text
// goes to stderr only.
func TestElevatedKeepsThePlanFileOutOfTheResult(t *testing.T) {
	for name, plan := range map[string]string{
		"an unknown field": `[{"step":"10","args":{},"SECRETFIELD":"x"}]`,
		"not JSON":         `Qsecret-text`,
	} {
		e := newFakeEnv(t)
		var stderr strings.Builder
		x := elevated(e)
		x.Stderr = &stderr
		if code := x.Run(context.Background(), writePlanFile(t, plan)); code != ExitRefused {
			t.Fatalf("%s: exit %d, want %d", name, code, ExitRefused)
		}
		b, err := os.ReadFile(filepath.Join(e.data, "runs", RunID([]byte(plan))+".json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, leak := range []string{"SECRETFIELD", "'Q'"} {
			if strings.Contains(string(b), leak) {
				t.Errorf("%s: the result file quotes the plan (%s): %s", name, leak, b)
			}
		}
		if !strings.Contains(string(b), "not a list of {step, args}") {
			t.Errorf("%s: the result file does not say why: %s", name, b)
		}
		if !strings.Contains(stderr.String(), "plan: ") {
			t.Errorf("%s: stderr has no detail: %q", name, stderr.String())
		}
	}
}

// fakeSelf is the held program file of the fake environment.
type fakeSelf struct {
	e      *fakeEnv
	closed bool
}

func (s *fakeSelf) CopyTo(dst string) error {
	if s.closed {
		return errors.New("copy from a closed hold")
	}
	s.e.order = append(s.e.order, "copy")
	s.e.copied = append(s.e.copied, dst)
	return nil
}

func (s *fakeSelf) Close() error {
	if !s.closed {
		s.e.order = append(s.e.order, "close")
	}
	s.closed = true
	return nil
}

// r2 finding 1 of the review of #13: the program's own file is held as the elevated phase's first act, before the
// elevation check, the plan and Prepare can take time, and stays held until the copy is done.
func TestElevatedHoldsItsOwnFileFirstUntilTheCopy(t *testing.T) {
	e := newFakeEnv(t)
	x := elevated(e)
	if code := x.Run(context.Background(), writePlanFile(t, `[{"step":"10","args":{}}]`)); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if strings.Join(e.order, ",") != "hold,check,lock,copy,close,unlock" {
		t.Fatalf("order %v, want hold,check,lock,copy,close,unlock", e.order)
	}

	// a file that is not proven to be the image: nothing starts
	e = newFakeEnv(t)
	e.holdErr = errors.New("not the file the running program was started from")
	var stderr strings.Builder
	x = elevated(e)
	x.Stderr = &stderr
	if code := x.Run(context.Background(), writePlanFile(t, `[{"step":"10","args":{}}]`)); code != ExitNoStart {
		t.Fatalf("exit %d, want %d", code, ExitNoStart)
	}
	if len(e.order) != 0 || e.consoles != 0 || e.dataDirs != 0 || len(e.calls) != 0 || !strings.Contains(stderr.String(), "not the file") {
		t.Fatalf("an unproven image went on: order %v, %d console reads, %d data folders, %d steps; stderr %q", e.order, e.consoles, e.dataDirs, len(e.calls), stderr.String())
	}
}

// One elevated run at a time: the second one ends with a code of its own. It touches neither the PC nor the first one's
// result, whose file has the same name when the plan is the same. The first one holds the lock until its result is there.
func TestOneElevatedRunAtATime(t *testing.T) {
	e := newFakeEnv(t)
	plan := writePlanFile(t, `[{"step":"10","args":{}}]`)
	b, err := os.ReadFile(plan)
	if err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(e.data, "runs", RunID(b)+".json")
	e.onExec = func([]string) {
		if !e.locked {
			t.Error("a step runs without the lock")
		}
		if _, err := os.Stat(result); err == nil {
			t.Error("the result is there before the step has ended")
		}
	}
	e.onUnlock = func() {
		if _, err := os.Stat(result); err != nil {
			t.Errorf("the lock is free before the result is there: %v", err)
		}
	}
	if code := elevated(e).Run(context.Background(), plan); code != ExitOK || e.locked {
		t.Fatalf("exit %d, locked %v", code, e.locked)
	}
	first, err := os.ReadFile(result)
	if err != nil {
		t.Fatal(err)
	}

	second := newFakeEnv(t)
	second.data, second.install, second.lockErr = e.data, e.install, ErrRunning
	x := elevated(second)
	var stderr strings.Builder
	x.Stderr = &stderr
	if code := x.Run(context.Background(), plan); code != ExitRunning || len(second.calls) != 0 || len(second.copied) != 0 || !strings.Contains(stderr.String(), "still at work") {
		t.Errorf("a second run: exit %d, %d steps, copies %v, stderr %q; want %d and nothing done", code, len(second.calls), second.copied, stderr.String(), ExitRunning)
	}
	if now, err := os.ReadFile(result); err != nil || string(now) != string(first) {
		t.Errorf("the second run changed the first one's result: %v", err)
	}
	for code, want := range map[int]error{ExitOK: nil, ExitStepError: nil, ExitRefused: nil, ExitNoStart: nil, ExitRunning: ErrRunning} {
		if err := exitError(code); err != want {
			t.Errorf("exit %d: %v, want %v", code, err, want)
		}
	}
	// Another error of the lock is not "running": nothing starts, and stderr says why.
	broken := newFakeEnv(t)
	broken.lockErr = errors.New("the disk is full")
	if code := elevated(broken).Run(context.Background(), plan); code != ExitNoStart || len(broken.calls) != 0 {
		t.Errorf("no lock: exit %d, %d steps", code, len(broken.calls))
	}
}

// Her side waits while a run is at work, says so once, and goes on when it has ended, or stops when her window closes.
func TestWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		working := func() bool { return time.Since(start) < 20*time.Minute }
		told := 0
		if err := wait(context.Background(), working, func() { told++ }); err != nil || told != 1 || time.Since(start) < 20*time.Minute || time.Since(start) > 21*time.Minute {
			t.Errorf("waited %s, told %d times, %v", time.Since(start), told, err)
		}
		if err := wait(context.Background(), working, func() { told++ }); err != nil || told != 1 {
			t.Errorf("nothing at work: told %d times, %v", told, err)
		}
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := wait(c, func() bool { return true }, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("her window closed: %v", err)
		}
	})
}
