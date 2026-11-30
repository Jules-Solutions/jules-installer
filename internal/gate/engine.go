package gate

import (
	"errors"
	"fmt"
	"sync"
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

// Caller is the identity of a pipe client, as the pipe server read it from
// the client's token.
type Caller struct {
	SID   string
	Class CallerClass
}

// Engine ties the state machine to the machine: it feeds Step with pipe
// commands, the watch's verdicts and the session readings, persists each new
// record before applying its effects, and applies them through System.
type Engine struct {
	mu       sync.Mutex
	cfg      Config
	sys      System
	store    RecordStore
	now      func() time.Time
	core     Core
	watch    Watch
	sessions []Conn // the last reading of jules-support's sessions
	remote   string // the remote address of the latest accept line, for the next session
}

// NewEngine loads the record and handles the boot. A missing record means
// setup has not finished: the gate stays closed. An unreadable record is
// shown to her as a finding, and the gate stays closed.
func NewEngine(cfg Config, sys System, store RecordStore, now func() time.Time) (*Engine, error) {
	if now == nil {
		now = time.Now
	}
	e := &Engine{cfg: cfg, sys: sys, store: store, now: now}
	rec, err := store.Load()
	switch {
	case err == nil:
	case errors.Is(err, ErrNoRecord):
		rec = Record{V: RecordVersion, Mode: ModeNicht}
	default:
		rec = Record{V: RecordVersion, Mode: ModeNicht, Drift: []Drift{{Field: "record", Want: "lesbar", Got: err.Error()}}}
		sys.Log("record unreadable, the gate stays closed: " + err.Error())
	}
	e.core = Core{Rec: rec}
	e.mu.Lock()
	defer e.mu.Unlock()
	if errs := e.handle(Event{Kind: EvBoot, At: now()}); len(errs) > 0 {
		return e, errors.Join(errs...)
	}
	return e, nil
}

// State returns the current core, for status and tests.
func (e *Engine) State() Core {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.core
	c.Rec = c.Rec.clone()
	return c
}

// Tick reads the machine once: arms the watch when the EventLog service
// runs, reads the event source and the process list, feeds the watch's
// verdict, then the sessions that appeared or ended. The service calls it
// every second.
func (e *Engine) Tick() []error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	var errs []error

	if !e.watch.Armed() && e.sys.EventLogRunning() {
		e.watch.Arm(now)
	}
	procs, perr := e.sys.Processes()
	e.watch.ProcRead(perr == nil, now)
	accepts, aerr := e.sys.Accepts()
	e.watch.SourceRead(aerr == nil, now)
	for _, a := range accepts {
		if a.User == SupportUser {
			e.remote = a.Remote
		}
	}

	for _, k := range e.watch.Evaluate(now, e.core.State() == Verbunden, e.core.Present) {
		errs = append(errs, e.handle(Event{Kind: k, At: now})...)
	}

	if perr == nil {
		cur := SupportSessions(procs, e.cfg.SupportSID)
		started, ended := DiffSessions(e.sessions, cur)
		e.sessions = cur
		for _, c := range started {
			if c.Remote == "" {
				c.Remote = e.remote
			}
			errs = append(errs, e.handle(Event{Kind: EvSessionStarted, At: now, Conn: c})...)
		}
		for _, c := range ended {
			errs = append(errs, e.handle(Event{Kind: EvSessionEnded, At: now, Conn: c})...)
		}
	}
	return errs
}

// SessionChange is her session's presence, from the service's WTS session
// notifications: present when her session is signed in and unlocked at the
// console, away otherwise. Sessions of other users never make her present.
func (e *Engine) SessionChange(session uint32, userSID string, present bool) []error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if userSID != e.cfg.OwnerSID {
		return nil
	}
	now := e.now()
	if !present {
		return e.handle(Event{Kind: EvHerAway, At: now})
	}
	var errs []error
	if err := e.sys.EnsureHelper(session); err != nil {
		errs = append(errs, fmt.Errorf("helper: %w", err))
	}
	return append(errs, e.handle(Event{Kind: EvHerPresent, At: now})...)
}

// Command answers one pipe command. The returned func, when not nil, runs
// after the response is written: "fertig" ends Jules's own session, so its
// answer must leave first.
func (e *Engine) Command(c Caller, req Request) (Response, func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()

	d := Authorize(c.Class, req.Cmd)
	if !d.Allowed {
		return e.response(ErrKeyNotAllowed), nil
	}
	if d.Logged {
		e.core.Rec.AdminActions = append(e.core.Rec.AdminActions, AdminAction{At: now, SID: c.SID, Cmd: req.Cmd})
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
		r := e.response("")
		r.History = append([]Visit(nil), e.core.Rec.History...)
		return r, nil
	case CmdMode:
		m := Mode(req.Args["mode"])
		if !contains(e.cfg.Offered, m) || m == ModeNicht {
			return e.response(ErrKeyModeNotOffered), nil
		}
		e.handle(Event{Kind: EvModeSet, At: now, Mode: m})
	case CmdRepair:
		// The record is written back from memory (mode and grant as the gate
		// knows them), the machine restored to the setup fingerprint with the
		// rule as the current state wants it, then checked again.
		if err := e.store.Save(e.core.Rec); err != nil {
			e.sys.Log("repair, record: " + err.Error())
		}
		rerr := e.sys.Repair(e.expected())
		e.tamperCheck()
		if rerr != nil {
			e.sys.Log("repair: " + rerr.Error())
			return e.response(ErrKeyInternal), nil
		}
	case CmdFertig:
		follow = func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.handle(Event{Kind: EvFertig, At: e.now()})
		}
	case CmdHeartbeat:
		e.watch.Heartbeat(req.Args["banner"] == "shown", now)
	case CmdAbsenceAck:
		e.handle(Event{Kind: EvAbsenceAck, At: now})
	}
	return e.response(""), follow
}

// Shutdown closes access on the machine when the service stops, without
// changing the record: a grant survives the reboot, and "zu" stays "zu".
func (e *Engine) Shutdown() []error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.apply(closeActions(), false)
}

func (e *Engine) response(errKey string) Response {
	r := Response{
		OK:      errKey == "",
		ErrKey:  errKey,
		State:   e.core.State(),
		Mode:    e.core.Rec.Mode,
		Offered: append([]Mode(nil), e.cfg.Offered...),
		Granted: e.core.Open(),
		Banner:  e.banner(),
		Notices: e.core.Rec.PendingNotices(),
		Drift:   append([]Drift(nil), e.core.Rec.Drift...),
	}
	return r
}

func (e *Engine) banner() *Banner {
	v := e.core.Rec.Visit
	if v == nil || e.core.State() != Verbunden {
		return nil
	}
	return &Banner{Since: v.From, Conns: v.activeCount()}
}

// handle runs one event: Step, persist, apply. If the record cannot be
// written, the gate closes on the machine (fail closed) and keeps the
// closed state in memory.
func (e *Engine) handle(ev Event) []error {
	next, acts := Step(e.core, ev)
	if err := e.store.Save(next.Rec); err != nil {
		e.sys.Log(fmt.Sprintf("record unwritable on %s, closing: %v", ev.Kind, err))
		closed, cacts := Step(next, Event{Kind: EvFault, At: ev.At, Reason: "record-unwritable"})
		e.core = closed
		e.watch.Hold(ev.At.Add(FaultHold))
		return append([]error{err}, e.apply(cacts, false)...)
	}
	e.core = next
	return e.apply(acts, true)
}

// apply runs the effects in order. Every close step is tried even if one
// fails. If an opening step fails, the gate closes (once).
func (e *Engine) apply(acts []Action, mayFault bool) []error {
	var errs []error
	for _, a := range acts {
		var err error
		switch a.Kind {
		case ActSshdStart:
			err = e.sys.SshdStart()
		case ActSshdStop:
			err = e.sys.SshdStop()
		case ActRuleOn:
			err = e.sys.RuleEnable(true)
		case ActRuleOff:
			err = e.sys.RuleEnable(false)
		case ActEndSupportProcesses:
			err = e.sys.EndSupportProcesses()
		case ActBannerOn:
			err = e.sys.Banner(e.banner())
		case ActBannerOff:
			err = e.sys.Banner(nil)
		case ActTamperCheck:
			e.tamperCheck()
		}
		if err == nil {
			continue
		}
		errs = append(errs, fmt.Errorf("%s: %w", a.Kind, err))
		e.sys.Log(fmt.Sprintf("%s failed: %v", a.Kind, err))
		if mayFault && (a.Kind == ActSshdStart || a.Kind == ActRuleOn) {
			now := e.now()
			next, cacts := Step(e.core, Event{Kind: EvFault, At: now, Reason: "open-failed"})
			if serr := e.store.Save(next.Rec); serr != nil {
				errs = append(errs, serr)
			}
			e.core = next
			e.watch.Hold(now.Add(FaultHold))
			return append(errs, e.apply(cacts, false)...)
		}
	}
	return errs
}

// expected is the fingerprint the machine should show now: the setup's,
// with the rule enabled exactly while the gate is not zu, and mode and
// grant as the gate holds them.
func (e *Engine) expected() Fingerprint {
	want := e.cfg.Baseline
	want.RuleEnabled = e.core.State() != Zu
	want.ModeAndGrant = ModeAndGrant(e.core.Rec)
	return want
}

// tamperCheck compares the machine with the setup fingerprint. The rule is
// expected enabled exactly while the gate is not zu; mode and grant are
// expected as the gate last wrote them, read back from the record on disk.
func (e *Engine) tamperCheck() {
	got, err := e.sys.Observe()
	if err != nil {
		e.core.Rec.Drift = []Drift{{Field: "observe", Want: "lesbar", Got: err.Error()}}
	} else {
		want := e.expected()
		if disk, lerr := e.store.Load(); lerr == nil {
			got.ModeAndGrant = ModeAndGrant(disk)
		} else {
			got.ModeAndGrant = "unlesbar: " + lerr.Error()
		}
		e.core.Rec.Drift = Compare(want, got)
	}
	if err := e.store.Save(e.core.Rec); err != nil {
		e.sys.Log("record: " + err.Error())
	}
}
