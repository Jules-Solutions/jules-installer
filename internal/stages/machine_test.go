package stages

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// Neutral data only: this repository is public.
var testMachine = elevate.Context{UserSID: "S-1-5-21-1111111111-2222222222-3333333333-1001", ProfileDir: `C:\Users\anna`,
	Profiles: []string{`C:\Users\anna`, `C:\Users\admin`}, UsersRoot: `C:\Users`}

// allowListed checks a plan against the elevated phase's own allow-list, with the program's machine tasks.
func allowListed(t *testing.T, p elevate.Plan) {
	t.Helper()
	if err := elevate.Validate(p, testMachine, []elevate.MachineTask{elevate.VaultAlias{}, support.Setup{}, support.Removal{}}); err != nil {
		t.Errorf("the elevated phase refuses the plan %+v: %v", p, err)
	}
}

// waitingLine is a line of her run naming a row that waits for the admin prompt (a SKIP line, kind note).
func waitingLine(step, id, key string) string {
	return js(step, "note", id, key, map[string]string{"scope": "Machine"})
}

// fakeElevated answers the elevated phase: every entry done unless answer says otherwise.
type fakeElevated struct {
	mu     sync.Mutex
	plans  []elevate.Plan
	answer func(p elevate.Plan) (elevate.Result, error)
	onRun  func()
	atWork func() bool // an elevated run of an earlier start is at work; nil: none
	waits  int         // how often a page waited for it
}

// Settle waits as elevate.Wait does, with atWork for the look at the PC.
func (f *fakeElevated) Settle(ctx context.Context, waiting func()) error {
	for told := false; f.atWork != nil && f.atWork(); {
		if !told {
			told = true
			f.mu.Lock()
			f.waits++
			f.mu.Unlock()
			waiting()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return ctx.Err()
}

func (f *fakeElevated) Run(_ context.Context, p elevate.Plan) (elevate.Result, error) {
	f.mu.Lock()
	f.plans = append(f.plans, p)
	answer, on := f.answer, f.onRun
	f.mu.Unlock()
	if on != nil {
		on()
	}
	if answer == nil {
		return resultOf(p), nil
	}
	return answer(p)
}

func (f *fakeElevated) runs() []elevate.Plan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]elevate.Plan(nil), f.plans...)
}

// resultOf is the result of a plan whose every entry is done, failed naming the ones that are not.
func resultOf(p elevate.Plan, failed ...string) elevate.Result {
	res := elevate.Result{V: elevate.ResultVersion, Steps: []elevate.StepResult{}}
	for _, e := range p {
		s := elevate.StepResult{Step: e.Step, Lines: []engine.Line{}}
		switch e.Step {
		case planToolchain:
			s.Lines = append(s.Lines, engine.Line{V: 1, Step: "20", Kind: "change", ID: "node", TextKey: "engine.20.installiert",
				Args: map[string]string{"scope": "Machine"}})
		case support.SetupStep:
			s.Lines = append(s.Lines, engine.Line{V: 1, Step: support.SetupStep, Kind: "change", ID: "support-tor", TextKey: "engine.support.tor.eingerichtet"})
		}
		if slices.Contains(failed, e.Step) {
			s.Exit, s.Error = 1, "failed"
		}
		res.Steps = append(res.Steps, s)
	}
	return res
}

// refusedFor is the elevated phase's result when the support setup finds key in its way (support.Refused): the plan's
// other steps are done, and the refusal's line names the reason.
func refusedFor(p elevate.Plan, key string) elevate.Result {
	res := resultOf(p, support.SetupStep)
	for i := range res.Steps {
		if res.Steps[i].Step == support.SetupStep {
			line := (&support.Refused{Key: key, Args: map[string]string{"programm": `C:\ssh\sshd.exe`, "zeile": "Port 2222", "regel": "SSH"}}).Line()
			res.Steps[i].Exit, res.Steps[i].Lines = -1, []engine.Line{line}
		}
	}
	return res
}

func answerWith(err error) func(elevate.Plan) (elevate.Result, error) {
	return func(elevate.Plan) (elevate.Result, error) { return elevate.Result{}, err }
}

// The plan for the rows her run left to the machine scope, in the setup's order, passes the elevated phase's
// allow-list; a row no machine step does stays missing; a run for the program's copy alone gets step 00.
func TestMachinePlan(t *testing.T) {
	sup, err := supportEntry(gui.SupportOnRequest, support.PCPrivate, i18n.Du, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p, rest := machinePlan([]string{"tailscale", "unbekannt", rowLongPaths, "node", "node"}, sup)
	want := elevate.Plan{
		{Step: planPrepare, Args: map[string]string{}},
		{Step: planToolchain, Args: map[string]string{"Only": strings.Join(elevate.MachinePackages, ",")}},
		{Step: support.SetupStep, Args: map[string]string{support.ArgMode: gui.SupportOnRequest, support.ArgPC: support.PCPrivate, support.ArgAddress: "du"}},
	}
	if !reflect.DeepEqual(p, want) || !slices.Equal(rest, []string{"unbekannt"}) {
		t.Errorf("plan %+v, rest %v; want %+v and the unknown row", p, rest, want)
	}
	allowListed(t, p)
	only, _ := machinePlan(nil, nil)
	if !reflect.DeepEqual(only, elevate.Plan{{Step: planPreflight, Args: map[string]string{}}}) {
		t.Errorf("program copy only: %+v", only)
	}
	allowListed(t, only)
}

// Her choice on page 4 is the support setup's mode (the same word in the window and the gate); a mode this build
// does not offer, or a build without the support key, gives no entry, so the plan is never refused for it. Her form
// of address goes with it, for the gate's own window; without one the entry names none.
func TestSupportEntry(t *testing.T) {
	if gate.Mode(gui.SupportOnRequest) != gate.ModeAufAnfrage || gate.Mode(gui.SupportStanding) != gate.ModeStaendig {
		t.Fatal("the window's support choices and the gate's modes differ")
	}
	ok := func() error { return nil }
	for _, m := range support.Offered {
		for _, a := range append([]i18n.Address{""}, i18n.Addresses...) {
			e, err := supportEntry(string(m), support.PCManaged, a, ok)
			if err != nil || e.Step != support.SetupStep {
				t.Errorf("offered mode %s: %+v %v", m, e, err)
				continue
			}
			if got, there := e.Args[support.ArgAddress]; got != string(a) || there != (a != "") {
				t.Errorf("address %q: the entry has %+v", a, e.Args)
			}
			if err := (support.Setup{}).Validate(e.Args, testMachine); err != nil {
				t.Errorf("the support setup refuses its entry %+v: %v", e.Args, err)
			}
		}
	}
	if _, err := supportEntry(gui.SupportStanding, support.PCPrivate, i18n.Du, ok); !errors.Is(err, errModeNotOffered) {
		t.Errorf("standing mode: %v, want errModeNotOffered", err)
	}
	if _, err := supportEntry(gui.SupportOnRequest, support.PCPrivate, i18n.Du, func() error { return support.ErrNoSupportKey }); !errors.Is(err, support.ErrNoSupportKey) {
		t.Errorf("no support key: %v", err)
	}
}

// The rows the program maps to plan entries are the engine's: step 10's long-paths row, step 20's machine-wide
// packages by winget id.
func TestMachineRowsMatchTheEngine(t *testing.T) {
	fsys, _, err := engine.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	s10, err := fs.ReadFile(fsys, "steps/10-Prepare-Windows.ps1")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`Add-Report 'SKIP' [^\n]*-Id '` + rowLongPaths + `'[^\n]*scope = 'Machine'`).Match(s10) {
		t.Errorf("step 10 names no row %q that waits for the machine scope", rowLongPaths)
	}
	common, err := fs.ReadFile(fsys, "lib/Common.ps1")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*@\{ Name = '([^']+)';\s*Id = '([^']+)'[^\r\n]*Scope = 'Machine'`)
	got := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(string(common), -1) {
		got[m[2]] = m[1]
	}
	if len(got) == 0 {
		t.Fatal("control: no machine-wide package found in Common.ps1")
	}
	if !reflect.DeepEqual(got, machinePackageNames) {
		t.Errorf("Common.ps1's machine-wide packages %v, the program's %v", got, machinePackageNames)
	}
}

// relaunchFor is Relaunch with the elevated phase played by start, the plan and the data folder in temp folders, and
// the result reads counted.
func relaunchFor(t *testing.T, now time.Time, start func(planPath, dataDir string) (int, error)) (*Relaunch, string, *int) {
	t.Helper()
	data, dir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	reads := 0
	r := &Relaunch{
		Dir:     func() (string, error) { return dir, nil },
		Start:   func(_ context.Context, p string) (int, error) { return start(p, data) },
		DataDir: func() (string, error) { return data, nil },
		ReadResult: func(d, id string) (elevate.Result, error) {
			reads++
			return elevate.ReadResult(d, id)
		},
		Now: func() time.Time { return now },
	}
	return r, data, &reads
}

// writeResultFile writes the result of the plan at planPath, as the elevated phase does.
func writeResultFile(t *testing.T, planPath, dataDir string, res elevate.Result) {
	t.Helper()
	b, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	res.V, res.RunID = elevate.ResultVersion, elevate.RunID(b)
	out, _ := json.Marshal(res)
	if err := os.WriteFile(filepath.Join(dataDir, "runs", res.RunID+".json"), out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// The result is read only after an exit of 0, 1 or 2, and only when it started with this launch: an exit 3 writes no
// result, and a repeated plan has the same run id, so the file there may be an earlier run's (review of #13).
func TestRelaunchReadsOnlyItsOwnResult(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	plan := elevate.Plan{{Step: planToolchain, Args: map[string]string{"Only": "node"}}}
	step := []elevate.StepResult{{Step: planToolchain, Lines: []engine.Line{}}}

	r, _, reads := relaunchFor(t, now, func(p, data string) (int, error) {
		writeResultFile(t, p, data, elevate.Result{Started: now.Add(time.Second), Steps: step})
		return elevate.ExitOK, nil
	})
	res, err := r.Run(ctx(t), plan)
	if err != nil || len(res.Steps) != 1 || *reads != 1 {
		t.Fatalf("exit 0: %+v %v, %d reads", res, err, *reads)
	}
	dir, _ := r.Dir()
	b, err := os.ReadFile(filepath.Join(dir, "plan.json"))
	if err != nil || res.RunID != elevate.RunID(b) {
		t.Errorf("the plan in %s (%v) is not the result's run %s", dir, err, res.RunID)
	}

	for _, c := range []struct {
		name  string
		code  int
		write bool // the elevated phase writes its result
	}{
		{"exit 3", elevate.ExitNoStart, false},
		{"a crash", -1073741819, false},
		{"exit 0 over an earlier run's file", elevate.ExitOK, false},
	} {
		r, data, reads := relaunchFor(t, now, func(p, d string) (int, error) {
			if c.write {
				writeResultFile(t, p, d, elevate.Result{Started: now, Steps: step})
			}
			return c.code, nil
		})
		// an earlier run of the same plan left its result
		path, _, err := elevate.WritePlan(t.TempDir(), plan)
		if err != nil {
			t.Fatal(err)
		}
		writeResultFile(t, path, data, elevate.Result{Started: now.Add(-time.Hour), Steps: step})
		res, err := r.Run(ctx(t), plan)
		if !errors.Is(err, ErrNoResult) || len(res.Steps) != 0 {
			t.Errorf("%s: %+v %v; want ErrNoResult and no steps", c.name, res, err)
		}
		if c.code != elevate.ExitOK && *reads != 0 {
			t.Errorf("%s: the result was read after exit %d", c.name, c.code)
		}
	}

	r, _, reads = relaunchFor(t, now, func(string, string) (int, error) { return -1, elevate.ErrCancelled })
	if _, err := r.Run(ctx(t), plan); !errors.Is(err, elevate.ErrCancelled) || *reads != 0 {
		t.Errorf("cancelled: %v, %d reads", err, *reads)
	}

	r, _, _ = relaunchFor(t, now, func(p, d string) (int, error) {
		writeResultFile(t, p, d, elevate.Result{Started: now, Refused: &elevate.Refusal{Index: 0, Step: planToolchain, Reason: "test"}})
		return elevate.ExitRefused, nil
	})
	if res, err := r.Run(ctx(t), plan); !errors.Is(err, ErrPlanRefused) || res.Refused == nil {
		t.Errorf("refused: %+v %v", res, err)
	}

	r, _, _ = relaunchFor(t, now, func(p, d string) (int, error) {
		writeResultFile(t, p, d, elevate.Result{Started: now, Steps: []elevate.StepResult{{Step: planToolchain, Exit: 1, Lines: []engine.Line{}}}})
		return elevate.ExitStepError, nil
	})
	if res, err := r.Run(ctx(t), plan); err != nil || len(res.Steps) != 1 || entryDone(res.Steps[0]) {
		t.Errorf("a failed step: %+v %v; want its result", res, err)
	}
}

// The support setup's pc argument comes from step 00's newest record, by step 00's rule; without a record the
// account stays visible.
func TestPCKind(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no record", nil, support.PCManaged},
		{"private", map[string]string{"preflight-20261213-090000.json": `{"AzureAdJoined":"NO","DomainJoined":"NO","mdm":""}`}, support.PCPrivate},
		{"Entra", map[string]string{"preflight-20261213-090000.json": `{"AzureAdJoined":"YES","DomainJoined":"NO","mdm":""}`}, support.PCManaged},
		{"domain", map[string]string{"preflight-20261213-090000.json": `{"AzureAdJoined":"NO","DomainJoined":"YES"}`}, support.PCManaged},
		{"MDM", map[string]string{"preflight-20261213-090000.json": `{"AzureAdJoined":"NO","DomainJoined":"NO","mdm":"MS DM Server"}`}, support.PCManaged},
		{"with a BOM", map[string]string{"preflight-20261213-090000.json": "\xef\xbb\xbf" + `{"AzureAdJoined":"NO","DomainJoined":"NO","mdm":""}`}, support.PCPrivate},
		{"the newest wins", map[string]string{
			"preflight-20261212-090000.json": `{"AzureAdJoined":"YES"}`,
			"preflight-20261213-090000.json": `{"AzureAdJoined":"NO","DomainJoined":"NO","mdm":""}`}, support.PCPrivate},
		// dsregcmd gave no answer, for one or for both: nothing is hidden on what may be a company's PC.
		{"without the facts", map[string]string{"preflight-20261213-090000.json": `{"mdm":""}`}, support.PCManaged},
		{"without the domain", map[string]string{"preflight-20261213-090000.json": `{"AzureAdJoined":"NO","mdm":""}`}, support.PCManaged},
		{"without Entra", map[string]string{"preflight-20261213-090000.json": `{"DomainJoined":"NO","mdm":""}`}, support.PCManaged},
		{"unreadable", map[string]string{"preflight-20261213-090000.json": `{`}, support.PCManaged},
	} {
		dir := t.TempDir()
		for n, body := range c.files {
			if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := pcKind(dir, nil, nil); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// writeMachineRecord plants the machine phase's state record under a data folder.
func writeMachineRecord(t *testing.T, data, body string) {
	t.Helper()
	p := filepath.Join(data, "engine", MachineRecordName)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// «Rückgängig machen» reads what the machine phase recorded: long paths changed, packages installed (a list of one
// as Windows PowerShell writes it, a plain string), nothing after an earlier undo.
func TestReadMachineRecord(t *testing.T) {
	for _, c := range []struct {
		name, body string
		want       machineRecord
	}{
		{"both", `{"version":1,"prepare":{"longPathsBefore":0},"toolchainInstalled":["OpenJS.NodeJS.LTS","Tailscale.Tailscale"]}`,
			machineRecord{longPaths: true, packages: []string{"OpenJS.NodeJS.LTS", "Tailscale.Tailscale"}}},
		{"one package as a string", `{"toolchainInstalled":"Tailscale.Tailscale"}`, machineRecord{packages: []string{"Tailscale.Tailscale"}}},
		{"after an undo", `{"prepare":null,"toolchainInstalled":[]}`, machineRecord{}},
		{"long paths were not changed", `{"prepare":{"executionPolicyBefore":"Restricted"}}`, machineRecord{}},
	} {
		data := t.TempDir()
		writeMachineRecord(t, data, c.body)
		got, err := readMachineRecord(data, nil)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
	if got, err := readMachineRecord(t.TempDir(), nil); err != nil || !reflect.DeepEqual(got, machineRecord{}) {
		t.Errorf("no record: %+v %v", got, err)
	}
	data := t.TempDir()
	writeMachineRecord(t, data, `{"toolchainInstalled":{"x":1}}`)
	if _, err := readMachineRecord(data, nil); err == nil {
		t.Error("a broken record reads as empty")
	}
}

// programmeWithMachine is page 5 with an elevated phase: support on request, her PC private, the program installed.
func programmeWithMachine(t *testing.T, m Elevated, out map[string][]string) (*ProgrammeStage, *lineUpdater, *MachineOutcome) {
	t.Helper()
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	o := &MachineOutcome{}
	p := &ProgrammeStage{Steps: &fakeRunner{out: out}, Setup: setup, Machine: m, Outcome: o,
		SupportAvailable: func() error { return nil }, PC: func() string { return support.PCPrivate },
		ProgramInstalled: func() bool { return true }}
	u := newLineUpdater()
	u.st.Consent.Support, u.st.Address = gui.SupportOnRequest, i18n.Du
	return p, u, o
}

// her5b is her run's output: long paths and node wait for the admin prompt; tailscale is already there, so the
// elevated phase has nothing to do for it.
var her5b = map[string][]string{
	"10": {waitingLine("10", rowLongPaths, "engine.10.lange_pfade_wartet")},
	"20": {waitingLine("20", "node", "engine.20.wartet_auf_admin"),
		js("20", "check", "tailscale", "engine.20.vorhanden", map[string]string{"scope": "Machine"})},
}

// 5c: one elevated run with the rows her run left to the machine scope and the support setup she chose; the machine
// steps' lines become her rows, the support setup's outcome goes to page 9.
func TestProgrammeMachinePart(t *testing.T) {
	m := &fakeElevated{}
	p, u, o := programmeWithMachine(t, m, her5b)
	if mark, err := p.Enter(ctx(t), u); err != nil || mark != StageDone || u.st.Programmes.Part != "done" {
		t.Fatalf("%q %v, part %q", mark, err, u.st.Programmes.Part)
	}
	runs := m.runs()
	want := elevate.Plan{
		{Step: planPrepare, Args: map[string]string{}},
		{Step: planToolchain, Args: map[string]string{"Only": "node"}},
		{Step: support.SetupStep, Args: map[string]string{support.ArgMode: gui.SupportOnRequest, support.ArgPC: support.PCPrivate, support.ArgAddress: "du"}},
	}
	if len(runs) != 1 || !reflect.DeepEqual(runs[0], want) {
		t.Fatalf("elevated runs %+v, want one: %+v", runs, want)
	}
	allowListed(t, runs[0])
	var node, sup bool
	for _, l := range u.lines {
		ev, ok, _ := gui.ParseLine(l)
		node = node || (ok && ev.Step == "20" && ev.ID == "node" && ev.Kind == gui.KindChange)
		sup = sup || (ok && ev.Step == support.SetupStep)
	}
	if !node || sup {
		t.Errorf("rows: node installed %v, support lines on the page %v; want the first only", node, sup)
	}
	if got := o.takeSupport(); got != supportSetUp {
		t.Errorf("page 9 gets %q, want %q", got, supportSetUp)
	}

	// The support setup fails: page 5 is done (its programs are), page 9 is told.
	m2 := &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, support.SetupStep), nil }}
	p2, u2, o2 := programmeWithMachine(t, m2, her5b)
	if mark, err := p2.Enter(ctx(t), u2); err != nil || mark != StageDone || o2.takeSupport() != supportFailed {
		t.Errorf("support failed: %q %v", mark, err)
	}

	// Something on this PC stands in the way of the support setup: the same, and page 9 is told what.
	mr := &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return refusedFor(p, "firewall_aus"), nil }}
	pr, ur, or := programmeWithMachine(t, mr, her5b)
	if mark, err := pr.Enter(ctx(t), ur); err != nil || mark != StageDone || or.reason().Key != "engine.support.abgelehnt.firewall_aus" || or.takeSupport() != supportRefused {
		t.Errorf("support refused: %q %v, page 9 is told %+v", mark, err, or.reason())
	}

	// A machine step fails: the page fails with the note, «Nochmals versuchen» runs it again.
	m3 := &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, planToolchain), nil }}
	p3, u3, o3 := programmeWithMachine(t, m3, her5b)
	if _, err := p3.Enter(ctx(t), u3); !errors.Is(err, ErrStepFailed) || u3.st.Notes[gui.PageProgramme].Key != noteAdminFehler {
		t.Errorf("step 20 failed: %v, note %+v", err, u3.st.Notes[gui.PageProgramme])
	}
	if !u3.st.Programmes.AdminFailed || !slices.Equal(u3.st.Programmes.Missing, []string{"node"}) {
		t.Errorf("step 20 failed: the page names %v, failed %v; want node alone, long paths are set", u3.st.Programmes.Missing, u3.st.Programmes.AdminFailed)
	}
	if got := o3.takeSupport(); got != supportSetUp {
		t.Errorf("step 20 failed, the support setup did not: page 9 gets %q", got)
	}

	// No result of this run: nothing is known to be done.
	m4 := &fakeElevated{answer: answerWith(ErrNoResult)}
	p4, u4, o4 := programmeWithMachine(t, m4, her5b)
	if _, err := p4.Enter(ctx(t), u4); !errors.Is(err, ErrNoResult) || u4.st.Notes[gui.PageProgramme].Key != noteAdminFehler || o4.takeSupport() != supportFailed {
		t.Errorf("no result: %v, note %+v", err, u4.st.Notes[gui.PageProgramme])
	}

	// No support key in this build: the plan goes without the support setup, page 9 is told.
	m5 := &fakeElevated{}
	p5, u5, o5 := programmeWithMachine(t, m5, her5b)
	p5.SupportAvailable = func() error { return support.ErrNoSupportKey }
	if mark, err := p5.Enter(ctx(t), u5); err != nil || mark != StageDone {
		t.Fatalf("no support key: %q %v", mark, err)
	}
	if r := m5.runs(); len(r) != 1 || len(r[0]) != 2 || o5.takeSupport() != supportNotHere {
		t.Errorf("no support key: plan %+v", r)
	}

	// Support chosen but not possible in this build, and nothing else for the admin: no prompt at all.
	m6 := &fakeElevated{}
	p6, u6, o6 := programmeWithMachine(t, m6, nil)
	p6.SupportAvailable = func() error { return support.ErrNoSupportKey }
	if mark, err := p6.Enter(ctx(t), u6); err != nil || mark != StageDone || len(m6.runs()) != 0 || o6.takeSupport() != supportNotHere {
		t.Errorf("nothing for the admin: %q %v, %d elevated runs; want done without a prompt", mark, err, len(m6.runs()))
	}
}

// She says no at the prompt: the page names what waits, support among it, and goes on with «Später mit
// Administrator»; the stage is partial, and page 9 is told.
func TestProgrammeAdminCancelled(t *testing.T) {
	m := &fakeElevated{answer: answerWith(elevate.ErrCancelled)}
	p, u, o := programmeWithMachine(t, m, her5b)
	res := make(chan string, 1)
	c := ctx(t)
	go func() { mark, _ := p.Enter(c, u); res <- mark }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		u.Read(func(st *gui.State) { waiting = st.Programmes.AdminCancelled })
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the page never offered «Später mit Administrator»")
		}
		time.Sleep(time.Millisecond)
	}
	if handled, err := p.Act(ctx(t), gui.ActSpaeter, "", u); !handled || err != nil {
		t.Fatalf("Später: %v %v", handled, err)
	}
	if mark := <-res; mark != StageWaiting {
		t.Errorf("without the admin: %q, want waiting", mark)
	}
	if want := []string{rowLongPaths, "node", rowSupport}; !slices.Equal(u.st.Programmes.Missing, want) {
		t.Errorf("missing %v, want %v", u.st.Programmes.Missing, want)
	}
	if got := o.takeSupport(); got != supportLater {
		t.Errorf("page 9 gets %q, want %q", got, supportLater)
	}
}

// supportStage is page 9 with an elevated phase, the state record for its mark, and support on request chosen.
func supportStage(t *testing.T, m Elevated) (*SupportStage, *lineUpdater, string) {
	t.Helper()
	setup, state := newSetup(t, afterBundle(t, afterProfile(false), nil))
	s := &SupportStage{Machine: m, Outcome: &MachineOutcome{}, Available: func() error { return nil },
		PC: func() string { return support.PCManaged }, Setup: setup}
	u := newLineUpdater()
	u.st.Consent.Support, u.st.Address = gui.SupportOnRequest, i18n.Du
	return s, u, state
}

// Page 9's honest states: not chosen, not possible in this build, set up by page 5, failed there (and «Nochmals
// versuchen» then runs the setup itself), the prompt cancelled.
func TestSupportStage(t *testing.T) {
	// Not chosen: nothing set up, nothing run.
	m := &fakeElevated{}
	s, u, _ := supportStage(t, m)
	u.st.Consent.Support = gui.SupportNone
	if mark, err := s.Enter(ctx(t), u); err != nil || mark != StageDone || u.st.Support.Step != "nicht_gewaehlt" || len(m.runs()) != 0 {
		t.Errorf("not chosen: %q %v, step %q, runs %d", mark, err, u.st.Support.Step, len(m.runs()))
	}
	// This build cannot: no support key, a mode it does not offer, no elevated phase.
	for name, set := range map[string]func(*SupportStage, *lineUpdater){
		"no key":         func(s *SupportStage, _ *lineUpdater) { s.Available = func() error { return support.ErrNoSupportKey } },
		"standing":       func(_ *SupportStage, u *lineUpdater) { u.st.Consent.Support = gui.SupportStanding },
		"no admin phase": func(s *SupportStage, _ *lineUpdater) { s.Machine = nil },
	} {
		m := &fakeElevated{}
		s, u, _ := supportStage(t, m)
		set(s, u)
		if mark, err := s.Enter(ctx(t), u); err != nil || mark != StageWaiting || u.st.Support.Step != supportNotHere || len(m.runs()) != 0 {
			t.Errorf("%s: %q %v, step %q", name, mark, err, u.st.Support.Step)
		}
	}
	// Set up in page 5's run: done, no second prompt.
	m = &fakeElevated{}
	s, u, _ = supportStage(t, m)
	s.Outcome.setSupport(supportSetUp)
	if mark, err := s.Enter(ctx(t), u); err != nil || mark != StageDone || u.st.Support.Step != supportSetUp || len(m.runs()) != 0 {
		t.Errorf("set up on page 5: %q %v, step %q, runs %d", mark, err, u.st.Support.Step, len(m.runs()))
	}
	// Failed in page 5's run: the page fails; «Nochmals versuchen» runs the setup in a run of its own.
	m = &fakeElevated{}
	s, u, _ = supportStage(t, m)
	s.Outcome.setSupport(supportFailed)
	if _, err := s.Enter(ctx(t), u); !errors.Is(err, ErrSupportFailed) || u.st.Support.Step != supportFailed ||
		u.st.Notes[gui.PageFernwartung].Key != noteSupportFailedClean || len(m.runs()) != 0 {
		t.Fatalf("failed on page 5: %v, step %q, note %+v", err, u.st.Support.Step, u.st.Notes[gui.PageFernwartung])
	}
	if mark, err := s.Enter(ctx(t), u); err != nil || mark != StageDone || u.st.Support.Step != supportSetUp {
		t.Fatalf("again: %q %v, step %q", mark, err, u.st.Support.Step)
	}
	want := elevate.Plan{{Step: support.SetupStep, Args: map[string]string{support.ArgMode: gui.SupportOnRequest, support.ArgPC: support.PCManaged, support.ArgAddress: "du"}}}
	if r := m.runs(); len(r) != 1 || !reflect.DeepEqual(r[0], want) {
		t.Errorf("own run %+v, want %+v", r, want)
	} else {
		allowListed(t, r[0])
	}
	// A resumed run, the prompt cancelled: partial, nothing set up.
	m = &fakeElevated{answer: answerWith(elevate.ErrCancelled)}
	s, u, _ = supportStage(t, m)
	if mark, err := s.Enter(ctx(t), u); err != nil || mark != StageWaiting || u.st.Support.Step != supportLater {
		t.Errorf("cancelled: %q %v, step %q", mark, err, u.st.Support.Step)
	}
	// A resumed run, the setup fails.
	m = &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, support.SetupStep), nil }}
	s, u, _ = supportStage(t, m)
	if _, err := s.Enter(ctx(t), u); !errors.Is(err, ErrSupportFailed) || u.st.Support.Step != supportFailed {
		t.Errorf("own run failed: %v, step %q", err, u.st.Support.Step)
	}
}

// Something on this PC stands in the way of the support setup, and nothing was changed: page 9 says what it is in her
// form of address, whether page 5's run found it or the page's own, and offers neither a removal nor another try. Her
// run goes on, and a later start tries again. Every reason the setup knows is tried.
func TestSupportRefused(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	if len(support.RefusedKeys) == 0 {
		t.Fatal("no reasons: nothing would be checked")
	}
	for _, key := range support.RefusedKeys {
		for _, a := range i18n.Addresses {
			for _, onPage5 := range []bool{true, false} {
				m := &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return refusedFor(p, key), nil }}
				s, u, _ := supportStage(t, m)
				u.st.Address, u.st.Consent.Given = a, true
				if onPage5 {
					s.Outcome.setResult(refusedFor(elevate.Plan{{Step: support.SetupStep}}, key))
				}
				if mark, err := s.Enter(ctx(t), u); err != nil || mark != StageWaiting || u.st.Support.Step != supportRefused || (len(m.runs()) == 0) != onPage5 {
					t.Errorf("%s, page 5 %v: %q %v, step %q, %d runs", key, onPage5, mark, err, u.st.Support.Step, len(m.runs()))
					continue
				}
				u.st.Phases[gui.PageFernwartung] = gui.PhaseDone // as the controller sets it when a stage ends without an error
				vm, err := gui.SceneView(cat, u.st, gui.PageFernwartung)
				if err != nil {
					t.Fatal(err)
				}
				line := (&support.Refused{Key: key, Args: map[string]string{"programm": `C:\ssh\sshd.exe`, "zeile": "Port 2222", "regel": "SSH"}}).Line()
				want, err := cat.For(a).T(i18n.Key(line.TextKey), line.Args)
				if err != nil {
					t.Fatal(err)
				}
				var page strings.Builder
				for _, b := range vm.Blocks {
					for _, sp := range b.Spans {
						page.WriteString(sp.Text)
					}
				}
				var acts []string
				for _, ac := range vm.Actions {
					if !ac.Disabled {
						acts = append(acts, ac.ID)
					}
				}
				if !strings.Contains(page.String(), want) || slices.Contains(acts, gui.ActEntfernen) || slices.Contains(acts, gui.ActNochmals) || !slices.Contains(acts, gui.ActWeiter) {
					t.Errorf("%s %s: page 9 says %q and offers %v; want %q, and only to go on", key, a, page.String(), acts, want)
				}
			}
		}
	}
}

// «Fernwartung entfernen» runs t32's removal in an elevated run; removed, the page is marked done, so a resumed run
// does not set it up again; cancelled or failed, the page says so.
func TestSupportRemove(t *testing.T) {
	m := &fakeElevated{}
	s, u, state := supportStage(t, m)
	u.st.Support.Step = supportSetUp
	if err := s.Setup.Mark(gui.PageFernwartung, StagePartial); err != nil {
		t.Fatal(err)
	}
	if handled, err := s.Act(ctx(t), gui.ActEntfernen, "", u); !handled || err != nil {
		t.Fatal(handled, err)
	}
	want := elevate.Plan{{Step: support.RemoveStep, Args: map[string]string{}}}
	if r := m.runs(); len(r) != 1 || !reflect.DeepEqual(r[0], want) {
		t.Fatalf("removal runs %+v, want %+v", r, want)
	}
	allowListed(t, want)
	if u.st.Support.Step != "entfernt" || stagesOf(t, state)[string(gui.PageFernwartung)] != StageDone {
		t.Errorf("removed: step %q, mark %q", u.st.Support.Step, stagesOf(t, state)[string(gui.PageFernwartung)])
	}
	if u.st.Support.AtBoot {
		t.Error("removed whole: the page names a rest for the next start")
	}
	// A small rest goes at the next start of Windows, and the page is told.
	m = &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) {
		res := resultOf(p)
		res.Steps[0].Lines = []engine.Line{{V: 1, Step: support.RemoveStep, Kind: "note", ID: "x", TextKey: "engine.support_entfernen.3.beim_neustart"}}
		return res, nil
	}}
	s, u, _ = supportStage(t, m)
	if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil || u.st.Support.Step != "entfernt" || !u.st.Support.AtBoot {
		t.Errorf("a rest at the next start: %v, step %q, at boot %v", err, u.st.Support.Step, u.st.Support.AtBoot)
	}
	m = &fakeElevated{answer: answerWith(elevate.ErrCancelled)}
	s, u, _ = supportStage(t, m)
	u.st.Support.Step = supportSetUp
	if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil || u.st.Support.Step != supportSetUp ||
		u.st.Notes[gui.PageFernwartung].Key != noteSupportRemoveNo {
		t.Errorf("cancelled: %v, step %q, note %+v", err, u.st.Support.Step, u.st.Notes[gui.PageFernwartung])
	}
	m = &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, support.RemoveStep), nil }}
	s, u, _ = supportStage(t, m)
	u.st.Support.Step = supportSetUp
	if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil || u.st.Support.Step != supportFailed ||
		u.st.Notes[gui.PageFernwartung].Key != noteSupportRemoveFailed {
		t.Errorf("failed: %v, step %q, note %+v", err, u.st.Support.Step, u.st.Notes[gui.PageFernwartung])
	}
}

// «Rückgängig machen» with a machine part: the list names it from the machine record without a prompt; the revert
// runs it in one elevated run before her steps 20 and 10, in reverse order of the setup; cancelled, the marks stay.
func TestUndoMachinePart(t *testing.T) {
	setup, state := newSetup(t, afterBundle(t, afterProfile(false), nil))
	there := true
	setup.SupportThere = func() (bool, error) { return there, nil }
	markAll := func() {
		for _, p := range append([]gui.PageID{gui.PageEinverstanden}, AfterConsent...) {
			if err := setup.Mark(p, StageDone); err != nil {
				t.Fatal(err)
			}
		}
	}
	markAll()
	data := t.TempDir()
	writeMachineRecord(t, data, `{"version":1,"prepare":{"longPathsBefore":0},"toolchainInstalled":["OpenJS.NodeJS.LTS"]}`)
	r := &fakeRunner{}
	at := -1
	m := &fakeElevated{onRun: func() { at = len(r.modes()) }}
	f := &FertigStage{Steps: r, Setup: setup, Machine: m, DataDir: func() (string, error) { return data, nil }}
	u := newLineUpdater()
	u.st.Consent.Support = gui.SupportNone // what she chose in this run does not say what an earlier one left
	if _, err := f.Act(ctx(t), gui.ActRueckgaengig, "", u); err != nil {
		t.Fatal(err)
	}
	if len(m.runs()) != 0 || u.st.Undo != "liste" || !u.st.UndoAdmin {
		t.Fatalf("the list: %d elevated runs, undo %q, admin %v; want none, the list, and the admin note", len(m.runs()), u.st.Undo, u.st.UndoAdmin)
	}
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	v := cat.For(i18n.Sie)
	rows, unknown := u.st.Progress[gui.PageFertig].Rows(v)
	if len(unknown) != 0 {
		t.Errorf("the list has no text for %v", unknown)
	}
	var labels []string
	for _, row := range rows {
		labels = append(labels, row.Label)
		if len(row.Value) != 1 || strings.Contains(row.Value[0].Text, "eingerichtet") || strings.Contains(row.Value[0].Text, "eingeschaltet") {
			t.Errorf("the list of what goes says of %s: %+v", row.Label, row.Value)
		}
	}
	for _, id := range []string{rowSupport, "node", rowLongPaths} {
		name, _ := v.RowLabel(id)
		if name == "" || !slices.Contains(labels, name) {
			t.Errorf("the list %v does not name %s (%q)", labels, id, name)
		}
	}
	r.runs = nil
	if _, err := f.Act(ctx(t), gui.ActRueckgaengigJa, "", u); err != nil {
		t.Fatal(err)
	}
	want := elevate.Plan{
		{Step: support.RemoveStep, Args: map[string]string{}},
		{Step: planToolchain, Args: map[string]string{"Only": strings.Join(elevate.MachinePackages, ","), elevate.UninstallArg: "true"}},
		{Step: planPrepare, Args: map[string]string{elevate.UninstallArg: "true"}},
	}
	if runs := m.runs(); len(runs) != 1 || !reflect.DeepEqual(runs[0], want) {
		t.Fatalf("the revert's elevated runs %+v, want %+v", runs, want)
	}
	allowListed(t, want)
	modes := r.modes()
	if i := slices.Index(modes, "20u"); i < 0 || at != i {
		t.Errorf("the machine part ran after %d of her steps %v, want right before her step 20", at, modes)
	}
	if got := stagesOf(t, state); u.st.Undo != "fertig" || len(got) != 0 { // her consent's mark went too
		t.Errorf("after the revert: undo %q, stages %v", u.st.Undo, got)
	}
	// The prompt cancelled: her steps are reverted, the machine part is not, the marks stay, the page names it.
	markAll()
	m2 := &fakeElevated{answer: answerWith(elevate.ErrCancelled)}
	f2 := &FertigStage{Steps: &fakeRunner{}, Setup: setup, Machine: m2, DataDir: func() (string, error) { return data, nil }}
	u2 := newLineUpdater()
	u2.st.Consent.Support = gui.SupportOnRequest
	if _, err := f2.Act(ctx(t), gui.ActRueckgaengigJa, "", u2); err != nil {
		t.Fatal(err)
	}
	if u2.st.Undo != "teilweise" || len(u2.st.UndoFailed) != 3 || len(stagesOf(t, state)) != len(AfterConsent)+1 {
		t.Errorf("cancelled: undo %q, left %+v, stages %v", u2.st.Undo, u2.st.UndoFailed, stagesOf(t, state))
	}
	// Machine steps that ran and failed: the page names what is left as the list did, and her own steps 20 and 10, which
	// went through and left git where it was, are not taken for them. Tailscale went; Node.js did not.
	for name, c := range map[string]struct {
		failed []string
		gone   []string
		want   []gui.UndoPart
	}{
		"the support removal": {[]string{support.RemoveStep}, nil, []gui.UndoPart{{Step: support.RemoveStep, Row: rowSupport}}},
		"one of two programs": {[]string{planToolchain}, []string{"tailscale"}, []gui.UndoPart{{Step: planToolchain, Row: "node"}}},
		"all of it": {[]string{support.RemoveStep, planToolchain, planPrepare}, nil, []gui.UndoPart{{Step: support.RemoveStep, Row: rowSupport},
			{Step: planToolchain, Row: "node"}, {Step: planToolchain, Row: "tailscale"}, {Step: planPrepare, Row: rowLongPaths}}},
	} {
		two := t.TempDir()
		writeMachineRecord(t, two, `{"version":1,"prepare":{"longPathsBefore":0},"toolchainInstalled":["OpenJS.NodeJS.LTS","Tailscale.Tailscale"]}`)
		mf := &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) {
			res := resultOf(p, c.failed...)
			for i := range res.Steps {
				res.Steps[i].Lines = nil
				if res.Steps[i].Step == planToolchain {
					for _, id := range c.gone {
						res.Steps[i].Lines = append(res.Steps[i].Lines, engine.Line{V: 1, Step: planToolchain, Kind: "change", ID: id, TextKey: "engine.20.deinstalliert"})
					}
				}
			}
			return res, nil
		}}
		mine := &fakeRunner{out: map[string][]string{"20uw": {js("20", "plan", "gh", "engine.20.deinstallieren", nil), js("20", "plan", "git", "engine.20.deinstallieren", nil)}, "20u": {js("20", "change", "gh", "engine.20.deinstalliert", nil)}}}
		ff := &FertigStage{Steps: mine, Setup: setup, Machine: mf, DataDir: func() (string, error) { return two, nil }}
		uf := newLineUpdater()
		for _, act := range []string{gui.ActRueckgaengig, gui.ActRueckgaengigJa} {
			if _, err := ff.Act(ctx(t), act, "", uf); err != nil {
				t.Fatal(err)
			}
		}
		if uf.st.Undo != "teilweise" || !slices.Equal(uf.st.UndoFailed, c.want) {
			t.Errorf("%s failed: undo %q, left %+v, want %+v", name, uf.st.Undo, uf.st.UndoFailed, c.want)
		}
		if r, err := setupstate.Read(state); err != nil || r.Undo == nil {
			t.Errorf("%s failed: the undo counts as finished (%v)", name, err)
		}
	}
	// No machine record and no support on this PC, which she did choose: she removed it on page 9, or it was never set up.
	// No elevated run, no admin note.
	there = false
	m3 := &fakeElevated{}
	f3 := &FertigStage{Steps: &fakeRunner{}, Setup: setup, Machine: m3, DataDir: func() (string, error) { return t.TempDir(), nil }}
	u3 := newLineUpdater()
	u3.st.Consent.Support = gui.SupportOnRequest
	if _, err := f3.Act(ctx(t), gui.ActRueckgaengigJa, "", u3); err != nil {
		t.Fatal(err)
	}
	if len(m3.runs()) != 0 || u3.st.UndoAdmin {
		t.Errorf("nothing of the machine: %d runs, admin %v", len(m3.runs()), u3.st.UndoAdmin)
	}
}

// A step that needs her programs was not reverted: Claude Code was open, so jules-local stayed. Then her programs and what
// step 10 set stay too, in both parts, since the next undo needs them; support access goes all the same. The page names
// what is left and offers another try, and that one takes the rest. A program that did not go holds nothing back.
func TestUndoKeepsHerProgramsForTheNextTry(t *testing.T) {
	list := map[string][]string{"45uw": {js("45", "plan", "jules-local", "engine.45.installieren", nil)},
		"20uw": {js("20", "plan", "uv", "engine.20.deinstallieren", nil)}}
	remove := elevate.Entry{Step: support.RemoveStep, Args: map[string]string{}}
	programs := elevate.Plan{
		{Step: planToolchain, Args: map[string]string{"Only": strings.Join(elevate.MachinePackages, ","), elevate.UninstallArg: "true"}},
		{Step: planPrepare, Args: map[string]string{elevate.UninstallArg: "true"}},
	}
	all := []string{"70u", "60u", "50u", "45u", "40u", "30u", "20u", "10u"}
	for _, c := range []struct {
		name  string
		first *fakeRunner
		again bool
		ran   []string
		plan  elevate.Plan
		left  []gui.UndoPart
	}{
		{"jules-local stays", &fakeRunner{exit: map[string]int{"45u": 1}}, true, all[:6], elevate.Plan{remove},
			[]gui.UndoPart{{Step: "45", Row: "jules-local"}, {Step: "20", Row: "uv"}, {Step: "20", Row: "node"}, {Step: "10", Row: rowLongPaths}}},
		{"the last step before her programs did not start", &fakeRunner{fail: map[string]error{"30u": errors.New("no such file")}}, true, all[:6], elevate.Plan{remove},
			[]gui.UndoPart{{Step: "30"}, {Step: "20", Row: "uv"}, {Step: "20", Row: "node"}, {Step: "10", Row: rowLongPaths}}},
		{"one of her programs stays", &fakeRunner{exit: map[string]int{"20u": 1}}, false, all, append(elevate.Plan{remove}, programs...),
			[]gui.UndoPart{{Step: "20", Row: "uv"}}},
	} {
		setup, _, record := undoRecord(t)
		there := true
		setup.SupportThere = func() (bool, error) { return there, nil }
		data := t.TempDir()
		writeMachineRecord(t, data, `{"version":1,"prepare":{"longPathsBefore":0},"toolchainInstalled":["OpenJS.NodeJS.LTS"]}`)
		m := &fakeElevated{onRun: func() { there = false }}
		c.first.out = list
		f := &FertigStage{Steps: c.first, Setup: setup, Machine: m, DataDir: func() (string, error) { return data, nil }}
		u := newLineUpdater()
		undo := func(r *fakeRunner) []string {
			t.Helper()
			f.Steps = r
			if _, err := f.Act(ctx(t), gui.ActRueckgaengig, "", u); err != nil || u.st.Undo != "liste" {
				t.Fatalf("%s: the list: %v, undo %q", c.name, err, u.st.Undo)
			}
			r.runs = nil
			if _, err := f.Act(ctx(t), gui.ActRueckgaengigJa, "", u); err != nil {
				t.Fatal(err)
			}
			return r.modes()
		}
		ran := undo(c.first)
		left := func(p gui.UndoPart) bool { return slices.Contains(u.st.UndoFailed, p) }
		if !slices.Equal(ran, c.ran) || len(m.runs()) != 1 || !reflect.DeepEqual(m.runs()[0], c.plan) {
			t.Errorf("%s: ran %v and as administrator %+v, want %v and %+v", c.name, ran, m.runs(), c.ran, c.plan)
		}
		if u.st.Undo != "teilweise" || u.st.UndoAgain != c.again || !u.st.UndoOpen || record().Undo == nil || len(u.st.UndoFailed) != len(c.left) || slices.ContainsFunc(c.left, func(p gui.UndoPart) bool { return !left(p) }) {
			t.Errorf("%s: undo %q, another try %v, open %v, left %+v; want %v and %+v", c.name, u.st.Undo, u.st.UndoAgain, u.st.UndoOpen, u.st.UndoFailed, c.again, c.left)
		}
		if !c.again {
			continue
		}
		if ran = undo(&fakeRunner{out: list}); !slices.Equal(ran, all) || len(m.runs()) != 2 || !reflect.DeepEqual(m.runs()[1], programs) {
			t.Errorf("%s, the next try: ran %v and as administrator %+v, want %v and then %+v", c.name, ran, m.runs(), all, programs)
		}
		if u.st.Undo != "fertig" || u.st.UndoAgain || record().Undo != nil || record().Consent != nil {
			t.Errorf("%s, the next try: undo %q, another try %v, record %+v; want it finished", c.name, u.st.Undo, u.st.UndoAgain, record())
		}
	}
}

// The texts the machine part names are in the catalog, with the placeholders the stages give.
func TestMachineTextsInCatalog(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []i18n.Key{noteAdminFehler, noteAdminWorking, noteAdminBusy, textRemoved, textReset, noteSupportFailed, noteSupportFailedClean, noteSupportRemoveFailed, noteSupportRemoveNo,
		"programme." + rowSupport + ".name"} {
		if !cat.Has(k) {
			t.Errorf("%s is not in the catalog", k)
		} else if got := cat.Placeholders(k); len(got) != 0 {
			t.Errorf("%s needs %v, the stage gives none", k, got)
		}
	}
}
