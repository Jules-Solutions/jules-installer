package gate

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// testTimeouts are the bounds for the engine under test: short, but longer than a shared machine stands still.
var testTimeouts = Timeouts{Effect: 2 * time.Second, Observe: 2 * time.Second, Read: 2 * time.Second, Shutdown: 6 * time.Second, HeadStart: 50 * time.Millisecond}

// prompt is what a test takes for "did not wait for the hung step": half of the bound that step runs into.
const prompt = time.Second

// fakeSystem records every effect in order and plays back readings. The
// effect worker calls it from its own goroutine, so it locks.
type fakeSystem struct {
	mu          sync.Mutex
	calls       []string
	callAt      []time.Time
	eventLogOn  bool
	tcp         []TCPConn
	tcpErr      error
	accepts     []Accepted
	acceptErr   error
	fail        map[string]error         // effect name -> error
	block       map[string]chan struct{} // effect name -> blocks until closed
	observed    Fingerprint
	banner      *Banner
	helperStart []uint32
	logs        []string
	repaired    *Fingerprint
}

func (f *fakeSystem) effect(name string) error {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.callAt = append(f.callAt, time.Now())
	b := f.block[name]
	err := f.fail[name]
	f.mu.Unlock()
	if b != nil {
		<-b
	}
	return err
}

func (f *fakeSystem) SshdStart() error { return f.effect(string(ActSshdStart)) }
func (f *fakeSystem) SshdStop() error  { return f.effect(string(ActSshdStop)) }
func (f *fakeSystem) EndSupportProcesses() error {
	return f.effect(string(ActEndSupportProcesses))
}
func (f *fakeSystem) Block(on bool) error {
	if on {
		return f.effect(string(ActBlockOn))
	}
	return f.effect(string(ActBlockOff))
}
func (f *fakeSystem) EventLogRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.eventLogOn
}
func (f *fakeSystem) Conns() ([]TCPConn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]TCPConn(nil), f.tcp...), f.tcpErr
}

// testRemote is the tailnet address the fake sessions come from.
const testRemote = "100.101.102.103"

// setSessions makes the given source ports the established connections to
// port 22, each new one with its accept line, as Jules's logins would.
func (f *fakeSystem) setSessions(ports ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	had := map[int]bool{}
	for _, c := range f.tcp {
		had[c.Port] = true
	}
	f.tcp = nil
	for _, p := range ports {
		f.tcp = append(f.tcp, TCPConn{Remote: testRemote, Port: p})
		if !had[p] {
			f.accepts = append(f.accepts, Accepted{User: SupportUser, Remote: testRemote, Port: p})
		}
	}
}

// gapBetween is the time from the first call of a to the first call of b.
func (f *fakeSystem) gapBetween(a, b string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ta, tb time.Time
	for i, c := range f.calls {
		if c == a && ta.IsZero() {
			ta = f.callAt[i]
		}
		if c == b && tb.IsZero() {
			tb = f.callAt[i]
		}
	}
	return tb.Sub(ta)
}
func (f *fakeSystem) Accepts() ([]Accepted, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.accepts
	f.accepts = nil
	return a, f.acceptErr
}
func (f *fakeSystem) EnsureHelper(s uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.helperStart = append(f.helperStart, s)
	return nil
}
func (f *fakeSystem) Banner(b *Banner) error {
	f.mu.Lock()
	f.banner = b
	f.mu.Unlock()
	if b == nil {
		return f.effect("banner-off")
	}
	return f.effect("banner-on")
}
func (f *fakeSystem) Observe() (Fingerprint, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "observe")
	o := f.observed
	b := f.block["observe"]
	f.mu.Unlock()
	if b != nil {
		<-b
	}
	return o, nil
}
func (f *fakeSystem) Repair(want Fingerprint) error {
	f.mu.Lock()
	f.repaired = &want
	f.mu.Unlock()
	return f.effect("repair")
}
func (f *fakeSystem) Log(msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, msg)
}

func (f *fakeSystem) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls, f.callAt = nil, nil
	return c
}

// settle waits for the engine's effect worker, then takes the effects.
func settle(e *Engine, f *fakeSystem) []string {
	if !e.Drain(10 * testTimeouts.Effect) {
		panic("the effect worker did not settle")
	}
	return f.take()
}

// memStore keeps the record in memory, as JSON would (a deep copy).
type memStore struct {
	rec     Record
	has     bool
	saveErr error
	saves   int
}

func (m *memStore) Load() (Record, error) {
	if !m.has {
		return Record{}, ErrNoRecord
	}
	return m.rec.clone(), nil
}

func (m *memStore) Save(r Record) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.saves++
	m.rec, m.has = r.clone(), true
	return nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// names maps effects to the fake's call names; the sweep is a second
// EndSupportProcesses on the machine.
func names(ks ...ActionKind) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = string(k)
		if k == ActSweep {
			out[i] = string(ActEndSupportProcesses)
		}
	}
	return out
}

var (
	closeNames = names(CloseOrder...)
	openNames  = names(OpenOrder...)
)

// newTestEngine boots an engine with her record, arms and heals the watch,
// and makes her present. The setup fingerprint matches the fake machine.
func newTestEngine(t *testing.T, mode Mode, grant bool) (*Engine, *fakeSystem, *memStore, *clock) {
	t.Helper()
	sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
	st := &memStore{rec: Record{V: RecordVersion, Mode: mode, Grant: grant}, has: true}
	clk := &clock{t: t0}
	cfg := Config{Identity: testID, Offered: []Mode{ModeAufAnfrage, ModeStaendig}, Baseline: setupFingerprint()}
	e, err := NewEngine(cfg, sys, st, clk.now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	clk.advance(time.Second)
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	e.SessionChange(1, testID.OwnerSID, true)
	settle(e, sys)
	return e, sys, st, clk
}

var owner = Caller{SID: testID.OwnerSID, Class: CallerOwner}
var support = Caller{SID: testID.SupportSID, Class: CallerSupport}

// Right after its start the gate says zu whatever its record holds, because its watch has not read the machine yet. The
// answer says so, and a moment later a recorded grant opens (review of the support setup, finding 11: setup believed
// the first zu).
func TestStatusSaysWhetherTheWatchIsHealthy(t *testing.T) {
	sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
	st := &memStore{rec: Record{V: RecordVersion, Mode: ModeAufAnfrage, Grant: true}, has: true}
	clk := &clock{t: t0}
	e, err := NewEngine(Config{Identity: testID, Offered: []Mode{ModeAufAnfrage}, Baseline: setupFingerprint()}, sys, st, clk.now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	if resp, _ := e.Command(owner, Request{Cmd: CmdStatus}); resp.State != Zu || resp.Healthy || !resp.OK {
		t.Errorf("right after the start: %+v", resp)
	}
	clk.advance(time.Second)
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	settle(e, sys)
	if resp, _ := e.Command(owner, Request{Cmd: CmdStatus}); resp.State != Offen || !resp.Healthy {
		t.Errorf("with a healthy watch and a grant: %+v", resp)
	}
}

// The flow of page 9b, end to end on the fake machine: her click, Jules
// connects, the banner, "fertig" from his session, closed again.
func TestEngineFlowAufAnfrage(t *testing.T) {
	e, sys, st, clk := newTestEngine(t, ModeAufAnfrage, false)
	if got := e.State().State(); got != Zu {
		t.Fatalf("start: %s, want zu", got)
	}

	resp, follow := e.Command(owner, Request{Cmd: CmdOpen})
	if !resp.OK || follow != nil || resp.State != Offen {
		t.Fatalf("open: %+v", resp)
	}
	if got := settle(e, sys); !reflect.DeepEqual(got, openNames) {
		t.Fatalf("open effects %v, want %v", got, openNames)
	}
	if !st.rec.Grant {
		t.Fatal("the grant was not persisted")
	}

	// Jules connects.
	clk.advance(time.Second)
	sys.accepts = []Accepted{{User: SupportUser, Remote: "100.101.102.103", Port: 50000}}
	sys.setSessions(200)
	e.Tick()
	if got := settle(e, sys); !reflect.DeepEqual(got, []string{"banner-on"}) {
		t.Fatalf("connect effects %v, want [banner-on]", got)
	}
	if sys.banner == nil || !sys.banner.Since.Equal(clk.t) || sys.banner.Conns != 1 {
		t.Fatalf("banner %+v", sys.banner)
	}
	resp, _ = e.Command(owner, Request{Cmd: CmdHeartbeat, Args: map[string]string{"banner": "shown"}})
	if resp.State != Verbunden || resp.Banner == nil {
		t.Fatalf("heartbeat while connected: %+v", resp)
	}
	if v := e.State().Rec.Visit; v == nil || v.Conns[0].Remote != "100.101.102.103" {
		t.Fatalf("visit %+v, want the remote from the accept line", v)
	}

	// jules-support may not widen anything.
	for _, cmd := range []Command{CmdOpen, CmdMode, CmdRepair, CmdRemove} {
		resp, follow := e.Command(support, Request{Cmd: cmd, Args: map[string]string{"mode": "staendig"}})
		if resp.OK || resp.ErrKey != ErrKeyNotAllowed || follow != nil {
			t.Fatalf("jules-support %s: %+v", cmd, resp)
		}
	}
	if got := settle(e, sys); len(got) != 0 {
		t.Fatalf("refused commands had effects: %v", got)
	}

	// "fertig" from his session: answered first, then closed.
	resp, follow = e.Command(support, Request{Cmd: CmdFertig})
	if !resp.OK || follow == nil {
		t.Fatalf("fertig: %+v", resp)
	}
	if got := settle(e, sys); len(got) != 0 {
		t.Fatalf("fertig acted before its answer was sent: %v", got)
	}
	follow()
	want := append(append([]string{"banner-off"}, closeNames...), "observe")
	if got := settle(e, sys); !reflect.DeepEqual(got, want) {
		t.Fatalf("fertig effects %v, want %v", got, want)
	}
	c := e.State()
	if c.State() != Zu || c.Rec.Grant || len(c.Rec.History) != 1 || c.Rec.History[0].EndReason != ReasonFertig {
		t.Fatalf("after fertig: state %s grant %t history %+v", c.State(), c.Rec.Grant, c.Rec.History)
	}
	if len(c.Rec.Drift) != 0 {
		t.Fatalf("tamper check found drift on an unchanged machine: %+v", c.Rec.Drift)
	}

	// The session's connection goes away on the machine: no state change,
	// only the sweep of what is left of jules-support (support-gate.md r5).
	sys.setSessions()
	clk.advance(time.Second)
	e.Tick()
	if got := settle(e, sys); !reflect.DeepEqual(got, []string{string(ActEndSupportProcesses)}) {
		t.Fatalf("the ended connection caused effects %v, want only the sweep", got)
	}
}

// The record is persisted before any effect: when it cannot be written,
// her open does not open the machine, it closes it.
func TestEngineUnwritableRecordStaysClosed(t *testing.T) {
	e, sys, st, clk := newTestEngine(t, ModeAufAnfrage, false)
	st.saveErr = errors.New("disk full")
	e.Command(owner, Request{Cmd: CmdOpen})
	got := settle(e, sys)
	if containsStr(got, string(ActSshdStart)) || containsStr(got, string(ActBlockOff)) {
		t.Fatalf("opened although the record could not be written: %v", got)
	}
	if !reflect.DeepEqual(got, closeNames) {
		t.Fatalf("effects %v, want the close order %v", got, closeNames)
	}
	if e.State().State() != Zu {
		t.Fatalf("state %s, want zu when the record is unwritable", e.State().State())
	}
	// The permit side: with the store back, her open opens.
	st.saveErr = nil
	e.Command(owner, Request{Cmd: CmdOpen})
	if e.State().Rec.Grant != true || !st.rec.Grant {
		t.Fatal("her open after the store recovered did not persist the grant")
	}
	// The gate re-opens only after FaultHold, on a fresh healthy verdict.
	settle(e, sys)
	clk.advance(FaultHold - time.Second)
	e.Tick()
	if got := settle(e, sys); len(got) != 0 {
		t.Fatalf("opened inside the fault hold: %v", got)
	}
	clk.advance(time.Second)
	e.Tick()
	if got := settle(e, sys); !reflect.DeepEqual(got, openNames) {
		t.Fatalf("after the fault hold: %v, want %v", got, openNames)
	}
}

// In ständig a broken opening effect is retried at the FaultHold pace, not every tick.
func TestEngineOpenFailureRetriesSlowlyInStaendig(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeStaendig, false)
	settle(e, sys)
	sys.fail = map[string]error{string(ActBlockOff): errors.New("rule not found")}
	e.Command(owner, Request{Cmd: CmdLock})
	e.Command(owner, Request{Cmd: CmdOpen})
	settle(e, sys)
	starts := 0
	for i := 0; i < 90; i++ {
		clk.advance(time.Second)
		e.Tick()
		for _, c := range settle(e, sys) {
			if c == string(ActSshdStart) {
				starts++
			}
		}
	}
	if starts < 2 || starts > 4 {
		t.Fatalf("%d open attempts in 90 s, want one per %s", starts, FaultHold)
	}
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// An opening step that fails closes the gate (fail closed).
func TestEngineOpenFailureCloses(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	sys.fail = map[string]error{string(ActBlockOff): errors.New("rule not found")}
	e.Command(owner, Request{Cmd: CmdOpen})
	got := settle(e, sys)
	want := append(append([]string{}, openNames...), closeNames...)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effects %v, want %v", got, want)
	}
	c := e.State()
	if c.State() != Zu || c.Rec.Grant || c.Rec.LastClose != "open-failed" {
		t.Fatalf("after a failed open: state %s grant %t last close %q", c.State(), c.Rec.Grant, c.Rec.LastClose)
	}
}

// A deaf watch closes within DeafAfter, and a session in that time is ended.
func TestEngineDeafWatchCloses(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	settle(e, sys)
	sys.acceptErr = errors.New("OpenSSH/Operational: access denied")
	for i := 0; i < 9; i++ {
		clk.advance(time.Second)
		e.Tick()
	}
	if got := settle(e, sys); len(got) != 0 {
		t.Fatalf("closed before DeafAfter: %v", got)
	}
	clk.advance(time.Second)
	e.Tick()
	if got := settle(e, sys); !reflect.DeepEqual(got, closeNames) {
		t.Fatalf("after DeafAfter: %v, want %v", got, closeNames)
	}
	if c := e.State(); c.State() != Zu || c.Rec.Grant || c.Rec.LastClose != ReasonWatchDeaf {
		t.Fatalf("state %s grant %t last close %q", c.State(), c.Rec.Grant, c.Rec.LastClose)
	}
}

// Her helper never acknowledges the banner while Jules is connected: closed
// after HelperGrace, and the visit is shown to her later.
func TestEngineHelperUnreachableCloses(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	clk.advance(time.Second)
	sys.setSessions(200)
	e.Tick()
	settle(e, sys)
	// The grace runs from the first tick that sees the connection.
	for i := 0; i < 16; i++ {
		clk.advance(time.Second)
		e.Command(owner, Request{Cmd: CmdHeartbeat}) // alive, but no banner shown
		e.Tick()
	}
	got := settle(e, sys)
	if !containsStr(got, string(ActSshdStop)) {
		t.Fatalf("no close after %s without acknowledgment: %v", HelperGrace, got)
	}
	c := e.State()
	if c.State() != Zu || c.Rec.LastClose != ReasonHelperUnreachable || len(c.Rec.PendingNotices()) != 1 {
		t.Fatalf("state %s last close %q notices %d", c.State(), c.Rec.LastClose, len(c.Rec.PendingNotices()))
	}
}

// Boot with a grant: nothing opens before the watch is healthy, and the
// watch is armed only once the EventLog service runs.
func TestEngineBootWaitsForWatch(t *testing.T) {
	sys := &fakeSystem{eventLogOn: false}
	st := &memStore{rec: Record{V: RecordVersion, Mode: ModeAufAnfrage, Grant: true}, has: true}
	clk := &clock{t: t0}
	e, err := NewEngine(Config{Identity: testID, Offered: []Mode{ModeAufAnfrage}}, sys, st, clk.now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	if got := settle(e, sys); len(got) != 0 {
		t.Fatalf("boot with a grant acted before the watch: %v", got)
	}
	for i := 0; i < 30; i++ {
		clk.advance(time.Second)
		e.Tick()
	}
	if got := settle(e, sys); len(got) != 0 {
		t.Fatalf("acted while the EventLog service was not running: %v", got)
	}
	sys.eventLogOn = true
	clk.advance(time.Second)
	e.Tick()
	if got := settle(e, sys); !reflect.DeepEqual(got, openNames) {
		t.Fatalf("watch healthy: %v, want %v", got, openNames)
	}
}

// Boot without a grant re-asserts zu; a missing record keeps the gate closed.
func TestEngineBootClosed(t *testing.T) {
	sys := &fakeSystem{eventLogOn: true}
	e0, err := NewEngine(Config{Identity: testID}, sys, &memStore{}, (&clock{t: t0}).now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	if got := settle(e0, sys); !reflect.DeepEqual(got, closeNames) {
		t.Fatalf("boot without a record: %v, want %v", got, closeNames)
	}

	bad := &badStore{}
	sys = &fakeSystem{eventLogOn: true}
	e, _ := NewEngine(Config{Identity: testID}, sys, bad, (&clock{t: t0}).now, testTimeouts)
	if got := settle(e, sys); !reflect.DeepEqual(got, closeNames) {
		t.Fatalf("boot with an unreadable record: %v, want %v", got, closeNames)
	}
	if c := e.State(); c.Open() || len(c.Rec.Findings) == 0 {
		t.Fatalf("unreadable record: open %t findings %+v, want closed with a finding", c.Open(), c.Rec.Findings)
	}
}

type badStore struct{ memStore }

func (b *badStore) Load() (Record, error) {
	return Record{}, errors.New("record unreadable: invalid character")
}

func TestEngineModeAndOffer(t *testing.T) {
	e, _, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	e.cfg.Offered = []Mode{ModeAufAnfrage}
	resp, _ := e.Command(owner, Request{Cmd: CmdMode, Args: map[string]string{"mode": "staendig"}})
	if resp.OK || resp.ErrKey != ErrKeyModeNotOffered {
		t.Fatalf("ständig not offered: %+v", resp)
	}
	e.cfg.Offered = []Mode{ModeAufAnfrage, ModeStaendig}
	resp, _ = e.Command(owner, Request{Cmd: CmdMode, Args: map[string]string{"mode": "staendig"}})
	if !resp.OK || resp.Mode != ModeStaendig || resp.State != Offen {
		t.Fatalf("ständig offered: %+v", resp)
	}
}

func TestEngineOtherAdminLogged(t *testing.T) {
	e, _, st, _ := newTestEngine(t, ModeAufAnfrage, false)
	it := Caller{SID: "S-1-5-21-1000-2000-3000-1010", Class: CallerOtherAdmin}
	resp, _ := e.Command(it, Request{Cmd: CmdOpen})
	if !resp.OK {
		t.Fatalf("her IT's open: %+v", resp)
	}
	a := st.rec.AdminActions
	if len(a) != 1 || a[0].SID != it.SID || a[0].Cmd != CmdOpen {
		t.Fatalf("admin actions %+v, want her IT's open logged", a)
	}
	// Her own commands are not logged as admin actions.
	e.Command(owner, Request{Cmd: CmdLock})
	if len(st.rec.AdminActions) != 1 {
		t.Fatalf("her own command was logged: %+v", st.rec.AdminActions)
	}
	// A visitor gets nothing, and nothing is logged.
	resp, _ = e.Command(Caller{SID: "S-1-5-21-1000-2000-3000-1011", Class: CallerOther}, Request{Cmd: CmdStatus})
	if resp.OK || resp.ErrKey != ErrKeyNotAllowed {
		t.Fatalf("visitor status: %+v", resp)
	}
}

// After a visit the tamper check runs: a planted drift is shown to her.
func TestEngineTamperFindingShown(t *testing.T) {
	e, sys, _, clk := newTestEngine(t, ModeAufAnfrage, true)
	sys.observed = setupFingerprint()
	sys.observed.BlockEnabled = false // the gate is open: the block rule off, as expected
	sys.observed.ModeAndGrant = "ignored: the engine reads it from the record"
	sys.observed.AdminMembers = append(sys.observed.AdminMembers, "S-1-5-21-9-9-9-1099")
	clk.advance(time.Second)
	sys.setSessions(200)
	e.Tick()
	clk.advance(time.Second)
	sys.setSessions()
	e.Tick()
	settle(e, sys) // the visit's tamper check runs in the effect worker
	resp, _ := e.Command(owner, Request{Cmd: CmdStatus})
	if len(resp.Drift) != 1 || resp.Drift[0].Field != "admin_members" {
		t.Fatalf("drift %+v, want one finding on admin_members", resp.Drift)
	}
	// Repair, then the check is clean.
	sys.mu.Lock()
	sys.observed.AdminMembers = setupFingerprint().AdminMembers
	sys.mu.Unlock()
	if resp, _ = e.Command(owner, Request{Cmd: CmdRepair}); !resp.OK {
		t.Fatalf("repair refused: %+v", resp)
	}
	settle(e, sys)
	if resp, _ = e.Command(owner, Request{Cmd: CmdStatus}); len(resp.Drift) != 0 {
		t.Fatalf("after repair: %+v", resp)
	}
	// Repair restores the rule as the current state wants it: the gate is
	// open (a grant), so the block rule stays off; the setup's own value
	// (on) would have closed her open access behind her back.
	if sys.repaired == nil || sys.repaired.BlockEnabled || sys.repaired.SshdConfigSHA256 != setupFingerprint().SshdConfigSHA256 {
		t.Fatalf("repair asked for %+v", sys.repaired)
	}
}

// A repair that fails leaves the finding shown and is logged; the answer to
// "repair" only says it was accepted (the worker repairs outside the lock).
func TestEngineRepairFailureKeepsFinding(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	sys.mu.Lock()
	sys.observed.DefaultShell = `C:\Users\anna\AppData\Local\pwsh.exe`
	sys.fail = map[string]error{"repair": errors.New("access denied")}
	sys.mu.Unlock()
	e.tamperCheck()
	if resp, _ := e.Command(owner, Request{Cmd: CmdRepair}); !resp.OK {
		t.Fatalf("repair not accepted: %+v", resp)
	}
	settle(e, sys)
	resp, _ := e.Command(owner, Request{Cmd: CmdStatus})
	if len(resp.Drift) != 1 || resp.Drift[0].Field != "default_shell" {
		t.Fatalf("after a failed repair: drift %+v, want default_shell still shown", resp.Drift)
	}
	sys.mu.Lock()
	logged := strings.Join(sys.logs, "\n")
	sys.mu.Unlock()
	if !strings.Contains(logged, "repair: access denied") {
		t.Fatalf("the failed repair was not logged: %q", logged)
	}
}

// The record on disk changed outside her pipe commands: shown.
func TestEngineTamperRecordChangedOutside(t *testing.T) {
	e, sys, st, _ := newTestEngine(t, ModeAufAnfrage, false)
	sys.observed = setupFingerprint()
	st.rec.Mode = ModeStaendig // written by someone else, behind the gate's back
	e.tamperCheck()
	d := e.State().Rec.Drift
	if len(d) != 1 || d[0].Field != "mode_and_grant" {
		t.Fatalf("drift %+v, want mode_and_grant", d)
	}
}

func TestEngineShutdownKeepsGrant(t *testing.T) {
	e, sys, st, _ := newTestEngine(t, ModeAufAnfrage, true)
	settle(e, sys)
	e.Shutdown()
	if got := settle(e, sys); !reflect.DeepEqual(got, closeNames) {
		t.Fatalf("shutdown effects %v, want %v", got, closeNames)
	}
	if !st.rec.Grant {
		t.Fatal("shutdown dropped the grant; it survives the reboot")
	}
}

func TestEngineSessionChange(t *testing.T) {
	e, sys, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	sys.helperStart = nil
	// Another user's session never makes her present or starts her helper.
	e.SessionChange(2, "S-1-5-21-1000-2000-3000-1011", true)
	if len(sys.helperStart) != 0 {
		t.Fatal("helper started in another user's session")
	}
	e.SessionChange(1, testID.OwnerSID, false)
	if e.State().Present {
		t.Fatal("her lock left her present")
	}
	e.SessionChange(3, testID.OwnerSID, true)
	if !e.State().Present || !reflect.DeepEqual(sys.helperStart, []uint32{3}) {
		t.Fatalf("her unlock: present %t helper %v", e.State().Present, sys.helperStart)
	}
}

func TestEngineResponseNeverHoldsGerman(t *testing.T) {
	e, _, _, _ := newTestEngine(t, ModeAufAnfrage, false)
	resp, _ := e.Command(Caller{Class: CallerOther}, Request{Cmd: CmdOpen})
	if !strings.HasPrefix(resp.ErrKey, "fernwartung.fehler.") {
		t.Fatalf("error %q is not a catalog key", resp.ErrKey)
	}
}
