package gate

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The tests of the r2 review findings on the engine.

// asideStore is a store whose record is unreadable and that keeps it aside.
type asideStore struct {
	memStore
	movedAside int
}

func (b *asideStore) Load() (Record, error) {
	if b.movedAside == 0 {
		return Record{}, errors.New("record unreadable: invalid character")
	}
	return b.memStore.Load()
}

func (b *asideStore) MoveAside(time.Time) (string, error) {
	b.movedAside++
	return "state.json.unreadable-test", nil
}

// Finding 1: a firewall call that hangs never stops the watch, her Sperren
// or the rest of the close. The rule step times out, the next close steps
// still run, and sshd ends stopped within the bound.
func TestEngineBlockedRuleKeepsWatchAndLock(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	clk.advance(time.Second)
	sys.mu.Lock()
	sys.procs = []Proc{supportProc(200, clk.t)}
	sys.mu.Unlock()
	e.Tick()
	settle(e, sys)

	release := make(chan struct{})
	defer close(release)
	sys.mu.Lock()
	sys.block = map[string]chan struct{}{string(ActRuleOff): release}
	sys.mu.Unlock()

	start := time.Now()
	resp, _ := e.Command(owner, Request{Cmd: CmdLock})
	if !resp.OK || resp.State != Zu {
		t.Fatalf("Sperren: %+v", resp)
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("Sperren waited %s for the machine", d)
	}
	// While the rule step hangs, ticks and commands still answer.
	for i := 0; i < 3; i++ {
		clk.advance(time.Second)
		start = time.Now()
		e.Tick()
		e.Command(owner, Request{Cmd: CmdStatus})
		if d := time.Since(start); d > 150*time.Millisecond {
			t.Fatalf("a tick and a status took %s while an effect hung", d)
		}
	}
	got := settle(e, sys)
	want := []string{"banner-off", string(ActRuleOff), string(ActEndSupportProcesses), string(ActSshdStop), "observe"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effects %v, want %v (the hung rule step timed out, the rest ran)", got, want)
	}
	sys.mu.Lock()
	logged := strings.Join(sys.logs, "\n")
	sys.mu.Unlock()
	if !strings.Contains(logged, string(ActRuleOff)+" failed") || !strings.Contains(logged, ErrTimeout.Error()) {
		t.Fatalf("the timeout was not logged: %q", logged)
	}
}

// The deaf watch still closes while a tamper observation hangs.
func TestEngineDeafWhileObserveHangs(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeStaendig, false)
	release := make(chan struct{})
	defer close(release)
	sys.mu.Lock()
	sys.block = map[string]chan struct{}{"observe": release}
	sys.acceptErr = errors.New("channel unreadable")
	sys.mu.Unlock()
	e.enqueue([]Action{{Kind: ActTamperCheck}}) // hangs in Observe until its bound
	for i := 0; i < 11; i++ {
		clk.advance(time.Second)
		start := time.Now()
		e.Tick()
		if d := time.Since(start); d > 150*time.Millisecond {
			t.Fatalf("a tick took %s while Observe hung", d)
		}
	}
	if c := e.State(); c.State() != Zu || c.Rec.LastClose != ReasonWatchDeaf {
		t.Fatalf("state %s last close %q, want zu by watch-deaf", c.State(), c.Rec.LastClose)
	}
	settle(e, sys)
}

// A hung read counts as unreadable, and a tick never waits longer than the
// read bound for it.
func TestEngineHungReadCountsAsDeaf(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	hang := &hangingProcs{fakeSystem: sys, release: make(chan struct{})}
	defer close(hang.release)
	e.sys = hang
	for i := 0; i < 11; i++ {
		clk.advance(time.Second)
		start := time.Now()
		e.Tick()
		if d := time.Since(start); d > testTimeouts.Read+150*time.Millisecond {
			t.Fatalf("a tick took %s with a hung process read", d)
		}
	}
	if c := e.State(); c.State() != Zu || c.Rec.LastClose != ReasonWatchDeaf {
		t.Fatalf("state %s last close %q, want zu by watch-deaf", c.State(), c.Rec.LastClose)
	}
	settle(e, sys)
}

type hangingProcs struct {
	*fakeSystem
	release chan struct{}
}

func (h *hangingProcs) Processes() ([]Proc, error) {
	<-h.release
	return nil, nil
}

// Finding 3: every response fits a pipe line with the record full at every
// cap: HistoryCap visits, all pending, each with ConnKeep connections plus
// elided ones and the longest addresses; all administrators' commands; drift
// and findings at their text bound.
func TestEngineResponsesFitAtCaps(t *testing.T) {
	long := "fd7a:115c:a1e0:ffff:ffff:ffff:ffff:ffff"
	rec := Record{V: RecordVersion, Mode: ModeStaendig}
	for i := 0; i < HistoryCap; i++ {
		v := Visit{From: at(i), To: at(i + 1), EndReason: ReasonHelperUnreachable, EndedAway: true, ConnsElided: 1000}
		for j := 0; j < ConnKeep; j++ {
			v.Conns = append(v.Conns, Conn{ID: "4294967295@1796048795000000000", Remote: long, From: at(i), To: at(i + 1)})
		}
		rec.History = append(rec.History, v)
	}
	for i := 0; i < AdminActionsCap; i++ {
		rec.AdminActions = append(rec.AdminActions, AdminAction{At: at(i), SID: "S-1-12-1-4294967295-4294967295-4294967295-4294967295", Cmd: CmdRemove})
	}
	big := strings.Repeat("x", 5000)
	for i := 0; i < 13; i++ {
		rec.Drift = append(rec.Drift, Compare(Fingerprint{DefaultShell: big}, Fingerprint{DefaultShell: big + "y"})...)
	}
	rec.Findings = []Drift{{Field: "record", Want: "lesbar", Got: clip(big)}}

	sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
	st := &memStore{rec: rec, has: true}
	e, err := NewEngine(Config{Identity: testID, Offered: []Mode{ModeAufAnfrage, ModeStaendig}, Baseline: setupFingerprint()}, sys, st, (&clock{t: t0}).now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	settle(e, sys)
	callers := []Caller{owner, support, {SID: LocalSystemSID, Class: CallerSystem}, {SID: "S-1-5-21-1-2-3-1010", Class: CallerOtherAdmin}}
	largest := 0
	for _, c := range callers {
		for _, cmd := range AllCommands {
			for _, args := range []map[string]string{nil, {"offset": "0", "limit": "1000"}, {"count": "0"}} {
				resp, _ := e.Command(c, Request{Cmd: cmd, Args: args})
				var buf strings.Builder
				if err := WriteResponse(&buf, resp); err != nil {
					t.Fatalf("%s %s %v: %v", c.Class, cmd, args, err)
				}
				if buf.Len() > largest {
					largest = buf.Len()
				}
			}
		}
	}
	if largest > MaxLine*3/4 {
		t.Fatalf("largest response %d bytes, over 3/4 of MaxLine %d: too little margin", largest, MaxLine)
	}
	t.Logf("largest response at the caps: %d bytes of %d", largest, MaxLine)
	settle(e, sys)
}

func TestEngineHistoryPaging(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	for i := 0; i < 25; i++ {
		clk.advance(time.Second)
		sys.mu.Lock()
		sys.procs = []Proc{supportProc(uint32(300+i), clk.t)}
		sys.mu.Unlock()
		e.Tick()
		clk.advance(time.Second)
		sys.mu.Lock()
		sys.procs = nil
		sys.mu.Unlock()
		e.Tick()
	}
	settle(e, sys)
	r, _ := e.Command(owner, Request{Cmd: CmdHistory})
	if r.HistoryTotal != 25 || len(r.History) != HistoryPage {
		t.Fatalf("page 1: %d of %d", len(r.History), r.HistoryTotal)
	}
	if !r.History[0].From.After(r.History[1].From) {
		t.Fatal("history is not newest first")
	}
	r2, _ := e.Command(owner, Request{Cmd: CmdHistory, Args: map[string]string{"offset": "20"}})
	if len(r2.History) != 5 || !r2.History[4].From.Equal(e.State().Rec.History[0].From) {
		t.Fatalf("last page: %d visits", len(r2.History))
	}
	if r3, _ := e.Command(owner, Request{Cmd: CmdHistory, Args: map[string]string{"offset": "-1"}}); r3.OK || r3.ErrKey != ErrKeyMalformed {
		t.Fatalf("negative offset: %+v", r3)
	}
}

// She acknowledges the notices she saw, by count, oldest first; the rest stay.
func TestEngineAbsenceAckByCount(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	e.SessionChange(1, testID.OwnerSID, false)
	for i := 0; i < 3; i++ {
		clk.advance(time.Second)
		sys.mu.Lock()
		sys.procs = []Proc{supportProc(uint32(400+i), clk.t)}
		sys.mu.Unlock()
		e.Tick()
		clk.advance(time.Second)
		sys.mu.Lock()
		sys.procs = nil
		sys.mu.Unlock()
		e.Tick()
	}
	settle(e, sys)
	r, _ := e.Command(owner, Request{Cmd: CmdAbsenceAck, Args: map[string]string{"count": "2"}})
	if !r.OK || r.NoticesTotal != 1 {
		t.Fatalf("after acknowledging 2 of 3: %+v", r)
	}
	for _, bad := range []string{"", "x", "-1", "11"} {
		if r, _ := e.Command(owner, Request{Cmd: CmdAbsenceAck, Args: map[string]string{"count": bad}}); r.OK {
			t.Errorf("count %q accepted", bad)
		}
	}
	settle(e, sys)
}

// Finding 6: a sign-out whose user can no longer be read still makes her
// away when it is her session; another session's does not.
func TestEngineSessionLeft(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	e.SessionLeft(7)
	if !e.State().Present {
		t.Fatal("another session's sign-out made her away")
	}
	e.SessionLeft(1)
	if e.State().Present {
		t.Fatal("her own session's sign-out left her present")
	}
	settle(e, sys)
}

// Finding 5: an unreadable record is moved aside and stays a finding until a
// repair, through tamper checks.
func TestEngineCorruptRecordKeptAndShown(t *testing.T) {
	bad := &asideStore{}
	sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
	e, _ := NewEngine(Config{Identity: testID, Offered: []Mode{ModeAufAnfrage}, Baseline: setupFingerprint()}, sys, bad, (&clock{t: t0}).now, testTimeouts)
	settle(e, sys)
	if bad.movedAside != 1 {
		t.Fatalf("moved aside %d times, want 1", bad.movedAside)
	}
	e.tamperCheck()
	resp, _ := e.Command(owner, Request{Cmd: CmdStatus})
	found := false
	for _, d := range resp.Drift {
		if d.Field == "record" && strings.Contains(d.Got, "state.json.unreadable-test") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the record finding did not survive a tamper check: %+v", resp.Drift)
	}
	e.Command(owner, Request{Cmd: CmdRepair})
	settle(e, sys)
	resp, _ = e.Command(owner, Request{Cmd: CmdStatus})
	for _, d := range resp.Drift {
		if d.Field == "record" {
			t.Fatalf("the finding stayed after a repair: %+v", resp.Drift)
		}
	}
}

// Finding 2 at the engine: Trennen with a connection open runs the tamper
// check (the state machine asks for it; the worker observes).
func TestEngineTrennenRunsTamperCheck(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	clk.advance(time.Second)
	sys.mu.Lock()
	sys.procs = []Proc{supportProc(200, clk.t)}
	sys.mu.Unlock()
	e.Tick()
	settle(e, sys)
	e.Command(owner, Request{Cmd: CmdLock, Args: map[string]string{"reason": ReasonTrennen}})
	got := settle(e, sys)
	if len(got) == 0 || got[len(got)-1] != "observe" {
		t.Fatalf("effects after Trennen %v, want the tamper check last", got)
	}
}

// A close overtakes the opening steps not yet started: when sshd fails to
// start, the rule is never enabled.
func TestEngineFailedSshdStartNeverEnablesRule(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	sys.mu.Lock()
	sys.fail = map[string]error{string(ActSshdStart): errors.New("service disabled")}
	sys.mu.Unlock()
	e.Command(owner, Request{Cmd: CmdOpen})
	got := settle(e, sys)
	want := append([]string{string(ActSshdStart)}, closeNames...)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effects %v, want %v (no rule-on after the failed start)", got, want)
	}
}

// Her Sperren while an opening step hangs: the queued rule-on is dropped,
// the close runs as soon as the hung step returns.
func TestEngineLockOvertakesHungOpen(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	release := make(chan struct{})
	defer close(release)
	sys.mu.Lock()
	sys.block = map[string]chan struct{}{string(ActSshdStart): release}
	sys.mu.Unlock()
	e.Command(owner, Request{Cmd: CmdOpen})
	// Wait until the worker is inside the hung sshd start.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		sys.mu.Lock()
		in := len(sys.calls) > 0
		sys.mu.Unlock()
		if in {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker never started the opening step")
		}
	}
	e.Command(owner, Request{Cmd: CmdLock})
	got := settle(e, sys)
	for _, c := range got {
		if c == string(ActRuleOn) {
			t.Fatalf("effects %v: the rule was enabled after her Sperren", got)
		}
	}
	if want := append([]string{string(ActSshdStart)}, closeNames...); !reflect.DeepEqual(got, want) {
		t.Fatalf("effects %v, want %v", got, want)
	}
}
