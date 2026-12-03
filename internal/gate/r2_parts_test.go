package gate

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGuard is the guard's machine for the composition tests.
type fakeGuard struct {
	mu         sync.Mutex
	running    bool
	readErr    error
	answers    bool
	blockBlock chan struct{} // the block step hangs until closed
	calls      []string
	at         []time.Time
	logs       []string
}

func (g *fakeGuard) record(s string) {
	g.mu.Lock()
	g.calls = append(g.calls, s)
	g.at = append(g.at, time.Now())
	g.mu.Unlock()
}
func (g *fakeGuard) SshdRunning() (bool, error) { return g.running, g.readErr }
func (g *fakeGuard) GateAnswers(time.Duration) bool {
	g.record("status")
	return g.answers
}
func (g *fakeGuard) SshdStop() error { g.record(string(ActSshdStop)); return nil }
func (g *fakeGuard) EndSupportProcesses() error {
	g.record(string(ActEndSupportProcesses))
	return nil
}
func (g *fakeGuard) Block(on bool) error {
	g.record(string(ActBlockOn))
	if g.blockBlock != nil {
		<-g.blockBlock
	}
	return nil
}
func (g *fakeGuard) Log(msg string) {
	g.mu.Lock()
	g.logs = append(g.logs, msg)
	g.mu.Unlock()
}
func (g *fakeGuard) taken() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.calls...)
}

// guardCloseCalls is GuardClose's calls in CloseOrder; the sweep is a
// second EndSupportProcesses.
func guardCloseCalls() []string {
	return []string{string(ActBlockOn), string(ActEndSupportProcesses), string(ActSshdStop), string(ActEndSupportProcesses)}
}

// Finding 1 and r5: the guard closes in CloseOrder (block rule on first),
// and a hung block step holds the next one back only for its head start,
// never for its deadline; the guard still returns within the deadline.
func TestGuardRunOrderAndHeadStart(t *testing.T) {
	g := &fakeGuard{running: true, answers: false, blockBlock: make(chan struct{})}
	defer close(g.blockBlock)
	start := time.Now()
	r := GuardRun(g, 30*time.Millisecond, 300*time.Millisecond)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("the guard took %s with a hung block step", d)
	}
	if got, want := g.taken(), append([]string{"status"}, guardCloseCalls()...); !reflect.DeepEqual(got, want) {
		t.Fatalf("guard calls %v, want %v", got, want)
	}
	g.mu.Lock()
	gap := g.at[2].Sub(g.at[1]) // the block step to the process end
	g.mu.Unlock()
	if gap > 200*time.Millisecond {
		t.Fatalf("the process end waited %s for the hung block step; the head start is 30ms", gap)
	}
	if !r.Closed || len(r.Errs) != 1 || !errors.Is(r.Errs[0], ErrTimeout) || !strings.HasPrefix(r.Errs[0].Error(), string(ActBlockOn)) {
		t.Fatalf("result %+v, want closed with the block step timed out", r)
	}
}

// An sshd whose state cannot be read counts as running: the guard closes.
func TestGuardRunClosesWhenBlind(t *testing.T) {
	g := &fakeGuard{readErr: errors.New("access denied")}
	r := GuardRun(g, time.Second, time.Second)
	if got := g.taken(); !r.Closed || !reflect.DeepEqual(got, guardCloseCalls()) {
		t.Fatalf("blind guard: closed %t calls %v, want %v without asking the gate", r.Closed, got, guardCloseCalls())
	}
}

// The permit side: a gate that answers, or a stopped sshd, is left alone.
func TestGuardRunLeavesWorkingGate(t *testing.T) {
	for _, g := range []*fakeGuard{{running: true, answers: true}, {running: false}} {
		if r := GuardRun(g, time.Second, time.Second); r.Closed {
			t.Fatalf("guard closed with running=%t answers=%t", g.running, g.answers)
		}
		for _, c := range g.taken() {
			if c != "status" {
				t.Fatalf("guard acted (%s) on a working gate", c)
			}
		}
	}
}

func TestBounded(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	start := time.Now()
	err := boundedErr(50*time.Millisecond, func() error { <-block; return nil })
	if !errors.Is(err, ErrTimeout) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("boundedErr: %v after %s", err, time.Since(start))
	}
	if err := boundedErr(time.Second, func() error { return errors.New("x") }); err == nil || errors.Is(err, ErrTimeout) {
		t.Fatalf("a fast failure came back as %v", err)
	}
}

// Finding 4: the pipe's DACL gives no one but SYSTEM the right to create a
// pipe instance, and names only accounts.
func TestPipeSDDLMaskAndAccounts(t *testing.T) {
	s, err := PipeSDDL(testID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "GRGW") || strings.Count(s, ";"+pipeAccess+";") != 3 {
		t.Fatalf("SDDL %s: want the mask %s on BA, her and jules-support, and no GRGW", s, pipeAccess)
	}
	for _, sid := range []string{LocalSystemSID, "S-1-5-32-544", "S-1-1-0", "S-1-5-11", "S-1-5-21-1"} {
		if _, err := PipeSDDL(Identity{OwnerSID: sid, SupportSID: testID.SupportSID}); err == nil {
			t.Errorf("owner %s accepted; only an account's SID may be named", sid)
		}
	}
	for _, sid := range []string{testID.OwnerSID, "S-1-12-1-1111111111-2222222222-3333333333-4444444444"} {
		if !ValidAccountSID(sid) {
			t.Errorf("account %s refused", sid)
		}
	}
}

// Finding 8: a remote address is an address, a CIDR or a range, nothing else.
func TestValidAddressSpec(t *testing.T) {
	for _, s := range []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48", "100.101.102.103", "100.64.0.1-100.64.0.9"} {
		if !ValidAddressSpec(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{"", "any", "100.64.0.0/10'; Remove-Item C:\\", "100.64.0.0/10\u2019", "1.2.3.4-", "LocalSubnet"} {
		if ValidAddressSpec(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

// Finding 3: a visit keeps at most ConnKeep ended connections and counts the
// rest; active ones are never dropped.
func TestVisitTrimKeepsActive(t *testing.T) {
	v := Visit{From: at(0)}
	for i := 0; i < ConnKeep+5; i++ {
		v.Conns = append(v.Conns, Conn{ID: "ended", From: at(i), To: at(i + 1)})
	}
	v.Conns = append(v.Conns, Conn{ID: "active-1", From: at(50)}, Conn{ID: "active-2", From: at(51)})
	v.trim()
	if v.ConnsElided != 5 || len(v.Conns) != ConnKeep+2 || v.activeCount() != 2 {
		t.Fatalf("after trim: %d conns, %d elided, %d active", len(v.Conns), v.ConnsElided, v.activeCount())
	}
	if !v.Conns[0].From.Equal(at(5)) {
		t.Fatal("trim dropped the newest ended connections instead of the oldest")
	}
}

func TestRecordLogAdminCap(t *testing.T) {
	var r Record
	for i := 0; i < AdminActionsCap+7; i++ {
		r.LogAdmin(AdminAction{At: at(i), Cmd: CmdOpen})
	}
	if len(r.AdminActions) != AdminActionsCap || !r.AdminActions[0].At.Equal(at(7)) {
		t.Fatalf("%d admin actions, oldest at %v", len(r.AdminActions), r.AdminActions[0].At)
	}
}

func TestClipKeepsUTF8(t *testing.T) {
	s := "x" + strings.Repeat("ä", DriftTextMax) // the cut at DriftTextMax falls inside an "ä"
	c := clip(s)
	if len(c) > DriftTextMax+len("…") || !strings.HasSuffix(c, "…") || !utf8Valid(c) {
		t.Fatalf("clip gave %d bytes, valid %t", len(c), utf8Valid(c))
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }
