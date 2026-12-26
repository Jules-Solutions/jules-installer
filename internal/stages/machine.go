package stages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// Elevated is the machine part (flow.md 5c, 9 and 10; contracts.md section 1): one plan, one admin prompt, and the
// elevated phase `jules-installer.exe --elevated <plan>` behind t25's trust boundary (internal/elevate).
type Elevated interface {
	// Run writes p, starts the elevated phase with the one admin prompt, waits for it and reads the result this run
	// wrote. It returns elevate.ErrCancelled when she, or the administrator, said no at the prompt; ErrNoResult when
	// the run left no result of its own; ErrPlanRefused, with the result, when the plan was refused before its first
	// step.
	Run(ctx context.Context, p elevate.Plan) (elevate.Result, error)
	// Settle returns once no elevated run is at work any more: closing her window does not end one, so an earlier
	// start's may go on. It calls waiting once if it has to wait. What the stages read of the PC before that is on its
	// way to being something else.
	Settle(ctx context.Context, waiting func()) error
}

// An elevated run of an earlier start is still at work: the page waits for it, or it has given up waiting.
const (
	noteAdminWorking = i18n.Key("common.admin_arbeitet")
	noteAdminBusy    = i18n.Key("common.admin_belegt")
)

// awaitAdmin waits for an earlier start's elevated run, and the page says so meanwhile. m may be nil.
func awaitAdmin(ctx context.Context, m Elevated, page gui.PageID, u PageUpdater, log Logf) error {
	_, err := awaitedAdmin(ctx, m, page, u, log)
	return err
}

// runElevated is m.Run for a page: when another elevated run turns out to be at work, it waits for that one and tries
// once more. Where there is nothing to wait for it does not try again: that would only be a second prompt.
func runElevated(ctx context.Context, m Elevated, p elevate.Plan, page gui.PageID, u PageUpdater, log Logf) (elevate.Result, error) {
	res, err := m.Run(ctx, p)
	if !errors.Is(err, elevate.ErrRunning) {
		return res, err
	}
	waited, werr := awaitedAdmin(ctx, m, page, u, log)
	if werr != nil || !waited {
		return res, errors.Join(err, werr)
	}
	return m.Run(ctx, p)
}

// awaitedAdmin is awaitAdmin, and reports whether it had to wait.
func awaitedAdmin(ctx context.Context, m Elevated, page gui.PageID, u PageUpdater, log Logf) (waited bool, err error) {
	if m == nil {
		return false, nil
	}
	err = m.Settle(ctx, func() {
		waited = true
		log.printf("admin part: an earlier run is still at work; waiting for it")
		u.Update(func(st *gui.State) { st.Notes[page] = gui.T(noteAdminWorking) })
		u.Phase(gui.PhaseRunning)
	})
	if waited {
		u.Update(func(st *gui.State) { delete(st.Notes, page) })
	}
	return waited, err
}

// ErrNoResult: the elevated phase ended without a result of this run. It did not start, it could not write one, or
// the result file there is an earlier run's of the same plan (the run id is the plan's hash). Nothing of its steps
// is known.
var ErrNoResult = errors.New("stages: the admin part left no result of this run")

// ErrPlanRefused: the elevated phase refused the plan before its first step; the result names the entry and why.
var ErrPlanRefused = errors.New("stages: the admin part refused the plan")

// resultSkew is how far a result's start may lie before the launch and still be this run's: the elevated phase reads
// the same clock a moment later (support's removal client allows the same).
const resultSkew = 2 * time.Second

// PlanDir is where the user phase writes plan.json: %LOCALAPPDATA%\JulesSolutions\installer\elevate, her own folder.
// The elevated phase reads a plan only through its own path, so a plan reached through a junction, a SUBST drive or
// a redirected folder is refused (review of jules-installer#13, r2 finding 4).
func PlanDir() (string, error) {
	base, err := InstallerDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "elevate"), nil
}

// Relaunch is Elevated on her PC: plan.json in PlanDir, `--elevated <plan>` started with runas (elevate.Relaunch),
// and the result read from %ProgramData%\Jules Solutions\runs only after an exit of 0, 1 or 2, and only when it
// started with this launch: a repeated plan has the same run id, and an exit 3 writes no result, so the file there
// may be an earlier run's (review of jules-installer#13, finding 6).
type Relaunch struct {
	Dir        func() (string, error)                                  // the plan's folder; nil: PlanDir
	Start      func(ctx context.Context, planPath string) (int, error) // nil: elevate.Relaunch
	DataDir    func() (string, error)                                  // nil: elevate.DefaultDataDir
	ReadResult func(dataDir, runID string) (elevate.Result, error)     // nil: elevate.ReadResult
	Now        func() time.Time                                        // nil: time.Now
	Wait       func(ctx context.Context, waiting func()) error         // nil: elevate.Wait
	Log        Logf
}

var _ Elevated = (*Relaunch)(nil)

// Settle implements Elevated.
func (r *Relaunch) Settle(ctx context.Context, waiting func()) error {
	if r.Wait != nil {
		return r.Wait(ctx, waiting)
	}
	return elevate.Wait(ctx, waiting)
}

// Run implements Elevated.
func (r *Relaunch) Run(ctx context.Context, p elevate.Plan) (elevate.Result, error) {
	dirf, start, dataDir, read, now := r.Dir, r.Start, r.DataDir, r.ReadResult, r.Now
	if dirf == nil {
		dirf = PlanDir
	}
	if start == nil {
		start = elevate.Relaunch
	}
	if dataDir == nil {
		dataDir = elevate.DefaultDataDir
	}
	if read == nil {
		read = elevate.ReadResult
	}
	if now == nil {
		now = time.Now
	}
	dir, err := dirf()
	if err != nil {
		return elevate.Result{}, err
	}
	path, runID, err := elevate.WritePlan(dir, p)
	if err != nil {
		return elevate.Result{}, err
	}
	r.Log.printf("admin part: plan %s, run %s: %s", path, runID, planSteps(p))
	launched := now().UTC()
	code, err := start(ctx, path)
	if err != nil {
		if errors.Is(err, elevate.ErrCancelled) {
			r.Log.printf("admin part: the prompt was cancelled; nothing ran")
		}
		return elevate.Result{}, err
	}
	r.Log.printf("admin part: ended with exit %d", code)
	switch code {
	case elevate.ExitOK, elevate.ExitStepError, elevate.ExitRefused:
	default:
		return elevate.Result{}, fmt.Errorf("%w: exit %d", ErrNoResult, code)
	}
	data, err := dataDir()
	if err != nil {
		return elevate.Result{}, err
	}
	res, err := read(data, runID)
	if err != nil {
		return elevate.Result{}, fmt.Errorf("%w: exit %d: %v", ErrNoResult, code, err)
	}
	if res.Started.Before(launched.Add(-resultSkew)) {
		return elevate.Result{}, fmt.Errorf("%w: exit %d, and the result of run %s started %s, before this launch (%s)",
			ErrNoResult, code, runID, res.Started.Format(time.RFC3339), launched.Format(time.RFC3339))
	}
	if res.Refused != nil {
		return res, fmt.Errorf("%w: %s", ErrPlanRefused, res.Refused.Error())
	}
	if code == elevate.ExitRefused {
		return res, fmt.Errorf("%w: exit %d, and the result names no refusal", ErrPlanRefused, code)
	}
	return res, nil
}

// planSteps names a plan's steps for the log.
func planSteps(p elevate.Plan) string {
	s := make([]string, len(p))
	for i, e := range p {
		s[i] = e.Step
	}
	return strings.Join(s, ", ")
}

// The engine's machine-scope steps as the plan names them.
const (
	planPreflight = "00"
	planPrepare   = "10"
	planToolchain = "20"
)

// rowLongPaths is step 10's row for long paths (HKLM), which waits for the elevated phase.
const rowLongPaths = "langpfade"

// machinePlan is the elevated phase's plan for the rows steps 10 and 20 left to the machine scope, in the order of
// the setup: step 10 for long paths, step 20 for the machine-wide packages, then the support setup (sup, when it
// goes in). An empty plan is refused, so a run only for the program's copy in %ProgramFiles% gets step 00, which
// writes the machine's record and changes nothing else. rest are the rows no machine step does: they stay missing.
func machinePlan(rows []string, sup *elevate.Entry) (p elevate.Plan, rest []string) {
	long := false
	want := map[string]bool{}
	for _, r := range rows {
		switch {
		case r == rowLongPaths:
			long = true
		case slices.Contains(elevate.MachinePackages, r):
			want[r] = true
		default:
			rest = append(rest, r)
		}
	}
	if long {
		p = append(p, elevate.Entry{Step: planPrepare, Args: map[string]string{}})
	}
	var pkgs []string
	for _, m := range elevate.MachinePackages {
		if want[m] {
			pkgs = append(pkgs, m)
		}
	}
	if len(pkgs) > 0 {
		p = append(p, elevate.Entry{Step: planToolchain, Args: map[string]string{"Only": strings.Join(pkgs, ",")}})
	}
	if sup != nil {
		p = append(p, *sup)
	}
	if len(p) == 0 {
		p = append(p, elevate.Entry{Step: planPreflight, Args: map[string]string{}})
	}
	return p, rest
}

// errModeNotOffered: she chose a support mode this build cannot set up (support.Offered).
var errModeNotOffered = errors.New("stages: this build does not set up that support mode")

// supportEntry is the support setup's plan entry for her choice on page 4, or why it cannot go in: this build
// carries no support key (support.Available), or it does not offer the mode. addr is her form of address, for the
// gate's window and helper.
func supportEntry(mode, pc string, addr i18n.Address, available func() error) (*elevate.Entry, error) {
	if available == nil {
		available = support.Available
	}
	if err := available(); err != nil {
		return nil, err
	}
	if !slices.Contains(support.Offered, gate.Mode(mode)) {
		return nil, fmt.Errorf("%w: %q", errModeNotOffered, mode)
	}
	args := map[string]string{support.ArgMode: mode, support.ArgPC: pc}
	if addr != "" {
		args[support.ArgAddress] = string(addr)
	}
	return &elevate.Entry{Step: support.SetupStep, Args: args}, nil
}

// What an elevated run did for page 9.
const (
	supportSetUp   = "eingerichtet"
	supportFailed  = "fehlgeschlagen"
	supportRefused = "abgelehnt"    // the setup found something on this PC that stands in its way, and changed nothing
	supportLater   = "spaeter"      // the admin prompt was cancelled
	supportNotHere = "nicht_gebaut" // this build cannot set it up
)

// What page 9 says while an earlier start's elevated run is at work, and of support access that an earlier run left.
const (
	supportWaits    = "wartet"      // the page has not looked yet
	supportUnwanted = "abgewaehlt"  // it is there, and she chose «nicht einrichten»
	supportEarlier  = "von_frueher" // it is there, as it was: this run did not set it up anew
)

// MachineOutcome carries what page 5's elevated run did for the support setup to page 9, within one run of the
// program. Page 9 takes it once: a resumed run, or «Nochmals versuchen» on page 9, has none, and page 9 then runs
// the support setup in an elevated run of its own.
type MachineOutcome struct {
	mu      sync.Mutex
	support string
	why     gui.Text // for supportRefused: what stands in the way
}

func (o *MachineOutcome) setSupport(s string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.support = s
	o.mu.Unlock()
}

// setResult is setSupport from the elevated run's result.
func (o *MachineOutcome) setResult(res elevate.Result) {
	s, why := supportResult(res)
	o.setSupport(s)
	if o != nil {
		o.mu.Lock()
		o.why = why
		o.mu.Unlock()
	}
}

// reason is why the setup was refused, for supportRefused.
func (o *MachineOutcome) reason() gui.Text {
	if o == nil {
		return gui.Text{}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.why
}

func (o *MachineOutcome) takeSupport() string {
	if o == nil {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.support
	o.support = ""
	return s
}

// stepResult is the result of a plan's step.
func stepResult(res elevate.Result, step string) (elevate.StepResult, bool) {
	for _, s := range res.Steps {
		if s.Step == step {
			return s, true
		}
	}
	return elevate.StepResult{}, false
}

// supportResult is what an elevated run did for the support setup: set up, refused, or not finished. A refusal
// comes with its reason, a text of the catalog (support.Refused): what stands in the way on this PC.
func supportResult(res elevate.Result) (string, gui.Text) {
	s, ok := stepResult(res, support.SetupStep)
	if ok && entryDone(s) {
		return supportSetUp, gui.Text{}
	}
	for _, l := range s.Lines {
		if l.Kind == gui.KindMiss && l.ID == support.RefusedRow {
			return supportRefused, gui.Text{Key: i18n.Key(l.TextKey), Vars: l.Args}
		}
	}
	return supportFailed, gui.Text{}
}

// entryDone: the entry ran and reported no failure.
func entryDone(s elevate.StepResult) bool { return s.Exit == 0 && s.Error == "" }

// failedSteps are the plan's steps the result does not report done, in plan order; skip leaves one out.
func failedSteps(p elevate.Plan, res elevate.Result, skip string) []string {
	var out []string
	for _, e := range p {
		if e.Step == skip {
			continue
		}
		if s, ok := stepResult(res, e.Step); !ok || !entryDone(s) {
			out = append(out, e.Step)
		}
	}
	return out
}

// showResult writes every entry's outcome to the log and hands the engine steps' lines to the page as ##JS lines:
// a row of her run (step 20's node, waiting for the admin) becomes the machine's (installed). A Go task's lines
// (the support setup's fourteen parts) go to the log only.
func showResult(res elevate.Result, line func(string), log Logf) {
	for _, s := range res.Steps {
		msg := fmt.Sprintf("admin part: step %s: exit %d", s.Step, s.Exit)
		if s.Error != "" {
			msg += ": " + s.Error
		}
		if s.Malformed > 0 {
			msg += fmt.Sprintf(" (%d malformed lines)", s.Malformed)
		}
		log.printf("%s", msg)
		for _, l := range s.Lines {
			b, err := json.Marshal(l)
			if err != nil {
				continue
			}
			raw := "##JS " + string(b)
			if (s.Step == planPrepare || s.Step == planToolchain) && line != nil {
				line(raw)
				continue
			}
			log.printf("admin part: %s", raw)
		}
	}
}

// pcKind is the support setup's pc argument (support-gate.md, setup 2): support.PCManaged on a PC a company
// manages, where jules-support stays visible on the sign-in screen, else support.PCPrivate. It reads step 00's
// newest record in dir (%LOCALAPPDATA%\JulesSolutions) by step 00's own rule: joined to Entra ID or to a domain
// (dsregcmd), or enrolled with an MDM server. It is private only when both facts say so: without a readable record, or
// with one that dsregcmd gave no answer for, it answers managed, and nothing is hidden.
func pcKind(dir string, read func(string) ([]byte, error), log Logf) string {
	if read == nil {
		read = os.ReadFile
	}
	files, err := filepath.Glob(filepath.Join(dir, "preflight-*.json"))
	if err != nil || len(files) == 0 {
		log.printf("support: no record of step 00 in %s; jules-support stays visible on the sign-in screen", dir)
		return support.PCManaged
	}
	sort.Strings(files) // preflight-<yyyyMMdd-HHmmss>.json: the newest sorts last
	b, err := read(files[len(files)-1])
	if err != nil {
		log.printf("support: step 00's record: %v; jules-support stays visible on the sign-in screen", err)
		return support.PCManaged
	}
	var facts map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &facts); err != nil {
		log.printf("support: step 00's record %s: %v; jules-support stays visible on the sign-in screen", files[len(files)-1], err)
		return support.PCManaged
	}
	str := func(k string) string { s, _ := facts[k].(string); return s }
	if strings.EqualFold(str("AzureAdJoined"), "NO") && strings.EqualFold(str("DomainJoined"), "NO") &&
		!strings.Contains(strings.ToLower(str("mdm")), "ms dm server") {
		return support.PCPrivate
	}
	return support.PCManaged
}

// preflightDir is where step 00 writes its record: %LOCALAPPDATA%\JulesSolutions.
func preflightDir() (string, error) {
	base, err := InstallerDir()
	if err != nil {
		return "", err
	}
	return filepath.Dir(base), nil
}

// defaultPC is pcKind on step 00's folder.
func defaultPC(log Logf) func() string {
	return func() string {
		dir, err := preflightDir()
		if err != nil {
			log.printf("support: %v; jules-support stays visible on the sign-in screen", err)
			return support.PCManaged
		}
		return pcKind(dir, nil, log)
	}
}

// MachineRecordName is the machine phase's state record in %ProgramData%\Jules Solutions\engine (contracts.md
// section 5): she may read it, only the elevated phase writes it.
const MachineRecordName = "setup-state-machine.json"

// machinePackageNames are step 20's machine-wide packages by their winget id (lib/Common.ps1's toolchain table; a
// test compares): the machine record names what step 20 installed by id, the page by row.
var machinePackageNames = map[string]string{"OpenJS.NodeJS.LTS": "node", "Tailscale.Tailscale": "tailscale"}

// machineRecord is what «Rückgängig machen» reads of the machine record: whether step 10 changed long paths, and the
// packages step 20 installed machine-wide.
type machineRecord struct {
	longPaths bool
	packages  []string // winget ids
}

// readMachineRecord reads the machine record under dataDir. A missing file is an empty record: the elevated phase
// has changed nothing that step 10 or 20 reverts.
func readMachineRecord(dataDir string, read func(string) ([]byte, error)) (machineRecord, error) {
	if read == nil {
		read = os.ReadFile
	}
	b, err := read(filepath.Join(dataDir, "engine", MachineRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return machineRecord{}, nil
	}
	if err != nil {
		return machineRecord{}, err
	}
	var raw struct {
		Prepare *struct {
			LongPathsBefore json.RawMessage `json:"longPathsBefore"`
		} `json:"prepare"`
		Toolchain json.RawMessage `json:"toolchainInstalled"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &raw); err != nil {
		return machineRecord{}, fmt.Errorf("the machine record: %w", err)
	}
	var rec machineRecord
	if raw.Prepare != nil {
		v := strings.TrimSpace(string(raw.Prepare.LongPathsBefore))
		rec.longPaths = v != "" && v != "null"
	}
	// Windows PowerShell writes a list of one as a plain string.
	if t := bytes.TrimSpace(raw.Toolchain); len(t) > 0 && string(t) != "null" {
		var list []string
		if err := json.Unmarshal(t, &list); err != nil {
			var one string
			if err := json.Unmarshal(t, &one); err != nil {
				return machineRecord{}, fmt.Errorf("the machine record's toolchainInstalled: %w", err)
			}
			list = []string{one}
		}
		for _, id := range list {
			if id != "" {
				rec.packages = append(rec.packages, id)
			}
		}
	}
	return rec, nil
}

// machineUndoPlan is the elevated phase's plan for «Rückgängig machen», in reverse order of the setup: the support
// removal when support access is on this PC, step 20's machine-wide packages and step 10's long paths when the machine
// record names them. Each entry reverts only what its own record names, so a part never set up is kept as it is.
func machineUndoPlan(rec machineRecord, supportThere bool) elevate.Plan {
	var p elevate.Plan
	if supportThere {
		p = append(p, elevate.Entry{Step: support.RemoveStep, Args: map[string]string{}})
	}
	if len(rec.packages) > 0 {
		p = append(p, elevate.Entry{Step: planToolchain, Args: map[string]string{
			"Only": strings.Join(elevate.MachinePackages, ","), elevate.UninstallArg: "true"}})
	}
	if rec.longPaths {
		p = append(p, elevate.Entry{Step: planPrepare, Args: map[string]string{elevate.UninstallArg: "true"}})
	}
	return p
}

// rowSupport is the row of the support setup on the pages' lists.
const rowSupport = "fernwartung"

// What the undo's list says of the machine's rows. Without a text of its own a planned row reads «wird eingerichtet».
const (
	textRemoved = "engine.20.deinstallieren"
	textReset   = "engine.10.lange_pfade_zurueck"
)

// machineUndoRows are the rows the «Rückgängig machen» list shows for the machine part: what the machine undo plan
// would revert, as the engine's -WhatIf pass would name it.
func machineUndoRows(rec machineRecord, supportThere bool) []gui.EngineEvent {
	var rows []gui.EngineEvent
	if supportThere {
		rows = append(rows, gui.EngineEvent{V: 1, Step: support.RemoveStep, Kind: gui.KindPlan, ID: rowSupport, TextKey: textRemoved})
	}
	for _, id := range rec.packages {
		name := machinePackageNames[id]
		if name == "" {
			name = id
		}
		rows = append(rows, gui.EngineEvent{V: 1, Step: planToolchain, Kind: gui.KindPlan, ID: name,
			TextKey: textRemoved, Args: map[string]string{"id": id}})
	}
	if rec.longPaths {
		rows = append(rows, gui.EngineEvent{V: 1, Step: planPrepare, Kind: gui.KindPlan, ID: rowLongPaths, TextKey: textReset})
	}
	return rows
}
