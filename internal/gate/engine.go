package gate

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Config is what setup writes for the gate (in production
// %ProgramData%\Jules Solutions\gate\config.json, Administrators and SYSTEM
// only): the two accounts, the modes her profile offers, and the
// fingerprint recorded at setup.
type Config struct {
	Identity
	Offered  []Mode      `json:"offered"`
	Baseline Fingerprint `json:"baseline"`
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
// queues the effects. One worker applies the queued effects in order,
// outside the lock, each within its time bound. So a hung firewall call
// never stops the watch's ticks, her Sperren, or Jules's "fertig"; and the
// order in which Step asked for effects is the order they reach the machine.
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
	lastConns  int                  // connections to port 22 at the last reading
	herSession uint32               // her session id while she is known present, for sign-out events without a user
	herKnown   bool

	qmu     sync.Mutex
	queue   []Action
	running bool
	stopped bool
	wake    chan struct{}

	connBusy, acceptBusy, evlogBusy atomic.Bool // a read still running from an earlier tick
}

// NewEngine loads the record, starts the effect worker and handles the
// boot. A missing record means setup has not finished: the gate stays
// closed. An unreadable record is moved aside as evidence, shown to her as a
// finding until a repair, and the gate stays closed.
func NewEngine(cfg Config, sys System, store RecordStore, now func() time.Time, tmo ...Timeouts) (*Engine, error) {
	if now == nil {
		now = time.Now
	}
	e := &Engine{cfg: cfg, sys: sys, store: store, now: now, tmo: DefaultTimeouts, wake: make(chan struct{}, 1), confirmed: map[string]time.Time{}}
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
	go e.worker()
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
		defer busy.Store(false)
		v, err := f()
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
		cur := Sessions(conns, e.confirmed)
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
		// worker, outside the lock. The result shows in the next status.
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
// waits for the queued effects within ShutdownWait, and stops the worker.
func (e *Engine) Shutdown() error {
	e.enqueue(closeActions())
	ok := e.Drain(e.tmo.Shutdown)
	e.qmu.Lock()
	e.stopped = true
	e.qmu.Unlock()
	e.signal()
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
		Granted:      e.core.Open(),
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

// --- the effect worker ----------------------------------------------------

// enqueue queues effects in Step's order. A close overtakes every opening
// step not yet started: after a failed sshd start, or her Sperren while an
// opening step hangs, the block rule is never turned off behind the close.
func (e *Engine) enqueue(acts []Action) {
	if len(acts) == 0 {
		return
	}
	e.qmu.Lock()
	if hasAction(acts, ActBlockOn) || hasAction(acts, ActSshdStop) {
		kept := e.queue[:0]
		for _, a := range e.queue {
			if !isOpenStep(a.Kind) {
				kept = append(kept, a)
			}
		}
		e.queue = kept
	}
	e.queue = append(e.queue, acts...)
	e.qmu.Unlock()
	e.signal()
}

func (e *Engine) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) worker() {
	for {
		e.qmu.Lock()
		if len(e.queue) == 0 {
			stopped := e.stopped
			e.qmu.Unlock()
			if stopped {
				return
			}
			<-e.wake
			continue
		}
		a := e.queue[0]
		e.queue = e.queue[1:]
		e.running = true
		e.qmu.Unlock()

		e.run(a)

		e.qmu.Lock()
		e.running = false
		e.qmu.Unlock()
	}
}

// Drain waits until every queued effect has run, at most d. Tests use it;
// Shutdown too.
func (e *Engine) Drain(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		e.qmu.Lock()
		idle := len(e.queue) == 0 && !e.running
		e.qmu.Unlock()
		if idle {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// run applies one effect. A close step runs within its own deadline and the
// queue goes on after at most HeadStart, so a hung step never holds the next
// one back (support-gate.md r5); its late failure is logged. An opening step
// runs within its bound, and its failure closes.
func (e *Engine) run(a Action) {
	if isCloseStep(a.Kind) {
		e.closeStep(a)
		return
	}
	var err error
	switch a.Kind {
	case ActSshdStart:
		err = boundedErr(e.tmo.Effect, e.sys.SshdStart)
	case ActBlockOff:
		err = boundedErr(e.tmo.Effect, func() error { return e.sys.Block(false) })
	case ActBannerOn, ActBannerOff:
		var b *Banner
		if a.Kind == ActBannerOn {
			e.mu.Lock()
			b = e.banner()
			e.mu.Unlock()
		}
		err = boundedErr(e.tmo.Effect, func() error { return e.sys.Banner(b) })
	case ActTamperCheck:
		e.tamperCheck()
	case ActRepair:
		e.repair()
	}
	if err == nil {
		return
	}
	e.sys.Log(fmt.Sprintf("%s failed: %v", a.Kind, err))
	if isOpenStep(a.Kind) {
		e.fault("open-failed")
	}
}

// closeStep runs one close step within its deadline, waiting for it at most
// HeadStart before the queue goes on.
func (e *Engine) closeStep(a Action) {
	var f func() error
	switch a.Kind {
	case ActBlockOn:
		f = func() error { return e.sys.Block(true) }
	case ActEndSupportProcesses, ActSweep:
		f = e.sys.EndSupportProcesses
	case ActSshdStop:
		f = e.sys.SshdStop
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
