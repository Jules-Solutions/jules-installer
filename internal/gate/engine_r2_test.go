package gate

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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

// Finding 1 and r5: a firewall call that hangs never stops the watch, her
// Sperren or the rest of the close. The hung block step holds the next step
// back only for its head start, never for its deadline; sshd still stops.
func TestEngineBlockedRuleKeepsWatchAndLock(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	clk.advance(time.Second)
	sys.setSessions(200)
	e.Tick()
	settle(e, sys)

	release := make(chan struct{})
	defer close(release)
	sys.mu.Lock()
	sys.block = map[string]chan struct{}{string(ActBlockOn): release}
	sys.mu.Unlock()

	start := time.Now()
	resp, _ := e.Command(owner, Request{Cmd: CmdLock})
	if !resp.OK || resp.State != Zu {
		t.Fatalf("Sperren: %+v", resp)
	}
	if d := time.Since(start); d > prompt {
		t.Fatalf("Sperren waited %s for the machine", d)
	}
	// While the rule step hangs, ticks and commands still answer.
	for i := 0; i < 3; i++ {
		clk.advance(time.Second)
		start = time.Now()
		e.Tick()
		e.Command(owner, Request{Cmd: CmdStatus})
		if d := time.Since(start); d > prompt {
			t.Fatalf("a tick and a status took %s while an effect hung", d)
		}
	}
	if !e.Drain(10 * testTimeouts.Effect) {
		t.Fatal("the effect worker did not settle")
	}
	// The hung block step held the process end back only for its head
	// start, not for its deadline.
	if gap := sys.gapBetween(string(ActBlockOn), string(ActEndSupportProcesses)); gap > prompt {
		t.Fatalf("the process end waited %s for the hung block step", gap)
	}
	got := sys.take()
	want := append(append([]string{"banner-off"}, closeNames...), "observe")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effects %v, want %v (the hung block step left behind, the rest ran)", got, want)
	}
	logged := func() string {
		sys.mu.Lock()
		defer sys.mu.Unlock()
		return strings.Join(sys.logs, "\n")
	}
	if !strings.Contains(logged(), string(ActBlockOn)+" still running after") {
		t.Fatalf("the hung step was not logged: %q", logged())
	}
	// Its deadline still ends it, and the failure is logged late.
	for deadline := time.Now().Add(5 * testTimeouts.Effect); !strings.Contains(logged(), string(ActBlockOn)+" failed"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the hung step's timeout was never logged: %q", logged())
		}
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
		if d := time.Since(start); d > prompt {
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
	hang := &hangingConns{fakeSystem: sys, release: make(chan struct{})}
	defer close(hang.release)
	e.sys = hang
	for i := 0; i < 11; i++ {
		clk.advance(time.Second)
		start := time.Now()
		e.Tick()
		if d := time.Since(start); d > testTimeouts.Read+prompt {
			t.Fatalf("a tick took %s with a hung TCP table read", d)
		}
	}
	if c := e.State(); c.State() != Zu || c.Rec.LastClose != ReasonWatchDeaf {
		t.Fatalf("state %s last close %q, want zu by watch-deaf", c.State(), c.Rec.LastClose)
	}
	settle(e, sys)
}

// Whoever has the answer of a read may ask again at once: the reader is free before it answers.
func TestReadIsFreeWithItsAnswer(t *testing.T) {
	// Many more threads than processors: each is stopped again and again at any place, also between two lines of read.
	n := 16 * runtime.NumCPU()
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(n))
	var busy atomic.Bool
	var late atomic.Int64
	var wg sync.WaitGroup
	end := time.Now().Add(time.Second)
	for range n {
		wg.Go(func() {
			var busy atomic.Bool
			for time.Now().Before(end) {
				if _, err := read(&busy, time.Minute, func() (int, error) { return 0, nil }); err != nil {
					late.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if late.Load() > 0 {
		t.Fatalf("%d reads right after an answer were refused", late.Load())
	}
	// A read that hangs still keeps the next one out: that one is refused and never starts, which its error alone would not
	// say.
	hang := make(chan struct{})
	defer close(hang)
	var started atomic.Int64
	wait := func() (int, error) { started.Add(1); <-hang; return 0, nil }
	for i := range 2 {
		if _, err := read(&busy, time.Millisecond, wait); !errors.Is(err, ErrTimeout) {
			t.Fatalf("read %d of one that hangs: %v, want %v", i, err, ErrTimeout)
		}
		for started.Load() == 0 { // the first may still be on its way
			time.Sleep(time.Millisecond)
		}
	}
	time.Sleep(50 * time.Millisecond) // a second one would be on its way as well
	if n := started.Load(); n != 1 {
		t.Fatalf("%d reads hang, want the first alone", n)
	}
}

// A hung step holds the next one back for its head start, not for a few of them. A pause of the machine only makes a time
// longer, so the shortest of up to five counts.
func TestHeadStartIsTheWholeWait(t *testing.T) {
	hung := func(what string) (*Engine, *fakeSystem, func()) {
		e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
		clk.advance(time.Second)
		sys.setSessions(200)
		e.Tick()
		settle(e, sys)
		release := make(chan struct{})
		sys.mu.Lock()
		sys.block = map[string]chan struct{}{what: release}
		sys.mu.Unlock()
		return e, sys, func() { close(release); settle(e, sys) }
	}
	for name, wait := range map[string]func() time.Duration{
		"the block step in the engine": func() time.Duration {
			e, sys, done := hung(string(ActBlockOn))
			defer done()
			e.Command(owner, Request{Cmd: CmdLock})
			waitCall(t, sys, string(ActEndSupportProcesses))
			return sys.gapBetween(string(ActBlockOn), string(ActEndSupportProcesses))
		},
		"an observation in the engine": func() time.Duration {
			e, sys, done := hung("observe")
			defer done()
			e.enqueue([]Action{{Kind: ActTamperCheck}})
			waitCall(t, sys, "observe")
			start := time.Now()
			e.Command(owner, Request{Cmd: CmdLock})
			waitCall(t, sys, string(ActSshdStop))
			return time.Since(start)
		},
		"the block step in the guard": func() time.Duration {
			g := &fakeGuard{running: true, blockBlock: make(chan struct{})}
			defer close(g.blockBlock)
			GuardRun(g, testTimeouts.HeadStart, testTimeouts.Effect)
			g.mu.Lock()
			defer g.mu.Unlock()
			return g.at[2].Sub(g.at[1])
		},
	} {
		limit, short := 4*testTimeouts.HeadStart, time.Hour
		for i := 0; i < 5 && short > limit; i++ {
			short = min(short, wait())
		}
		if short > limit {
			t.Errorf("%s hangs, and the next one waits %s at the least; the head start is %s", name, short, testTimeouts.HeadStart)
		}
	}
}

type hangingConns struct {
	*fakeSystem
	release chan struct{}
}

func (h *hangingConns) Conns() ([]TCPConn, error) {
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
		sys.setSessions(300 + i)
		e.Tick()
		clk.advance(time.Second)
		sys.setSessions()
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
		sys.setSessions(400 + i)
		e.Tick()
		clk.advance(time.Second)
		sys.setSessions()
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
	sys.setSessions(200)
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

// Her Sperren while an opening step hangs (r2 review finding 4): the close
// runs at once, beside the hung step, not after it; the queued block-off is
// dropped; and when the hung sshd start ends, sshd is stopped again.
func TestEngineLockOvertakesHungOpen(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	release := make(chan struct{})
	defer close(release)
	sys.mu.Lock()
	sys.block = map[string]chan struct{}{string(ActSshdStart): release}
	sys.mu.Unlock()
	e.Command(owner, Request{Cmd: CmdOpen})
	waitCall(t, sys, string(ActSshdStart))
	locked := time.Now()
	e.Command(owner, Request{Cmd: CmdLock})
	waitCall(t, sys, string(ActSshdStop))
	if d := time.Since(locked); d > prompt {
		t.Fatalf("sshd stopped %s after her Sperren; the hung start must not hold the close", d)
	}
	got := settle(e, sys)
	for _, c := range got {
		if c == string(ActBlockOff) {
			t.Fatalf("effects %v: the block rule was turned off after her Sperren", got)
		}
	}
	// The hung start ended (by its bound) after the close: sshd stopped again.
	if n := countCalls(got, string(ActSshdStop)); n != 2 {
		t.Fatalf("effects %v: sshd stopped %d times, want 2 (the close, then the re-assert)", got, n)
	}
}

// r2 review finding 4: a close queued while a tamper observation hangs
// reaches sshd-stop long before that observation's deadline.
func TestEngineCloseNotBehindHungObserve(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	clk.advance(time.Second)
	sys.setSessions(200)
	e.Tick()
	settle(e, sys)
	release := make(chan struct{})
	defer close(release)
	sys.mu.Lock()
	sys.block = map[string]chan struct{}{"observe": release}
	sys.mu.Unlock()
	e.enqueue([]Action{{Kind: ActTamperCheck}})
	waitCall(t, sys, "observe")
	locked := time.Now()
	e.Command(owner, Request{Cmd: CmdLock})
	waitCall(t, sys, string(ActSshdStop))
	if d := time.Since(locked); d > prompt {
		t.Fatalf("sshd stopped %s after her Sperren, behind a hung observation", d)
	}
	settle(e, sys)
}

// r2 review findings 2 and 11: a connection that is live when the gate
// starts is shown: with its accept line read back, at once; without one,
// after UnconfirmedAfter, flagged NoAccept. Never offen with no visit.
func TestEngineStartsWithLiveConnection(t *testing.T) {
	for _, withAccept := range []bool{true, false} {
		sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
		sys.tcp = []TCPConn{{Remote: testRemote, Port: 50200}}
		if withAccept {
			sys.accepts = []Accepted{{User: SupportUser, Remote: testRemote, Port: 50200}}
		}
		st := &memStore{rec: Record{V: RecordVersion, Mode: ModeAufAnfrage, Grant: true}, has: true}
		clk := &clock{t: t0}
		e, err := NewEngine(Config{Identity: testID, Offered: []Mode{ModeAufAnfrage}, Baseline: setupFingerprint()}, sys, st, clk.now, testTimeouts)
		if err != nil {
			t.Fatal(err)
		}
		e.SessionChange(1, testID.OwnerSID, true)
		for i := 0; i < 20; i++ {
			clk.advance(time.Second)
			e.Tick()
			e.Command(owner, Request{Cmd: CmdHeartbeat, Args: map[string]string{"banner": "shown"}})
		}
		c := e.State()
		if c.State() != Verbunden || c.Rec.Visit == nil || len(c.Rec.Visit.Conns) != 1 {
			t.Fatalf("accept read back %t: state %s visit %+v, want verbunden with his connection", withAccept, c.State(), c.Rec.Visit)
		}
		if got := c.Rec.Visit.Conns[0].NoAccept; got == withAccept {
			t.Fatalf("accept read back %t: NoAccept %t", withAccept, got)
		}
		settle(e, sys)
	}
}

// waitCall waits until the fake recorded a call, at most 10 s.
func waitCall(t *testing.T, sys *fakeSystem, name string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		sys.mu.Lock()
		seen := containsStr(sys.calls, name)
		sys.mu.Unlock()
		if seen {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never called", name)
		}
	}
}

func countCalls(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// r5 (P7): a connection without an accept line (a port probe, a refused
// key) opens no visit and raises no banner; it becomes a session once its
// accept line arrives.
func TestEngineProbeIsNoSession(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	sys.mu.Lock()
	sys.tcp = []TCPConn{{Remote: testRemote, Port: 50100}}
	sys.mu.Unlock()
	clk.advance(time.Second)
	e.Tick()
	if c := e.State(); c.State() != Offen || c.Rec.Visit != nil {
		t.Fatalf("a probe: state %s visit %+v, want offen and no visit", c.State(), c.Rec.Visit)
	}
	sys.mu.Lock()
	sys.accepts = []Accepted{{User: SupportUser, Remote: testRemote, Port: 50100}}
	sys.mu.Unlock()
	clk.advance(time.Second)
	e.Tick()
	if c := e.State(); c.State() != Verbunden || c.Rec.Visit == nil || c.Rec.Visit.Conns[0].Remote != testRemote {
		t.Fatalf("after its accept line: state %s visit %+v, want verbunden", c.State(), c.Rec.Visit)
	}
	// Another account's accept line confirms nothing.
	sys.mu.Lock()
	sys.tcp = append(sys.tcp, TCPConn{Remote: testRemote, Port: 50101})
	sys.accepts = []Accepted{{User: "anna", Remote: testRemote, Port: 50101}}
	sys.mu.Unlock()
	clk.advance(time.Second)
	e.Tick()
	if n := e.State().Rec.Visit.activeCount(); n != 1 {
		t.Fatalf("%d active connections, want 1 (anna's login is not Jules's)", n)
	}
	settle(e, sys)
}

// r5: a session ends with its TCP connection, and when no connection to
// port 22 is left, jules-support's processes are swept (a shell outlives
// its sshd); while one is left, nothing is swept.
func TestEngineSweepWhenLastConnectionEnds(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	count := func(calls []string, name string) int {
		n := 0
		for _, c := range calls {
			if c == name {
				n++
			}
		}
		return n
	}
	clk.advance(time.Second)
	sys.setSessions(200, 201)
	e.Tick()
	settle(e, sys)
	clk.advance(time.Second)
	sys.setSessions(201)
	e.Tick()
	if got := settle(e, sys); count(got, string(ActEndSupportProcesses)) != 0 {
		t.Fatalf("swept with a connection left: %v", got)
	}
	if n := e.State().Rec.Visit.activeCount(); n != 1 {
		t.Fatalf("%d active connections after one ended, want 1", n)
	}
	clk.advance(time.Second)
	sys.setSessions()
	e.Tick()
	got := settle(e, sys)
	if count(got, string(ActEndSupportProcesses)) != 1 {
		t.Fatalf("effects %v, want one sweep when the last connection ended", got)
	}
	if c := e.State(); c.State() != Offen || c.Rec.Visit != nil {
		t.Fatalf("state %s visit %+v, want offen with the visit closed", c.State(), c.Rec.Visit)
	}
}
