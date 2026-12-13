package helper

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

type fakePipe struct {
	reqs []gate.Request
	resp gate.Response
	err  error
}

func (p *fakePipe) Call(r gate.Request) (gate.Response, error) {
	p.reqs = append(p.reqs, r)
	return p.resp, p.err
}

type fakeDisplay struct {
	shown []Rendered
	ack   bool
}

func (d *fakeDisplay) Show(r Rendered) {
	d.shown = append(d.shown, r)
	d.ack = r.Banner != nil // like the real display: acknowledged once it is up
}

func (d *fakeDisplay) BannerAcknowledged() bool { return d.ack }

func (d *fakeDisplay) last() Rendered {
	if len(d.shown) == 0 {
		return Rendered{}
	}
	return d.shown[len(d.shown)-1]
}

func newLoop(t *testing.T, first gate.Response) (*Loop, *fakePipe, *fakeDisplay) {
	t.Helper()
	p, d := &fakePipe{resp: first}, &fakeDisplay{}
	return &Loop{Pipe: p, Display: d, Catalog: testCatalog(t),
		Now: func() time.Time { return now }, Loc: zurich, Log: func(string) {}}, p, d
}

func (l *Loop) steps(n int) {
	for i := 0; i < n; i++ {
		l.Step()
	}
}

func heartbeats(reqs []gate.Request) (all, acked int) {
	for _, r := range reqs {
		if r.Cmd == gate.CmdHeartbeat {
			all++
			if r.Args["banner"] == "shown" {
				acked++
			}
		}
	}
	return
}

var connected = gate.Response{OK: true, State: gate.Verbunden, Banner: &gate.Banner{Since: now.Add(-time.Minute), Conns: 1}}

// While offen nothing shows and no heartbeat claims a banner.
func TestLoopShowsNothingWhileOpen(t *testing.T) {
	l, p, d := newLoop(t, gate.Response{OK: true, State: gate.Offen, Granted: true})
	l.steps(3)
	if all, acked := heartbeats(p.reqs); all != 3 || acked != 0 {
		t.Fatalf("heartbeats %d, acknowledged %d; want 3 and none", all, acked)
	}
	for _, r := range d.shown {
		if r.Banner != nil || r.Notice != nil {
			t.Fatalf("something showed while offen: %+v", r)
		}
	}
}

// The banner shows on the first answer that reports a visit; the heartbeat
// acknowledges it from the next one on, and only while it is up.
func TestLoopBannerAndAcknowledgment(t *testing.T) {
	l, p, d := newLoop(t, gate.Response{OK: true, State: gate.Offen})
	l.Step()
	p.resp = connected
	l.Step()
	if d.last().Banner == nil {
		t.Fatal("no banner while verbunden")
	}
	l.steps(2)
	if _, acked := heartbeats(p.reqs); acked != 2 {
		t.Fatalf("%d heartbeats acknowledged, want 2 (only those after the banner went up): %+v", acked, p.reqs)
	}
	// The banner lost behind her back: no acknowledgment, so the gate
	// closes after its grace.
	d.ack = false
	n := len(p.reqs)
	l.Step()
	if p.reqs[n].Args["banner"] == "shown" {
		t.Fatal("acknowledged a banner that is not up")
	}
	p.resp = gate.Response{OK: true, State: gate.Zu}
	l.Step()
	if d.last().Banner != nil {
		t.Fatal("the banner stayed after the visit ended")
	}
}

// Trennen sends her Sperren with reason trennen.
func TestLoopTrennen(t *testing.T) {
	l, p, _ := newLoop(t, connected)
	l.Act(Action{Kind: ActTrennen})
	if len(p.reqs) != 1 || p.reqs[0].Cmd != gate.CmdLock || p.reqs[0].Args["reason"] != gate.ReasonTrennen {
		t.Fatalf("requests %+v, want one lock with reason=%s", p.reqs, gate.ReasonTrennen)
	}
}

// Closing the window acknowledges exactly the visits it showed; closing an
// empty one sends nothing.
func TestLoopNoticeClosed(t *testing.T) {
	l, p, d := newLoop(t, gate.Response{OK: true, State: gate.Zu,
		Notices: []gate.Visit{{From: now.Add(-2 * time.Hour), To: now.Add(-time.Hour)}}, NoticesTotal: 1})
	l.Step()
	if n := d.last().Notice; n == nil || n.Count != 1 {
		t.Fatalf("notice %+v, want one visit", n)
	}
	p.reqs = nil
	l.Act(Action{Kind: ActNoticeClosed, Count: d.last().Notice.Count})
	l.Act(Action{Kind: ActNoticeClosed, Count: 0})
	if len(p.reqs) != 1 || p.reqs[0].Cmd != gate.CmdAbsenceAck || p.reqs[0].Args["count"] != "1" {
		t.Fatalf("requests %+v, want one absence-ack count=1", p.reqs)
	}
}

// An unreachable or refusing gate leaves what is shown as it is: the helper
// never hides the banner on its own.
func TestLoopKeepsBannerWhenGateFails(t *testing.T) {
	l, p, d := newLoop(t, connected)
	l.Step()
	p.resp, p.err = gate.Response{}, errors.New("pipe broken")
	l.steps(2)
	if d.last().Banner == nil {
		t.Fatal("the banner went away because the gate did not answer")
	}
	p.resp, p.err = gate.Response{OK: false, ErrKey: gate.ErrKeyInternal, State: gate.Zu}, nil
	l.Step()
	if d.last().Banner == nil {
		t.Fatal("the banner went away on a refusal")
	}
}

// Run asks at once, at each tick and after each click, and hides all when
// it stops.
func TestLoopRun(t *testing.T) {
	l, p, d := newLoop(t, connected)
	tick, actions := make(chan time.Time), make(chan Action)
	l.Tick, l.Actions = tick, actions
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.Run(ctx) }()
	tick <- time.Time{}
	actions <- Action{Kind: ActTrennen}
	tick <- time.Time{} // taken only after the click's step ended
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run: %v", err)
	}
	var cmds []gate.Command
	for _, r := range p.reqs {
		cmds = append(cmds, r.Cmd)
	}
	want := []gate.Command{gate.CmdHeartbeat, gate.CmdHeartbeat, gate.CmdLock, gate.CmdHeartbeat, gate.CmdHeartbeat}
	if len(cmds) != len(want) {
		t.Fatalf("requests %v, want %v", cmds, want)
	}
	for i := range want {
		if cmds[i] != want[i] {
			t.Fatalf("requests %v, want %v", cmds, want)
		}
	}
	if last := d.last(); last.Banner != nil || last.Notice != nil {
		t.Fatalf("still shown after Run stopped: %+v", last)
	}
}

// The gate's answer carries her form of address; without one the helper
// speaks Sie, as her window does.
func TestLoopAddress(t *testing.T) {
	away := []gate.Visit{{From: now.Add(-2 * time.Hour), To: now.Add(-time.Hour)}}
	for addr, intro := range map[string]string{
		"":    "Während Sie weg waren, war Jules mit Ihrem Computer verbunden:",
		"Sie": "Während Sie weg waren, war Jules mit Ihrem Computer verbunden:",
		"du":  "Während du weg warst, war Jules mit deinem Computer verbunden:",
	} {
		l, _, d := newLoop(t, gate.Response{OK: true, State: gate.Zu, Address: addr, Notices: away, NoticesTotal: 1})
		l.Step()
		if n := d.last().Notice; n == nil || n.Intro != intro {
			t.Errorf("address %q: notice %+v, want the intro %q", addr, n, intro)
		}
	}
}
