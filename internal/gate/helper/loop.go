package helper

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// PollEvery is how often the helper asks the gate. It is shorter than the
// gate's HeartbeatEvery (5 s) so the banner follows a login within about a
// second of the accept line (P7: the accept event about 1.1 s after the
// connect).
const PollEvery = time.Second

// Pipe is the gate as the helper reaches it.
type Pipe interface {
	Call(gate.Request) (gate.Response, error)
}

// Display shows what she sees. Show replaces everything shown; an empty
// Rendered hides all.
type Display interface {
	Show(Rendered)
	// BannerAcknowledged reports whether the banner is up where she can see
	// it: visible, topmost, not minimized, on her current desktop.
	BannerAcknowledged() bool
}

// ActionKind is one of her clicks.
type ActionKind int

const (
	// ActTrennen is the banner's "Trennen": her Sperren, held across a reboot.
	ActTrennen ActionKind = iota + 1
	// ActNoticeClosed: she closed the "Jules war verbunden" window.
	ActNoticeClosed
)

// Action is one of her clicks, with the count of visits the window showed.
type Action struct {
	Kind  ActionKind
	Count int
}

// Loop asks the gate, shows its answer and sends her clicks.
type Loop struct {
	Pipe    Pipe
	Display Display
	Catalog *i18n.Catalog
	Actions <-chan Action
	Tick    <-chan time.Time // PollEvery in production
	Now     func() time.Time
	Loc     *time.Location
	Log     func(string)
}

// Run asks the gate at once, then at every tick and after each click, until
// ctx ends; then it hides everything.
//
// When the gate cannot be asked, or refuses, what is shown stays as it is:
// the helper never hides a banner on its own. If it cannot show or
// acknowledge the banner, the gate closes after its grace (fail closed).
func (l *Loop) Run(ctx context.Context) error {
	l.Step()
	for {
		select {
		case <-ctx.Done():
			l.Display.Show(Rendered{})
			return ctx.Err()
		case <-l.Tick:
			l.Step()
		case a := <-l.Actions:
			l.Act(a)
			l.Step()
		}
	}
}

// Step sends the heartbeat and shows the answer.
func (l *Loop) Step() {
	req := gate.Request{Cmd: gate.CmdHeartbeat}
	if l.Display.BannerAcknowledged() {
		req.Args = map[string]string{"banner": "shown"}
	}
	resp, ok := l.call(req)
	if !ok {
		return
	}
	r, err := Render(Decide(resp, l.Now(), l.Loc), l.Catalog.For(i18n.Address(resp.Address)))
	if err != nil {
		l.Log(fmt.Sprintf("texts: %v", err))
		return
	}
	l.Display.Show(r)
}

// Act sends one of her clicks.
func (l *Loop) Act(a Action) {
	switch a.Kind {
	case ActTrennen:
		l.call(gate.Request{Cmd: gate.CmdLock, Args: map[string]string{"reason": gate.ReasonTrennen}})
	case ActNoticeClosed:
		if a.Count > 0 {
			l.call(gate.Request{Cmd: gate.CmdAbsenceAck, Args: map[string]string{"count": strconv.Itoa(a.Count)}})
		}
	}
}

func (l *Loop) call(req gate.Request) (gate.Response, bool) {
	resp, err := l.Pipe.Call(req)
	if err != nil {
		l.Log(fmt.Sprintf("%s: %v", req.Cmd, err))
		return gate.Response{}, false
	}
	if !resp.OK {
		l.Log(fmt.Sprintf("%s refused: %s", req.Cmd, resp.ErrKey))
		return gate.Response{}, false
	}
	return resp, true
}
