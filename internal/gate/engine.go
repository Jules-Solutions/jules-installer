package gate

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Config is what setup writes for the gate (in production
// %ProgramData%\Jules Solutions\gate\config.json, Administrators and SYSTEM
// only): the two accounts, the modes her profile offers, and the
// fingerprint recorded at setup.
type Config struct {
	Identity
	Offered  []Mode      `json:"offered"`
	Baseline Fingerprint `json:"baseline"`
	// Address is her form of address from her profile (du or sie), which
	// setup writes (t32). Her helper cannot read this file, so the gate
	// passes it on in every response for the helper's texts (t31). It is
	// parsed when the config loads: "Sie" reads as sie, and a value that is
	// neither refuses the config. Absent, her helper and window use Sie.
	Address i18n.Address `json:"address,omitempty"`
}

// RecordStore loads and saves the record.
type RecordStore interface {
	Load() (Record, error)
	Save(Record) error
}

// asideMover is a store that can keep an unreadable record as evidence.
type asideMover interface {
	MoveAside(now time.Time) (string, error)
}

// Caller is the identity of a pipe client, as the pipe server read it from
// the client's token.
type Caller struct {
	SID   string
	Class CallerClass
}

// ActRepair is the engine's own effect for her "Reparieren"; Step never emits it.
const ActRepair ActionKind = "repair"

// Engine ties the state machine to the machine.
//
// Under its lock it only decides: it runs Step, persists the new record and
// queues the effects. Two lanes apply them outside the lock, each effect
// within its time bound (see "the effect lanes"): a hung firewall call never
// stops the watch's ticks, her Sperren or Jules's "fertig", and a close never
// waits behind a check, a repair or an opening step.
type Engine struct {
	mu         sync.Mutex
	cfg        Config
	sys        System
	store      RecordStore
	now        func() time.Time
	tmo        Timeouts
	core       Core
	watch      Watch
	sessions   []Conn               // the last reading of jules-support's sessions
	confirmed  map[string]time.Time // accept lines of jules-support by remote address and port, when read
	firstSeen  map[string]time.Time // when each connection to port 22 was first read, for UnconfirmedAfter
	lastConns  int                  // connections to port 22 at the last reading
	herSession uint32               // her session id while she is known present, for sign-out events without a user
	herKnown   bool

	closeLane, mainLane     *lane
	observing, observeAgain atomic.Bool   // the tamper check's observation, one at a time
	closeGen                atomic.Uint64 // counts the closes queued, so a step knows one overtook it

	connBusy, acceptBusy, evlogBusy atomic.Bool // a read still running from an earlier tick
}

// NewEngine loads the record, starts the effect lanes and handles the
// boot. A missing record means setup has not finished: the gate stays
// closed. An unreadable record is moved aside as evidence, shown to her as a
// finding until a repair, and the gate stays closed.
func NewEngine(cfg Config, sys System, store RecordStore, now func() time.Time, tmo ...Timeouts) (*Engine, error) {
	if now == nil {
		now = time.Now
	}
	e := &Engine{cfg: cfg, sys: sys, store: store, now: now, tmo: DefaultTimeouts, closeLane: newLane(), mainLane: newLane(), confirmed: map[string]time.Time{}, firstSeen: map[string]time.Time{}}
	if len(tmo) > 0 {
		e.tmo = tmo[0]
	}
	rec, err := store.Load()
	switch {
	case err == nil:
	case errors.Is(err, ErrNoRecord):
		rec = Record{V: RecordVersion, Mode: ModeNicht}
	default:
		got := err.Error()
		if m, ok := store.(asideMover); ok {
			if dst, merr := m.MoveAside(now()); merr == nil {
				got += " (kept as " + dst + ")"
			}
		}
		rec = Record{V: RecordVersion, Mode: ModeNicht, Findings: []Drift{{Field: "record", Want: "lesbar", Got: clip(got)}}}
		sys.Log("record unreadable, the gate stays closed: " + got)
	}
	e.core = Core{Rec: rec}
	go e.closeLane.loop(e.runClose)
	go e.mainLane.loop(e.runMain)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e, e.handle(Event{Kind: EvBoot, At: now()})
}

// State returns the current core, for status and tests.
func (e *Engine) State() Core {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.core
	c.Rec = c.Rec.clone()
	return c
}

// read runs one watch read within the read bound, at most one at a time
// per reader: while an earlier read still hangs, this tick counts as
// unreadable.
func read[T any](busy *atomic.Bool, d time.Duration, f func() (T, error)) (T, error) {
	var zero T
	if !busy.CompareAndSwap(false, true) {
		return zero, fmt.Errorf("an earlier read is still running: %w", ErrTimeout)
	}
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := f()
		busy.Store(false) // before the answer: whoever has it may ask again at once
		ch <- result{v, err}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-t.C:
		return zero, fmt.Errorf("%w (%s)", ErrTimeout, d)
	}
}

// ConfirmKeep is how long an accept line waits for its TCP connection to
// show in the table (the accept event comes about 1 s after the connect, P7).
const ConfirmKeep = 30 * time.Second

// Tick reads the machine once, outside the lock and within the read bound:
// EventLog's state (to arm the watch), the TCP connections to port 22 and
// the accept lines. Then, under the lock, it feeds the watch's verdict and
// the sessions that appeared or ended (a connection confirmed by an accept
// line, support-gate.md r5), and sweeps jules-support's processes when the
// last connection to port 22 is gone. The service calls it every second.
func (e *Engine) Tick() error {
	now := e.now()
	evlog, eerr := read(&e.evlogBusy, e.tmo.Read, func() (bool, error) { return e.sys.EventLogRunning(), nil })
	conns, cerr := read(&e.connBusy, e.tmo.Read, e.sys.Conns)
	accepts, aerr := read(&e.acceptBusy, e.tmo.Read, e.sys.Accepts)

	e.mu.Lock()
	defer e.mu.Unlock()
	var errs []error
	if !e.watch.Armed() && eerr == nil && evlog {
		e.watch.Arm(now)
	}
	e.watch.ConnRead(cerr == nil, now)
	e.watch.SourceRead(aerr == nil, now)
	for _, a := range accepts {
		if a.User == SupportUser {
			e.confirmed[connKey(a.Remote, a.Port)] = now
		}
	}
	for _, k := range e.watch.Evaluate(now, e.core.State() == Verbunden, e.core.Present) {
		errs = append(errs, e.handle(Event{Kind: k, At: now}))
	}
	if cerr == nil {
		for _, c := range conns {
			if _, ok := e.firstSeen[c.Key()]; !ok {
				e.firstSeen[c.Key()] = now
			}
		}
		cur := Sessions(conns, e.confirmed, e.firstSeen, now)
		started, ended := DiffSessions(e.sessions, cur)
		e.sessions = cur
		for _, c := range started {
			errs = append(errs, e.handle(Event{Kind: EvSessionStarted, At: now, Conn: c}))
		}
		for _, c := range ended {
			delete(e.confirmed, c.ID) // a new connection needs its own accept line
			errs = append(errs, e.handle(Event{Kind: EvSessionEnded, At: now, Conn: c}))
		}
		live := make(map[string]bool, len(conns))
		for _, c := range conns {
			live[c.Key()] = true
		}
		for k, at := range e.confirmed {
			if !live[k] && now.Sub(at) > ConfirmKeep {
				delete(e.confirmed, k)
			}
		}
		for k := range e.firstSeen {
			if !live[k] {
				delete(e.firstSeen, k)
			}
		}
		// "Whenever no TCP connection is left, the gate sweeps every
		// remaining jules-support process": a session's shell outlives its sshd.
		if len(conns) == 0 && e.lastConns > 0 {
			e.enqueue([]Action{{Kind: ActSweep}})
		}
		e.lastConns = len(conns)
	}
	return errors.Join(errs...)
}

// SessionChange is her session's presence, from the service's WTS session
// notifications: present when her session is signed in and unlocked at the
// console, away otherwise. Sessions of other users never make her present.
// Her helper is started outside the lock, within the effect bound.
func (e *Engine) SessionChange(session uint32, userSID string, present bool) error {
	if userSID != e.cfg.OwnerSID {
		return nil
	}
	var herr error
	if present {
		if err := boundedErr(e.tmo.Effect, func() error { return e.sys.EnsureHelper(session) }); err != nil {
			herr = fmt.Errorf("helper: %w", err)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	if !present {
		return e.handle(Event{Kind: EvHerAway, At: now})
	}
	e.herSession, e.herKnown = session, true
	return errors.Join(herr, e.handle(Event{Kind: EvHerPresent, At: now}))
}

// SessionLeft is an away event (sign-out, lock, disconnect) for a session
// whose user can no longer be read, as at sign-out: it makes her away when
// it is the session she was last present in.
func (e *Engine) SessionLeft(session uint32) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.herKnown || session != e.herSession {
		return nil
	}
	return e.handle(Event{Kind: EvHerAway, At: e.now()})
}

// Command answers one pipe command. It never waits for the machine: it
// decides, persists, queues the effects and answers. The returned func, when
// not nil, runs after the response is written: "fertig" ends Jules's own
// session, so its answer must leave first.
func (e *Engine) Command(c Caller, req Request) (Response, func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()

	d := Authorize(c.Class, req.Cmd)
	if !d.Allowed {
		return e.response(ErrKeyNotAllowed), nil
	}
	if d.Logged {
		e.core.Rec.LogAdmin(AdminAction{At: now, SID: c.SID, Cmd: req.Cmd})
		if err := e.store.Save(e.core.Rec); err != nil {
			e.sys.Log("record: " + err.Error())
		}
	}

	var follow func()
	switch req.Cmd {
	case CmdStatus:
	case CmdOpen:
		if e.core.Rec.Mode == ModeNicht {
			return e.response(ErrKeyNotInstalled), nil
		}
		e.handle(Event{Kind: EvHerOpen, At: now})
	case CmdLock:
		reason := ReasonSperren
		if req.Args["reason"] == ReasonTrennen {
			reason = ReasonTrennen
		}
		e.handle(Event{Kind: EvHerLock, At: now, Reason: reason})
	case CmdRemove:
		// The elevated removal (her one admin prompt) sends this first: it
		// closes and locks, then removes the parts with read-back.
		e.handle(Event{Kind: EvHerLock, At: now, Reason: ReasonEntfernen})
	case CmdHistory:
		r, ok := e.historyPage(req.Args)
		if !ok {
			return e.response(ErrKeyMalformed), nil
		}
		return r, nil
	case CmdMode:
		m := Mode(req.Args["mode"])
		if !contains(e.cfg.Offered, m) || m == ModeNicht {
			return e.response(ErrKeyModeNotOffered), nil
		}
		e.handle(Event{Kind: EvModeSet, At: now, Mode: m})
	case CmdRepair:
		// The record is written back from memory (mode and grant as the gate
		// knows them); the machine is restored and checked again by the
		// main lane, outside the lock. The result shows in the next status.
		if err := e.store.Save(e.core.Rec); err != nil {
			e.sys.Log("repair, record: " + err.Error())
		}
		e.enqueue([]Action{{Kind: ActRepair}, {Kind: ActTamperCheck}})
	case CmdFertig:
		follow = func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.handle(Event{Kind: EvFertig, At: e.now()})
		}
	case CmdHeartbeat:
		e.watch.Heartbeat(req.Args["banner"] == "shown", now)
	case CmdAbsenceAck:
		n, err := strconv.Atoi(req.Args["count"])
		if err != nil || n < 0 || n > NoticePage {
			return e.response(ErrKeyMalformed), nil
		}
		e.handle(Event{Kind: EvAbsenceAck, At: now, Count: n})
	}
	return e.response(""), follow
}

// historyPage answers "history": visits newest first, args offset and limit
// (at most HistoryPage), with the total and the newest administrators' commands.
func (e *Engine) historyPage(args map[string]string) (Response, bool) {
	atoi := func(key string, def int) (int, bool) {
		s, ok := args[key]
		if !ok || s == "" {
			return def, true
		}
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= 0
	}
	offset, ok1 := atoi("offset", 0)
	limit, ok2 := atoi("limit", HistoryPage)
	if !ok1 || !ok2 {
		return Response{}, false
	}
	if limit == 0 || limit > HistoryPage {
		limit = HistoryPage
	}
	h := e.core.Rec.History
	r := e.response("")
	// The notices come with every other answer; here only their count, so a
	// history page and a notice page never add up in one line.
	r.Notices = nil
	r.HistoryTotal = len(h)
	for i := len(h) - 1 - offset; i >= 0 && len(r.History) < limit; i-- {
		r.History = append(r.History, h[i].clone())
	}
	a := e.core.Rec.AdminActions
	for i := len(a) - 1; i >= 0 && len(r.AdminActions) < AdminPage; i-- {
		r.AdminActions = append(r.AdminActions, a[i])
	}
	return r, true
}

// Shutdown closes access on the machine when the service stops, without
// changing the record (a grant survives the reboot, and "zu" stays "zu"),
// waits for the queued effects within ShutdownWait, and stops the lanes.
func (e *Engine) Shutdown() error {
	e.enqueue(closeActions())
	ok := e.Drain(e.tmo.Shutdown)
	e.closeLane.stop()
	e.mainLane.stop()
	if !ok {
		return fmt.Errorf("close effects still running after %s", e.tmo.Shutdown)
	}
	return nil
}

func (e *Engine) response(errKey string) Response {
	pending := e.core.Rec.PendingNotices()
	r := Response{
		OK:           errKey == "",
		ErrKey:       errKey,
		State:        e.core.State(),
		Mode:         e.core.Rec.Mode,
		Offered:      append([]Mode(nil), e.cfg.Offered...),
		Address:      string(e.cfg.Address),
		Granted:      e.core.Open(),
		Healthy:      e.watch.Healthy(),
		Banner:       e.banner(),
		NoticesTotal: len(pending),
		Drift:        append(append([]Drift(nil), e.core.Rec.Findings...), e.core.Rec.Drift...),
	}
	if len(pending) > NoticePage {
		pending = pending[:NoticePage]
	}
	r.Notices = pending
	return r
}

func (e *Engine) banner() *Banner {
	v := e.core.Rec.Visit
	if v == nil || e.core.State() != Verbunden {
		return nil
	}
	return &Banner{Since: v.From, Conns: v.activeCount()}
}

// handle runs one event under the lock: Step, persist, queue the effects.
// If the record cannot be written, the gate closes (fail closed) and keeps
// the closed state in memory.
func (e *Engine) handle(ev Event) error {
	next, acts := Step(e.core, ev)
	if err := e.store.Save(next.Rec); err != nil {
		e.sys.Log(fmt.Sprintf("record unwritable on %s, closing: %v", ev.Kind, err))
		closed, cacts := Step(next, Event{Kind: EvFault, At: ev.At, Reason: "record-unwritable"})
		e.core = closed
		e.watch.Hold(ev.At.Add(FaultHold))
		e.enqueue(cacts)
		return err
	}
	e.core = next
	e.enqueue(acts)
	return nil
}

// --- the effect lanes --------------------------------------------------------
//
// r2 review finding 4: a close never waits behind a tamper check, a repair
// or an opening step. Effects run in two ordered lanes:
//   - the close lane: banner-off and CloseOrder's steps, each within its
//     deadline and with a head start, so a hung step never holds the next;
//   - the main lane: opening steps, banner-on, repair, and the start of a
//     tamper check. An opening step first waits for the close lane to be
//     idle, so an open never lands before a close queued ahead of it.
// The tamper check's observation runs outside both lanes, one at a time,
// once the close lane is idle, so it never reads the machine mid-close. An
// opening step or a repair that ends while the gate is zu (a close overtook
// it) is followed by the block rule on and sshd stopped again.

// lane is one ordered effect queue with its worker.
type lane struct {
	mu      sync.Mutex
	queue   []Action
	running bool
	stopped bool
	wake    chan struct{}
}

func newLane() *lane { return &lane{wake: make(chan struct{}, 1)} }

func (l *lane) push(acts []Action, dropOpen bool) {
	l.mu.Lock()
	if dropOpen {
		kept := l.queue[:0]
		for _, a := range l.queue {
			if !isOpenStep(a.Kind) {
				kept = append(kept, a)
			}
		}
		l.queue = kept
	}
	l.queue = append(l.queue, acts...)
	l.mu.Unlock()
	l.signal()
}

func (l *lane) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *lane) idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.queue) == 0 && !l.running
}

func (l *lane) stop() {
	l.mu.Lock()
	l.stopped = true
	l.mu.Unlock()
	l.signal()
}

func (l *lane) loop(run func(Action)) {
	for {
		l.mu.Lock()
		if len(l.queue) == 0 {
			stopped := l.stopped
			l.mu.Unlock()
			if stopped {
				return
			}
			<-l.wake
			continue
		}
		a := l.queue[0]
		l.queue = l.queue[1:]
		l.running = true
		l.mu.Unlock()

		run(a)

		l.mu.Lock()
		l.running = false
		l.mu.Unlock()
	}
}

// inCloseLane reports whether an effect belongs to the close lane.
func inCloseLane(k ActionKind) bool { return isCloseStep(k) || k == ActBannerOff }

// enqueue sends effects to their lanes in Step's order, the close lane
// first. A close drops the opening steps queued and not yet started: after a
// failed sshd start, or her Sperren while an opening step hangs, the block
// rule is never turned off behind the close.
func (e *Engine) enqueue(acts []Action) {
	if len(acts) == 0 {
		return
	}
	var closing, main []Action
	for _, a := range acts {
		if inCloseLane(a.Kind) {
			closing = append(closing, a)
		} else {
			main = append(main, a)
		}
	}
	isClose := hasAction(acts, ActBlockOn) || hasAction(acts, ActSshdStop)
	if isClose {
		e.closeGen.Add(1)
	}
	if len(closing) > 0 {
		e.closeLane.push(closing, false)
	}
	if len(main) > 0 || isClose {
		e.mainLane.push(main, isClose)
	}
}

// waitCloseIdle waits for the close lane to be idle, at most the effect bound.
func (e *Engine) waitCloseIdle() {
	deadline := time.Now().Add(e.tmo.Effect)
	for !e.closeLane.idle() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
}

// Drain waits until both lanes are idle and no observation runs, at most d.
// Tests use it; Shutdown too.
func (e *Engine) Drain(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if e.closeLane.idle() && e.mainLane.idle() && !e.observing.Load() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// runClose applies one effect of the close lane.
func (e *Engine) runClose(a Action) { e.closeStep(a) }

// runMain applies one effect of the main lane. An opening step waits for
// the close lane, runs within its bound, and its failure closes.
func (e *Engine) runMain(a Action) {
	gen := e.closeGen.Load()
	var err error
	switch a.Kind {
	case ActSshdStart:
		e.waitCloseIdle()
		err = boundedErr(e.tmo.Effect, e.sys.SshdStart)
	case ActBlockOff:
		e.waitCloseIdle()
		err = boundedErr(e.tmo.Effect, func() error { return e.sys.Block(false) })
	case ActBannerOn:
		e.mu.Lock()
		b := e.banner()
		e.mu.Unlock()
		err = boundedErr(e.tmo.Effect, func() error { return e.sys.Banner(b) })
	case ActTamperCheck:
		e.observe()
	case ActRepair:
		e.repair()
	}
	// A close queued while this step ran overtook it (captured before the
	// fault below queues its own close).
	overtaken := e.closeGen.Load() != gen
	if err != nil {
		e.sys.Log(fmt.Sprintf("%s failed: %v", a.Kind, err))
		if isOpenStep(a.Kind) {
			e.fault("open-failed")
		}
	}
	if overtaken && (isOpenStep(a.Kind) || a.Kind == ActRepair) {
		e.reassertIfClosed(a.Kind)
	}
}

// reassertIfClosed closes again when the gate is zu after an opening step or
// a repair ended: a close ran beside it, and it may have opened behind it.
func (e *Engine) reassertIfClosed(after ActionKind) {
	e.mu.Lock()
	zu := e.core.State() == Zu
	e.mu.Unlock()
	if !zu {
		return
	}
	e.sys.Log(fmt.Sprintf("%s ended while zu: the block rule on and sshd stopped again", after))
	e.closeLane.push([]Action{{Kind: ActBlockOn}, {Kind: ActSshdStop}}, false)
}

// observe starts the tamper check's observation outside the lanes, one at a
// time; a request while one runs makes it run once more after.
func (e *Engine) observe() {
	if !e.observing.CompareAndSwap(false, true) {
		e.observeAgain.Store(true)
		return
	}
	go func() {
		for {
			e.waitCloseIdle()
			e.tamperCheck()
			if !e.observeAgain.Swap(false) {
				break
			}
		}
		e.observing.Store(false)
		if e.observeAgain.Swap(false) {
			e.observe()
		}
	}()
}

// closeStep runs one close step within its deadline, waiting for it at most
// HeadStart before the lane goes on; a late failure is logged.
func (e *Engine) closeStep(a Action) {
	var f func() error
	switch a.Kind {
	case ActBlockOn:
		f = func() error { return e.sys.Block(true) }
	case ActEndSupportProcesses, ActSweep:
		f = e.sys.EndSupportProcesses
	case ActSshdStop:
		f = e.sys.SshdStop
	case ActBannerOff:
		f = func() error { return e.sys.Banner(nil) }
	default:
		return
	}
	done := make(chan error, 1)
	go func() { done <- boundedErr(e.tmo.Effect, f) }()
	t := time.NewTimer(e.tmo.HeadStart)
	defer t.Stop()
	select {
	case err := <-done:
		if err != nil {
			e.sys.Log(fmt.Sprintf("%s failed: %v", a.Kind, err))
		}
	case <-t.C:
		e.sys.Log(fmt.Sprintf("%s still running after %s; the next close step starts", a.Kind, e.tmo.HeadStart))
		go func() {
			if err := <-done; err != nil {
				e.sys.Log(fmt.Sprintf("%s failed: %v", a.Kind, err))
			}
		}()
	}
}

// fault closes after an opening step failed, unless the gate is already
// closed again by then. Re-opening waits for a fresh healthy verdict after
// FaultHold.
func (e *Engine) fault(reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.core.State() == Zu {
		return
	}
	now := e.now()
	next, cacts := Step(e.core, Event{Kind: EvFault, At: now, Reason: reason})
	if err := e.store.Save(next.Rec); err != nil {
		e.sys.Log("record: " + err.Error())
	}
	e.core = next
	e.watch.Hold(now.Add(FaultHold))
	e.enqueue(cacts)
}

// expected is the fingerprint the machine should show now: the setup's,
// with the block rule enabled exactly while the gate is zu, and mode and
// grant as the gate holds them. Called under the lock.
func (e *Engine) expected() Fingerprint {
	want := e.cfg.Baseline
	want.BlockEnabled = e.core.State() == Zu
	want.ModeAndGrant = ModeAndGrant(e.core.Rec)
	return want
}

// tamperCheck observes the machine outside the lock, within the observe
// bound, then compares under the lock: the block rule expected enabled
// exactly while the gate is zu; mode and grant expected as the gate last wrote
// them, read back from the record on disk.
func (e *Engine) tamperCheck() {
	got, err := bounded(e.tmo.Observe, e.sys.Observe)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.core.Rec.Drift = []Drift{{Field: "observe", Want: "lesbar", Got: clip(err.Error())}}
	} else {
		want := e.expected()
		if disk, lerr := e.store.Load(); lerr == nil {
			got.ModeAndGrant = ModeAndGrant(disk)
		} else {
			got.ModeAndGrant = clip("unlesbar: " + lerr.Error())
		}
		e.core.Rec.Drift = Compare(want, got)
	}
	if err := e.store.Save(e.core.Rec); err != nil {
		e.sys.Log("record: " + err.Error())
	}
}

// repair restores the machine to the fingerprint the current state expects,
// outside the lock and within the observe bound; on success the gate's own
// findings are cleared. The tamper check queued after it shows what is left.
func (e *Engine) repair() {
	e.mu.Lock()
	want := e.expected()
	e.mu.Unlock()
	err := boundedErr(e.tmo.Observe, func() error { return e.sys.Repair(want) })
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.sys.Log("repair: " + err.Error())
		return
	}
	e.core.Rec.Findings = nil
	if serr := e.store.Save(e.core.Rec); serr != nil {
		e.sys.Log("record: " + serr.Error())
	}
}
