package stages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// consented writes her consent with a support choice into the state record, with page 4 and the given pages done.
func consented(t *testing.T, s *Setup, choice string, pages ...gui.PageID) {
	t.Helper()
	if err := s.update(func(r *setupstate.Record) {
		r.Consent = setupstate.NewConsent(time.Now(), "cafe01", choice, true)
		for _, p := range append([]gui.PageID{gui.PageAnmelden, gui.PageEinverstanden}, pages...) {
			r.Stages[string(p)] = StageDone
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func recordOf(t *testing.T, s *Setup) setupstate.Record {
	t.Helper()
	r, err := s.record()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Whatever keeps the administrator's part of page 5 from finishing, her run is no dead end: the page says what is
// missing and offers to try again, and «Später mit Administrator» leaves the part waiting and lets her go on. A later
// start comes back to it.
func TestAdminFailureIsNoDeadEnd(t *testing.T) {
	policy := errors.New("ShellExecuteEx: this program is blocked by group policy")
	for name, c := range map[string]struct {
		answer  func(p elevate.Plan) (elevate.Result, error)
		missing []string
	}{
		"a policy forbids the prompt": {answerWith(policy), []string{rowLongPaths, "node", rowSupport}},
		"no result":                   {answerWith(ErrNoResult), []string{rowLongPaths, "node", rowSupport}},
		"the plan is refused":         {answerWith(ErrPlanRefused), []string{rowLongPaths, "node", rowSupport}},
		"Node.js does not install":    {func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, planToolchain), nil }, []string{"node"}},
		"long paths do not go on":     {func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, planPrepare), nil }, []string{rowLongPaths}},
	} {
		p, u, _ := programmeWithMachine(t, &fakeElevated{answer: c.answer}, her5b)
		consented(t, p.Setup, gui.SupportOnRequest)
		if err := p.Setup.Mark(gui.PageProgramme, StagePartial); err != nil { // as the driver marks it before Enter
			t.Fatal(err)
		}
		if _, err := p.Enter(ctx(t), u); err == nil {
			t.Fatalf("%s: page 5 is done", name)
		}
		if st := u.st.Programmes; !st.AdminFailed || !slices.Equal(st.Missing, c.missing) || u.st.Notes[gui.PageProgramme].Key != noteAdminFehler {
			t.Errorf("%s: the page says %+v, note %+v; want the failure, and %v missing", name, st, u.st.Notes[gui.PageProgramme], c.missing)
		}
		if w, err := Resume(recordOf(t, p.Setup), "", "cafe01", false); err != nil || w.Page != gui.PageProgramme {
			t.Errorf("%s: closed here, a start goes on at %+v, %v", name, w, err)
		}
		if handled, err := p.Act(ctx(t), gui.ActSpaeter, "", u); !handled || err != nil {
			t.Fatal(handled, err)
		}
		_, note := u.st.Notes[gui.PageProgramme]
		if u.last() != gui.PhaseDone || u.st.Programmes.AdminFailed || !u.st.Programmes.AdminCancelled || note || recordOf(t, p.Setup).Stages[string(gui.PageProgramme)] != StageWaiting {
			t.Errorf("%s, later: phase %q, %+v, note left %v, marks %v", name, u.last(), u.st.Programmes, note, recordOf(t, p.Setup).Stages)
		}
		if w, err := Resume(recordOf(t, p.Setup), "", "cafe01", false); err != nil || w.Page != gui.PageJulesLocal {
			t.Errorf("%s, later: a start goes on at %+v, %v; want the next page first", name, w, err)
		}
	}
	// «Später» means nothing while no part has failed: the click changes neither the page nor its mark.
	p, u, _ := programmeWithMachine(t, &fakeElevated{}, her5b)
	if _, err := p.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	n := len(u.phases)
	if _, err := p.Act(ctx(t), gui.ActSpaeter, "", u); err != nil || len(u.phases) != n || u.st.Programmes.AdminCancelled {
		t.Errorf("«Später» on a page that is done: %v, phases %v", err, u.phases)
	}
}

// Page 9 and support access that an earlier run left: the page never says that nothing is set up while it is there, and
// offers to remove it, whatever she chose and whatever became of this run's setup. The other way round, without it, the
// page says what it said before.
func TestSupportFromAnEarlierRun(t *testing.T) {
	for _, c := range []struct {
		name   string
		choice string
		page5  string // page 5's outcome; empty: a run of page 9's own
		answer func(p elevate.Plan) (elevate.Result, error)
		noKey  bool
		there  string // the page's state with an earlier run's support access
		mark   string
		absent string // and without
		amark  string
	}{
		{"she chose none", gui.SupportNone, "", nil, false, supportUnwanted, StageDone, "nicht_gewaehlt", StageDone},
		{"this build cannot", gui.SupportOnRequest, "", nil, true, supportEarlier, StageDone, supportNotHere, StageWaiting},
		{"no at page 5's prompt", gui.SupportOnRequest, supportLater, nil, false, supportEarlier, StageWaiting, supportLater, StageWaiting},
		{"no at its own prompt", gui.SupportOnRequest, "", answerWith(elevate.ErrCancelled), false, supportEarlier, StageWaiting, supportLater, StageWaiting},
		{"something in the way, on page 5", gui.SupportOnRequest, supportRefused, nil, false, supportEarlier, StageWaiting, supportRefused, StageWaiting},
		{"something in the way, on its own", gui.SupportOnRequest, "",
			func(p elevate.Plan) (elevate.Result, error) { return refusedFor(p, "firewall_aus"), nil }, false, supportEarlier, StageWaiting, supportRefused, StageWaiting},
		{"set up", gui.SupportOnRequest, "", nil, false, supportSetUp, StageDone, supportSetUp, StageDone},
	} {
		for _, there := range []bool{true, false} {
			s, u, _ := supportStage(t, &fakeElevated{answer: c.answer})
			s.Setup.SupportThere = func() (bool, error) { return there, nil }
			u.st.Consent.Support = c.choice
			if c.noKey {
				s.Available = func() error { return support.ErrNoSupportKey }
			}
			switch c.page5 {
			case supportRefused:
				s.Outcome.setResult(refusedFor(elevate.Plan{{Step: support.SetupStep}}, "firewall_aus"))
			case "":
			default:
				s.Outcome.setSupport(c.page5)
			}
			mark, err := s.Enter(ctx(t), u)
			want, wmark := c.absent, c.amark
			if there {
				want, wmark = c.there, c.mark
			}
			if err != nil || mark != wmark || u.st.Support.Step != want || u.st.SupportThere != there {
				t.Errorf("%s, there %v: %q %v, step %q, state says there %v; want %q, step %q", c.name, there, mark, err, u.st.Support.Step, u.st.SupportThere, wmark, want)
			}
		}
	}
	// A setup that failed says whether it left something; and where the PC does not answer, her choice stands in.
	for _, c := range []struct {
		look func() (bool, error)
		note any
	}{
		{func() (bool, error) { return true, nil }, noteSupportFailed},
		{func() (bool, error) { return false, nil }, noteSupportFailedClean},
		{func() (bool, error) { return false, errors.New("access denied") }, noteSupportFailed},
	} {
		s, u, _ := supportStage(t, &fakeElevated{answer: func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, support.SetupStep), nil }})
		s.Setup.SupportThere = c.look
		if _, err := s.Enter(ctx(t), u); !errors.Is(err, ErrSupportFailed) || u.st.Notes[gui.PageFernwartung].Key != c.note {
			t.Errorf("failed: %v, note %+v, want %v", err, u.st.Notes[gui.PageFernwartung], c.note)
		}
		// And it does not hold her up.
		if handled, err := s.Act(ctx(t), gui.ActSpaeter, "", u); !handled || err != nil || u.last() != gui.PhaseDone || u.st.Support.Step != supportFailed {
			t.Errorf("failed, later: %v %v, phase %q, step %q", handled, err, u.last(), u.st.Support.Step)
		}
	}
	s, u, _ := supportStage(t, &fakeElevated{})
	n := len(u.phases)
	if _, err := s.Act(ctx(t), gui.ActSpaeter, "", u); err != nil || len(u.phases) != n {
		t.Errorf("«Später» on a page that did not fail: %v, phases %v", err, u.phases)
	}
}

// «Fernwartung entfernen» is her last word: her choice in the record is «nicht» from then on, so a start that comes past
// page 5 for another part sets nothing up again. A removal that left a part brings the next start back to page 9; a
// removal she cancelled changes nothing.
func TestRemovalIsRemembered(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(p elevate.Plan) (elevate.Result, error)
		left   bool
		choice string
		page   gui.PageID // where a start goes on once page 5 is done
		mark   string
	}{
		{"removed", nil, false, gui.SupportNone, "", StageDone},
		{"a part is left", func(p elevate.Plan) (elevate.Result, error) { return resultOf(p, support.RemoveStep), nil }, true, gui.SupportNone, gui.PageFernwartung, StagePartial},
		{"cancelled", answerWith(elevate.ErrCancelled), true, gui.SupportOnRequest, "", StageDone},
	} {
		s, u, _ := supportStage(t, &fakeElevated{answer: c.answer})
		there := true
		u.st.SupportThere = there // the page has looked before it offers the removal
		s.Setup.SupportThere = func() (bool, error) { return there, nil }
		consented(t, s.Setup, gui.SupportOnRequest, AfterConsent...)
		if err := s.Setup.Mark(gui.PageProgramme, StageWaiting); err != nil { // Node.js still waits for an administrator
			t.Fatal(err)
		}
		s.Machine.(*fakeElevated).onRun = func() {
			there = c.left
			// Closing her window now would not end the removal: what a start finds meanwhile is already her new choice.
			if r := recordOf(t, s.Setup); r.Consent.Support != gui.SupportNone || r.Stages[string(gui.PageFernwartung)] != StagePartial {
				t.Errorf("%s: while the removal runs the record says %q, mark %q", c.name, r.Consent.Support, r.Stages[string(gui.PageFernwartung)])
			}
		}
		if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil {
			t.Fatal(err)
		}
		rec := recordOf(t, s.Setup)
		if rec.Consent.Support != c.choice || u.st.Consent.Support != c.choice || rec.Stages[string(gui.PageFernwartung)] != c.mark || u.st.SupportThere != c.left {
			t.Errorf("%s: the record says %q, the page %q, mark %q, there %v; want %q, mark %q", c.name, rec.Consent.Support, u.st.Consent.Support,
				rec.Stages[string(gui.PageFernwartung)], u.st.SupportThere, c.choice, c.mark)
		}
		// The next start comes past page 5: is the support setup in its plan?
		m := &fakeElevated{}
		p, up, _ := programmeWithMachine(t, m, her5b)
		up.st.Consent.Support = rec.Consent.Support
		if _, err := p.Enter(ctx(t), up); err != nil {
			t.Fatal(err)
		}
		again := slices.ContainsFunc(m.runs()[0], func(e elevate.Entry) bool { return e.Step == support.SetupStep })
		if again != (c.choice != gui.SupportNone) {
			t.Errorf("%s: the next start sets support up: %v", c.name, again)
		}
		rec.Stages[string(gui.PageProgramme)] = StageDone
		if w, err := Resume(rec, "", "cafe01", c.left); err != nil || w.Page != c.page {
			t.Errorf("%s: a later start goes on at %+v, %v; want %q", c.name, w, err, c.page)
		}
	}
}

// runnerFunc names each step to on before it runs.
type runnerFunc struct {
	Runner
	on func(s Step)
}

func (r runnerFunc) RunStep(ctx context.Context, s Step, line func(string)) (int, string, error) {
	r.on(s)
	return r.Runner.RunStep(ctx, s, line)
}

// Closing her window does not end an elevated run. The next start waits for it before it looks at anything the run may
// still change, and says so; then it goes on as if it had come later.
func TestStagesWaitForARunAtWork(t *testing.T) {
	var busy atomic.Bool
	busy.Store(true)
	var saw []string // what happened while the run was at work
	run := func() bool { return busy.Load() }
	release := func(u *lineUpdater, page gui.PageID) (stop func()) {
		over, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-over: // the stage ended without saying that it waits
					return
				default:
				}
				var note gui.Text
				u.Read(func(st *gui.State) { note = st.Notes[page] })
				if note.Key == noteAdminWorking {
					busy.Store(false)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		return func() { close(over); <-done }
	}
	look := func() (bool, error) {
		if busy.Load() {
			saw = append(saw, "the PC was asked for support access")
		}
		return true, nil
	}

	// Page 5: neither her programs nor the PC are looked at before.
	m := &fakeElevated{atWork: run}
	p, u, _ := programmeWithMachine(t, m, her5b)
	p.Setup.SupportThere = look
	inner := p.Steps.(*fakeRunner)
	p.Steps = runnerFunc{inner, func(s Step) {
		if busy.Load() && !slices.Contains(s.Args, "-Only") { // 5a installs 1Password in her own scope
			saw = append(saw, "step "+s.ID)
		}
	}}
	stop := release(u, gui.PageProgramme)
	mark, err := p.Enter(ctx(t), u)
	stop()
	if err != nil || mark != StageDone || m.waits != 1 || len(saw) != 0 || len(u.st.Notes) != 0 {
		t.Errorf("page 5: %q %v, waited %d times, and before: %v; notes left %v", mark, err, m.waits, saw, u.st.Notes)
	}

	// Page 9.
	busy.Store(true)
	saw = nil
	m = &fakeElevated{atWork: run}
	s, u, _ := supportStage(t, m)
	s.Setup.SupportThere = look
	m.onRun = func() {
		if busy.Load() {
			saw = append(saw, "a second run")
		}
	}
	stop = release(u, gui.PageFernwartung)
	mark, err = s.Enter(ctx(t), u)
	stop()
	if err != nil || mark != StageDone || m.waits != 1 || len(saw) != 0 || len(u.st.Notes) != 0 {
		t.Errorf("page 9: %q %v, waited %d times, and before: %v; notes left %v", mark, err, m.waits, saw, u.st.Notes)
	}

	// «Rückgängig machen»: the list is made of what is there once the run has ended.
	busy.Store(true)
	saw = nil
	m = &fakeElevated{atWork: run}
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	setup.SupportThere = look
	f := &FertigStage{Steps: runnerFunc{&fakeRunner{}, func(s Step) {
		if busy.Load() {
			saw = append(saw, "step "+s.ID)
		}
	}}, Setup: setup, Machine: m, DataDir: func() (string, error) { return t.TempDir(), nil }}
	u = newLineUpdater()
	stop = release(u, gui.PageFertig)
	_, err = f.Act(ctx(t), gui.ActRueckgaengig, "", u)
	stop()
	if err != nil || u.st.Undo != "liste" || m.waits != 1 || len(saw) != 0 || len(u.st.Notes) != 0 {
		t.Errorf("undo: %v, %q, waited %d times, and before: %v; notes left %v", err, u.st.Undo, m.waits, saw, u.st.Notes)
	}
}

// Another run took the lock first: the page waits for it and tries once more. Where there is nothing to wait for it does
// not ask for an administrator a second time; it says that another part is at work.
func TestRunElevatedAfterAnotherRun(t *testing.T) {
	plan := elevate.Plan{{Step: planPrepare, Args: map[string]string{}}}
	for _, c := range []struct {
		name  string
		looks int // for how many looks the other run is at work after it took the lock
		runs  int
		err   error
	}{
		{"the other run ends", 3, 2, nil},
		{"nobody sees the other run", 0, 1, elevate.ErrRunning},
	} {
		looks := c.looks
		m := &fakeElevated{atWork: func() bool { looks--; return looks >= 0 }}
		m.answer = func(p elevate.Plan) (elevate.Result, error) {
			if len(m.runs()) == 1 {
				return elevate.Result{}, elevate.ErrRunning
			}
			return resultOf(p), nil
		}
		res, err := runElevated(ctx(t), m, plan, gui.PageProgramme, newLineUpdater(), nil)
		if !errors.Is(err, c.err) || len(m.runs()) != c.runs || (err == nil) != reflect.DeepEqual(res, resultOf(plan)) {
			t.Errorf("%s: %v, %d prompts, %+v; want %v and %d", c.name, err, len(m.runs()), res, c.err, c.runs)
		}
	}
	// The pages say it, in place of "it failed", and nothing of theirs is lost.
	busy := &fakeElevated{answer: answerWith(fmt.Errorf("start: %w", elevate.ErrRunning))}
	p, u, _ := programmeWithMachine(t, busy, her5b)
	if _, err := p.Enter(ctx(t), u); !errors.Is(err, elevate.ErrRunning) || u.st.Notes[gui.PageProgramme].Key != noteAdminBusy {
		t.Errorf("page 5: %v, note %+v", err, u.st.Notes[gui.PageProgramme])
	}
	s, u, _ := supportStage(t, busy)
	if _, err := s.Enter(ctx(t), u); err == nil || u.st.Notes[gui.PageFernwartung].Key != noteAdminBusy {
		t.Errorf("page 9: %v, note %+v", err, u.st.Notes[gui.PageFernwartung])
	}
	s, u, _ = supportStage(t, busy)
	consented(t, s.Setup, gui.SupportOnRequest)
	u.st.Support.Step = supportSetUp
	if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil || u.st.Support.Step != supportSetUp || u.st.Notes[gui.PageFernwartung].Key != noteAdminBusy ||
		recordOf(t, s.Setup).Consent.Support != gui.SupportOnRequest || u.last() != gui.PhaseDone {
		t.Errorf("the removal: %v, step %q, note %+v, her choice %q", err, u.st.Support.Step, u.st.Notes[gui.PageFernwartung], recordOf(t, s.Setup).Consent.Support)
	}
}

// Relaunch hands ErrRunning on as it is, never as a missing result.
func TestRelaunchSaysAnotherRunIsAtWork(t *testing.T) {
	dir := t.TempDir()
	r := &Relaunch{Dir: func() (string, error) { return dir, nil }, DataDir: func() (string, error) { return dir, nil },
		Start: func(context.Context, string) (int, error) { return elevate.ExitRunning, elevate.ErrRunning }}
	if _, err := r.Run(ctx(t), elevate.Plan{{Step: planPrepare, Args: map[string]string{}}}); !errors.Is(err, elevate.ErrRunning) || errors.Is(err, ErrNoResult) {
		t.Errorf("%v, want ErrRunning alone", err)
	}
}

// setsUp: one of m's runs held the support setup.
func setsUp(m *fakeElevated) bool {
	return slices.ContainsFunc(m.runs(), func(p elevate.Plan) bool {
		return slices.ContainsFunc(p, func(e elevate.Entry) bool { return e.Step == support.SetupStep })
	})
}

// Her window in the Start menu notes a removal before it starts. Pages 5 and 9 heed that however far page 9 had come,
// whether the removal has ended or is still at work, and also while her programs install. A removal that was taken back
// changes nothing, and a consent after it counts. The note does not stay: once nothing is there any more the record says
// it itself.
func TestRemovalNotedByTheStartMenu(t *testing.T) {
	note := func(s *Setup) func() error {
		t.Helper()
		path, err := s.statePath()
		if err != nil {
			t.Fatal(err)
		}
		takeBack, err := setupstate.NoteRemoval(path, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return takeBack
	}
	// settled: the note is gone and the record says the same by itself, unless something of it is still on her PC, or the
	// PC does not answer (there).
	settled := func(page, name string, s *Setup, there, setUp bool) {
		t.Helper()
		path, err := s.statePath()
		if err != nil {
			t.Fatal(err)
		}
		var file struct{ Consent struct{ Support string } }
		if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, &file) != nil {
			t.Fatalf("the record: %v", err)
		}
		_, nerr := os.Stat(strings.TrimSuffix(path, ".json") + ".support-removed.json")
		want, noted := gui.SupportOnRequest, false
		switch {
		case !setUp && there:
			noted = true // the note says it alone
		case !setUp:
			want = gui.SupportNone
		}
		if file.Consent.Support != want || (nerr == nil) != noted {
			t.Errorf("%s, there %v, after page %s: the record itself says %q, a note is there %v; want %q, %v", name, there, page, file.Consent.Support, nerr == nil, want, noted)
		}
	}
	nothing := func(*Setup) {}
	for _, c := range []struct {
		name          string
		before, amid  func(s *Setup) // before the page, and while her programs install
		setUp, onPage bool           // the setup is in a plan; the case is for page 5 alone
	}{
		{"before the page", func(s *Setup) { note(s) }, nothing, false, false},
		{"while her programs install", nothing, func(s *Setup) { note(s) }, false, true},
		{"taken back", func(s *Setup) {
			if err := note(s)(); err != nil {
				t.Fatal(err)
			}
		}, nothing, true, false},
		{"a consent after it", func(s *Setup) {
			note(s)
			if err := s.update(func(r *setupstate.Record) {
				r.Consent = setupstate.NewConsent(time.Now().Add(time.Minute), "cafe01", gui.SupportOnRequest, true)
			}); err != nil {
				t.Fatal(err)
			}
		}, nothing, true, false},
	} {
		for _, pc := range []struct {
			there bool
			err   error
		}{{false, nil}, {true, nil}, {false, errors.New("access denied")}} {
			there, keeps := pc.there, pc.there || pc.err != nil
			for _, mark := range []string{"", StagePartial, StageWaiting} {
				look := func() (bool, error) { return pc.there, pc.err }
				record := func(s *Setup) {
					consented(t, s, gui.SupportOnRequest)
					if err := s.setSupport(gui.SupportOnRequest, mark); err != nil {
						t.Fatal(err)
					}
					c.before(s)
				}
				m := &fakeElevated{}
				p, u, _ := programmeWithMachine(t, m, her5b)
				p.Setup.SupportThere = look
				record(p.Setup)
				p.Steps = runnerFunc{p.Steps.(*fakeRunner), func(s Step) {
					if s.ID == "20" && !slices.Contains(s.Args, "-Only") {
						c.amid(p.Setup)
					}
				}}
				if _, err := p.Enter(ctx(t), u); err != nil {
					t.Fatal(err)
				}
				settled("5", c.name, p.Setup, keeps, c.setUp)
				if len(m.runs()) != 1 || setsUp(m) != c.setUp {
					t.Errorf("%s, there %+v, page 9 %q: page 5 ran %+v; want one run, with the setup %v", c.name, pc, mark, m.runs(), c.setUp)
				}
				if c.onPage {
					continue
				}
				m = &fakeElevated{}
				s, u, _ := supportStage(t, m)
				s.Setup.SupportThere = look
				record(s.Setup)
				if err := (&Driver{Support: s, Setup: s.Setup}).enterStage(ctx(t), gui.PageFernwartung, s, u); err != nil {
					t.Fatal(err)
				}
				settled("9", c.name, s.Setup, keeps, c.setUp)
				if !c.setUp && there { // the page offers to remove what is left, and then the record says it itself
					s.Setup.SupportThere = func() (bool, error) { return false, nil }
					was := u.st.Support.Step
					if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil {
						t.Fatal(err)
					}
					settled("9, removed there", c.name, s.Setup, false, false)
					u.st.Support.Step = was
				}
				step := supportSetUp
				switch {
				case !c.setUp && there:
					step = supportUnwanted
				case !c.setUp:
					step = "nicht_gewaehlt"
				}
				if setsUp(m) != c.setUp || u.st.Support.Step != step {
					t.Errorf("%s, there %+v, page 9 %q: page 9 ran %+v and says %q; want the setup %v and %q", c.name, pc, mark, m.runs(), u.st.Support.Step, c.setUp, step)
				}
			}
		}
	}
}

// She removed support access in the Start menu while page 9 stood open, and page 9 still offers its own removal. She says
// no to that one, or another run is at work: nothing ran here, and her window's removal still counts.
func TestRemovalDeclinedAfterTheStartMenu(t *testing.T) {
	for _, no := range []error{elevate.ErrCancelled, elevate.ErrRunning} {
		for _, noted := range []bool{true, false} {
			s, u, _ := supportStage(t, &fakeElevated{answer: answerWith(no)})
			s.Setup.SupportThere = func() (bool, error) { return !noted, nil }
			consented(t, s.Setup, gui.SupportOnRequest)
			if err := s.Setup.setSupport(gui.SupportOnRequest, StageWaiting); err != nil {
				t.Fatal(err)
			}
			u.st.Consent.Support, u.st.SupportThere, u.st.Support.Step = gui.SupportOnRequest, true, supportEarlier
			want := gui.SupportOnRequest
			if noted {
				path, err := s.Setup.statePath()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := setupstate.NoteRemoval(path, time.Now()); err != nil {
					t.Fatal(err)
				}
				want = gui.SupportNone
			}
			if _, err := s.Act(ctx(t), gui.ActEntfernen, "", u); err != nil {
				t.Fatal(err)
			}
			rec := recordOf(t, s.Setup)
			if got := rec.Stages[string(gui.PageFernwartung)]; rec.Consent.Support != want || u.st.Consent.Support != want || got != StageWaiting || u.st.Support.Step != supportEarlier {
				t.Errorf("%v, removed in the Start menu before %v: the record says %q, the page %q, mark %q, step %q; want %q, mark and step as they were", no, noted,
					rec.Consent.Support, u.st.Consent.Support, got, u.st.Support.Step, want)
			}
		}
	}
}

// She removed support access with something that left no note, while the program was open or before an earlier removal had
// ended. Page 5 finds that out before it plans, and so does the driver before
// it marks page 9; the choice is written down, and no plan holds the setup. A yes that page 9 has not finished stays.
func TestRemovalWithoutANoteStays(t *testing.T) {
	for _, c := range []struct {
		name  string
		there bool
		err   error
		mark  string
		setUp bool
	}{
		{"removed", false, nil, StageDone, false},
		{"it is there", true, nil, StageDone, true},
		{"the PC does not answer", false, errors.New("access denied"), StageDone, true},
		{"page 9 still waits", false, nil, StageWaiting, true},
		{"page 9 stopped on the way", false, nil, StagePartial, true},
		{"page 9 was never reached", false, nil, "", true},
	} {
		choice := gui.SupportNone
		if c.setUp {
			choice = gui.SupportOnRequest
		}
		look := func() (bool, error) { return c.there, c.err }
		record := func(s *Setup) {
			consented(t, s, gui.SupportOnRequest)
			if err := s.setSupport(gui.SupportOnRequest, c.mark); err != nil {
				t.Fatal(err)
			}
		}
		check := func(page string, m *fakeElevated, s *Setup, u *lineUpdater) {
			if got := recordOf(t, s).Consent.Support; setsUp(m) != c.setUp || got != choice || u.st.Consent.Support != choice {
				t.Errorf("%s, page %s: support set up %v, the record says %q, the page %q; want %v and %q", c.name, page, setsUp(m), got, u.st.Consent.Support, c.setUp, choice)
			}
		}
		m := &fakeElevated{}
		p, u, _ := programmeWithMachine(t, m, her5b)
		p.Setup.SupportThere = look
		record(p.Setup)
		if _, err := p.Enter(ctx(t), u); err != nil {
			t.Fatal(err)
		}
		check("5", m, p.Setup, u)

		m = &fakeElevated{}
		s, u, _ := supportStage(t, m)
		s.Setup.SupportThere = look
		record(s.Setup)
		if err := (&Driver{Support: s, Setup: s.Setup}).enterStage(ctx(t), gui.PageFernwartung, s, u); err != nil {
			t.Fatal(err)
		}
		check("9", m, s.Setup, u)
	}
}

// While page 9 waits for an earlier start's elevated run it says that and nothing else, and «Fernwartung entfernen» does
// nothing: the page and the removal would wait for the same run and then both go on, and whichever came second would
// decide what is on her PC.
func TestPage9WhileItWaits(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	var busy atomic.Bool
	busy.Store(true)
	m := &fakeElevated{atWork: busy.Load}
	s, u, _ := supportStage(t, m)
	s.Setup.SupportThere = func() (bool, error) { return true, nil }
	u.st.Consent.Given, u.st.SupportThere = true, true
	consented(t, s.Setup, gui.SupportOnRequest)
	c := ctx(t)
	ended := make(chan error, 1)
	go func() {
		_, err := s.Enter(c, u)
		ended <- err
	}()
	for waiting := false; !waiting; time.Sleep(time.Millisecond) {
		select {
		case err := <-ended:
			t.Fatalf("the page did not wait: %v", err)
		default:
		}
		u.Read(func(st *gui.State) { waiting = st.Notes[gui.PageFernwartung].Key == noteAdminWorking })
	}
	var vm gui.ViewModel
	u.Read(func(st *gui.State) { vm, err = gui.SceneView(cat, st, gui.PageFernwartung) })
	if err != nil {
		t.Fatal(err)
	}
	want, err := cat.For(i18n.Du).T(noteAdminWorking, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(vm.Blocks) != 1 || len(vm.Blocks[0].Spans) == 0 || vm.Blocks[0].Spans[0].Text != want {
		t.Errorf("the page says %+v, want only %q", vm.Blocks, want)
	}
	for _, a := range vm.Actions {
		if !a.Disabled {
			t.Errorf("the page offers %q while it waits", a.ID)
		}
	}
	if handled, err := s.Act(c, gui.ActEntfernen, "", u); !handled || !errors.Is(err, ErrSupportBusy) || len(m.runs()) != 0 {
		t.Errorf("the removal while the page waits: %v %v, runs %+v", handled, err, m.runs())
	}
	if got := recordOf(t, s.Setup).Consent.Support; got != gui.SupportOnRequest {
		t.Errorf("the click changed her choice to %q", got)
	}
	busy.Store(false)
	if err := <-ended; err != nil || len(m.runs()) != 1 || m.runs()[0][0].Step != support.SetupStep {
		t.Fatalf("after the wait: %v, runs %+v; want the setup alone", err, m.runs())
	}
	// The page has ended, and the removal works again.
	if _, err := s.Act(c, gui.ActEntfernen, "", u); err != nil || len(m.runs()) != 2 || m.runs()[1][0].Step != support.RemoveStep {
		t.Errorf("the removal afterwards: %v, runs %+v", err, m.runs())
	}
}

// Page 10 takes what it says from the record and the PC, because a start may come straight to it: "everything is set up"
// only when every page of her run is done, and the Start-menu entry only when it is there and support access is whole.
func TestFertigReadsWhatIsOpen(t *testing.T) {
	mark := func(page gui.PageID, m string) func(*setupstate.Record) {
		return func(r *setupstate.Record) { r.Stages[string(page)] = m }
	}
	for _, c := range []struct {
		name       string
		choice     string
		there      bool
		entry      error // nil: her Start-menu entry is there
		set        func(r *setupstate.Record)
		open, help bool
	}{
		{"all done", gui.SupportOnRequest, true, nil, nil, false, true},
		{"an administrator's part waits", gui.SupportOnRequest, true, nil, mark(gui.PageProgramme, StageWaiting), true, true},
		{"stopped on page 7 after page 10", gui.SupportOnRequest, true, nil, mark(gui.PageProfil, StagePartial), true, true},
		{"support waits", gui.SupportOnRequest, false, nil, mark(gui.PageFernwartung, StageWaiting), true, false},
		{"support waits, an earlier one is there", gui.SupportOnRequest, true, nil, mark(gui.PageFernwartung, StageWaiting), true, true},
		{"the support setup failed and left a part", gui.SupportOnRequest, true, nil, mark(gui.PageFernwartung, StagePartial), true, false},
		{"the support setup failed and left nothing", gui.SupportOnRequest, false, nil, mark(gui.PageFernwartung, StagePartial), true, false},
		{"no support chosen", gui.SupportNone, false, nil, func(r *setupstate.Record) { delete(r.Stages, string(gui.PageFernwartung)) }, false, false},
		{"none chosen, the removal left a part", gui.SupportNone, true, nil, mark(gui.PageFernwartung, StagePartial), true, false},
		{"the removal left a part, and page 9 was seen again", gui.SupportNone, true, fs.ErrNotExist, nil, false, false},
		{"stopped on page 5 during the support setup", gui.SupportOnRequest, true, fs.ErrNotExist, func(r *setupstate.Record) { delete(r.Stages, string(gui.PageFernwartung)) }, true, false},
		{"the Start menu does not answer", gui.SupportOnRequest, true, errors.New("access denied"), nil, false, false},
	} {
		setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
		setup.SupportThere = func() (bool, error) { return c.there, nil }
		setup.EntryThere = func() (bool, error) {
			if errors.Is(c.entry, fs.ErrNotExist) { // as support.EntryThere says it: a plain no
				return false, nil
			}
			return c.entry == nil, c.entry
		}
		consented(t, setup, c.choice, AfterConsent...)
		if c.set != nil {
			if err := setup.update(c.set); err != nil {
				t.Fatal(err)
			}
		}
		u := newLineUpdater()
		u.st.Consent.Support = c.choice
		if _, err := (&FertigStage{Steps: &fakeRunner{}, Setup: setup, Machine: &fakeElevated{}}).Enter(ctx(t), u); err != nil {
			t.Fatal(err)
		}
		if u.st.Fertig.Open != c.open || u.st.Fertig.Help != c.help {
			t.Errorf("%s: open %v, help %v; want %v, %v", c.name, u.st.Fertig.Open, u.st.Fertig.Help, c.open, c.help)
		}
	}
}

// A new consent, for a newer version say, forgets the marks of the run before, but not that page 10 was reached: when the
// new run stops on the way, page 1 still offers the last page, and with it the undo of what is there. Before a first run
// has reached page 10, and after a full undo, there is nothing to offer.
func TestNewConsentKeepsTheUndoWithinReach(t *testing.T) {
	setup, _ := newSetup(t, nil)
	agree := func(version string) {
		t.Helper()
		u := newLineUpdater()
		u.st.Consent.Support = gui.SupportNone
		if _, err := (&ConsentStage{State: setup.State, Catalog: "cafe01", Installer: version}).Act(gui.ActEinverstanden, u, u); err != nil {
			t.Fatal(err)
		}
		setup.KeyStored("op://v/i/f")
		for page, mark := range map[gui.PageID]string{gui.PageProgramme: StageDone, gui.PageJulesLocal: StageDone, gui.PageProfil: StagePartial} {
			if err := setup.Mark(page, mark); err != nil {
				t.Fatal(err)
			}
		}
	}
	offers := func(when, version string, want Where) {
		t.Helper()
		if w, err := Resume(recordOf(t, setup), version, "cafe01", false); err != nil || w != want {
			t.Errorf("%s: %+v, %v; want %+v", when, w, err, want)
		}
	}
	agree("1.0.0")
	offers("a first run that stopped on page 7", "1.0.0", Where{Page: gui.PageProfil})
	for _, p := range AfterConsent {
		if err := setup.Mark(p, StageDone); err != nil {
			t.Fatal(err)
		}
	}
	agree("1.1.0")
	offers("the newer version, stopped on page 7", "1.1.0", Where{Page: gui.PageProfil, Last: true})
	offers("a version after that", "1.2.0", Where{Last: true})
	if err := setup.Withdraw(); err != nil {
		t.Fatal(err)
	}
	agree("1.2.0")
	offers("after a full undo", "1.2.0", Where{Page: gui.PageProfil})
}
