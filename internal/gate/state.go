package gate

import "time"

// State is what the gate does right now (support-gate.md, States).
type State string

const (
	// Zu: the block rule on and sshd stopped (support-gate.md r5).
	Zu State = "zu"
	// Offen: the block rule off, sshd allowed to run, nobody connected. Nothing shows.
	Offen State = "offen"
	// Verbunden: at least one session of jules-support is active. The banner shows.
	Verbunden State = "verbunden"
)

// Mode is her choice on page 3, from the modes her profile offers.
type Mode string

const (
	// ModeAufAnfrage: closed until her "Jules hereinlassen"; open until "fertig" or her Sperren.
	ModeAufAnfrage Mode = "auf-anfrage"
	// ModeStaendig: a standing grant from setup on, until she locks it or switches mode.
	ModeStaendig Mode = "staendig"
	// ModeNicht: no support installed.
	ModeNicht Mode = "nicht"
)

// Valid reports whether m is one of the three modes.
func (m Mode) Valid() bool {
	return m == ModeAufAnfrage || m == ModeStaendig || m == ModeNicht
}

// EventKind names what happened.
type EventKind string

const (
	// EvBoot: the service started (a boot, or the SCM restarting it).
	EvBoot EventKind = "boot"
	// EvWatchHealthy: the watch sees again (event source and process list readable, her helper reachable when needed).
	EvWatchHealthy EventKind = "watch-healthy"
	// EvWatchDeaf: the event source or the process list unreadable for DeafAfter.
	EvWatchDeaf EventKind = "watch-deaf"
	// EvHelperUnreachable: a connection is active, she is present, and no banner acknowledgment for HelperGrace.
	EvHelperUnreachable EventKind = "helper-unreachable"
	// EvFault: an effect of opening failed; the gate closes as if the watch were deaf.
	EvFault EventKind = "fault"
	// EvHerOpen: her "Jules hereinlassen".
	EvHerOpen EventKind = "her-open"
	// EvHerLock: her "Sperren", the banner's "Trennen", or the start of "Fernwartung entfernen" (Reason says which).
	EvHerLock EventKind = "her-lock"
	// EvFertig: Jules declares the work done.
	EvFertig EventKind = "fertig"
	// EvModeSet: she switches between auf Anfrage and ständig.
	EvModeSet EventKind = "mode-set"
	// EvSessionStarted: a session of jules-support appeared.
	EvSessionStarted EventKind = "session-started"
	// EvSessionEnded: a session of jules-support is gone.
	EvSessionEnded EventKind = "session-ended"
	// EvHerPresent: she is signed in and her screen is unlocked.
	EvHerPresent EventKind = "her-present"
	// EvHerAway: she signed out or locked her screen (or another user holds the console).
	EvHerAway EventKind = "her-away"
	// EvAbsenceAck: she saw the "Jules war verbunden" window.
	EvAbsenceAck EventKind = "absence-ack"
)

// Close reasons, recorded on the visit and as the last close.
const (
	ReasonFertig            = "fertig"
	ReasonSperren           = "sperren"
	ReasonTrennen           = "trennen"
	ReasonEntfernen         = "entfernen"
	ReasonModus             = "modus"
	ReasonEnde              = "ende"
	ReasonNeustart          = "neustart"
	ReasonWatchDeaf         = "watch-deaf"
	ReasonHelperUnreachable = "helper-unreachable"
	ReasonFault             = "fault"
	ReasonUnerwartet        = "unerwartet"
)

// Event is one input to Step.
type Event struct {
	Kind   EventKind
	At     time.Time
	Reason string // EvHerLock, EvFault: why
	Mode   Mode   // EvModeSet: the new mode
	Conn   Conn   // EvSessionStarted, EvSessionEnded: the session
	Count  int    // EvAbsenceAck: how many of the oldest pending notices she saw
}

// ActionKind names one effect on the machine.
type ActionKind string

const (
	ActSshdStart ActionKind = "sshd-start"
	ActSshdStop  ActionKind = "sshd-stop"
	// The firewall rule is a BLOCK rule (support-gate.md r5, setup item 6):
	// "Jules Fernwartung (SSH) sperren" ON means closed. tailscaled keeps its
	// own "Tailscale-In" allow rule, so an allow rule of ours would gate nothing.
	ActBlockOn  ActionKind = "block-on"
	ActBlockOff ActionKind = "block-off"
	// ActSweep ends jules-support's processes a second time: the last close
	// step, and whenever no connection to port 22 is left (a session's shell
	// outlives its sshd).
	ActSweep               ActionKind = "sweep"
	ActEndSupportProcesses ActionKind = "end-support-processes"
	ActBannerOn            ActionKind = "banner-on"
	ActBannerOff           ActionKind = "banner-off"
	ActTamperCheck         ActionKind = "tamper-check"
)

// Action is one effect Step asks the engine to apply, in order.
type Action struct {
	Kind ActionKind
}

// Core is the state machine's whole input: the persisted record plus what
// only lives while the service runs.
type Core struct {
	Rec     Record
	Healthy bool // the watch sees; false from boot until the first EvWatchHealthy
	Present bool // she is signed in and unlocked

	closedVisit bool // set by closeVisit during one Step
}

// Open reports whether access is granted by the record: her grant in auf
// Anfrage, the standing grant in ständig unless she locked it.
func (c Core) Open() bool {
	switch c.Rec.Mode {
	case ModeAufAnfrage:
		return c.Rec.Grant
	case ModeStaendig:
		return !c.Rec.LockedByHer
	default:
		return false
	}
}

// State is what the gate does now: zu unless access is granted and the
// watch sees; verbunden while a visit is open.
func (c Core) State() State {
	if !c.Open() || !c.Healthy {
		return Zu
	}
	if c.Rec.Visit != nil {
		return Verbunden
	}
	return Offen
}

// Step is the state machine: pure, no I/O. It returns the next core and the
// effects to apply, in order. The engine persists the returned record before
// applying any effect, so a crash between the two re-asserts the record.
func Step(c Core, e Event) (Core, []Action) {
	n := c
	n.Rec = c.Rec.clone()
	var acts []Action
	now := e.At

	switch e.Kind {
	case EvBoot:
		n.Healthy = false
		n.Present = false
		if n.Rec.Visit != nil {
			// The service went down with a visit open: whatever ran in it, she
			// did not see its end. Its tamper check runs once the watch is
			// healthy again.
			n.closeVisit(now, ReasonNeustart, true)
			n.closedVisit = false
			n.Rec.TamperPending = true
		}
		if !n.Open() {
			// "zu: re-asserted at service start unless a grant is recorded, or
			// ständig is on and she has not locked it." With a grant, nothing
			// opens before the watch is healthy.
			acts = append(acts, closeActions()...)
		}

	case EvWatchHealthy:
		was := n.Healthy
		n.Healthy = true
		if !was && n.Open() {
			acts = append(acts, openActions()...)
		}
		if n.Rec.TamperPending {
			n.Rec.TamperPending = false
			acts = append(acts, Action{Kind: ActTamperCheck})
		}

	case EvWatchDeaf, EvHelperUnreachable, EvFault:
		reason := map[EventKind]string{
			EvWatchDeaf:         ReasonWatchDeaf,
			EvHelperUnreachable: ReasonHelperUnreachable,
			EvFault:             ReasonFault,
		}[e.Kind]
		if e.Reason != "" {
			reason = e.Reason
		}
		n.Healthy = false
		if n.Rec.Mode == ModeAufAnfrage {
			// "In auf Anfrage, re-opening takes her click again."
			n.Rec.Grant = false
		}
		if n.Rec.Visit != nil {
			// A close because her banner could not be shown: she has not seen it.
			if e.Kind == EvHelperUnreachable {
				n.Rec.Visit.SeenLive = false
			}
			n.closeVisit(now, reason, !n.Present)
			acts = append(acts, Action{Kind: ActBannerOff})
		}
		n.Rec.LastClose = reason
		acts = append(acts, closeActions()...)

	case EvHerOpen:
		if n.Rec.Mode == ModeNicht {
			break
		}
		wasOpen := n.State() != Zu
		n.Rec.LockedByHer = false
		if n.Rec.Mode == ModeAufAnfrage {
			n.Rec.Grant = true
		}
		if !wasOpen && n.State() != Zu {
			acts = append(acts, openActions()...)
		}

	case EvHerLock:
		reason := e.Reason
		if reason == "" {
			reason = ReasonSperren
		}
		n.Rec.Grant = false
		n.Rec.LockedByHer = true
		if n.Rec.Visit != nil {
			n.closeVisit(now, reason, !n.Present)
			acts = append(acts, Action{Kind: ActBannerOff})
		}
		n.Rec.LastClose = reason
		// Sperren always re-asserts zu, whatever the state looked like.
		acts = append(acts, closeActions()...)

	case EvFertig:
		if n.Rec.Visit != nil {
			n.closeVisit(now, ReasonFertig, !n.Present)
			acts = append(acts, Action{Kind: ActBannerOff})
		}
		n.Rec.LastClose = ReasonFertig
		acts = append(acts, closeActions()...)
		switch n.Rec.Mode {
		case ModeAufAnfrage:
			n.Rec.Grant = false
		case ModeStaendig:
			// Q1 (to general-platform-25): in ständig, "fertig" ends the visit and
			// the standing grant stays; only her Sperren locks ständig.
			if n.State() != Zu {
				acts = append(acts, openActions()...)
			}
		}
		acts = append(acts, Action{Kind: ActTamperCheck})

	case EvModeSet:
		if e.Mode == n.Rec.Mode || (e.Mode != ModeAufAnfrage && e.Mode != ModeStaendig) {
			break
		}
		wasOpen := n.State() != Zu
		n.Rec.Mode = e.Mode
		n.Rec.Grant = false
		n.Rec.LockedByHer = false
		switch e.Mode {
		case ModeStaendig:
			// Switching to ständig opens the standing grant (its own consent is
			// shown by her window before the command is sent).
			if !wasOpen && n.State() != Zu {
				acts = append(acts, openActions()...)
			}
		case ModeAufAnfrage:
			// The standing grant ends.
			if n.Rec.Visit != nil {
				n.closeVisit(now, ReasonModus, !n.Present)
				acts = append(acts, Action{Kind: ActBannerOff})
			}
			n.Rec.LastClose = ReasonModus
			acts = append(acts, closeActions()...)
		}

	case EvSessionStarted:
		if n.State() == Zu {
			// A session while closed: someone got around the gate, or sshd was
			// still running when the service restarted. Record it, so she sees
			// it, and close.
			v := Visit{From: now, Conns: []Conn{e.Conn.startedAt(now)}}
			n.Rec.Visit = &v
			n.closeVisit(now, ReasonUnerwartet, true)
			acts = append(acts, closeActions()...)
			break
		}
		if n.Rec.Visit == nil {
			n.Rec.Visit = &Visit{From: now, SeenLive: n.Present}
			acts = append(acts, Action{Kind: ActBannerOn})
		}
		if !n.Rec.Visit.has(e.Conn.ID) {
			n.Rec.Visit.Conns = append(n.Rec.Visit.Conns, e.Conn.startedAt(now))
		}

	case EvSessionEnded:
		if n.Rec.Visit == nil {
			break
		}
		n.Rec.Visit.end(e.Conn.ID, now)
		n.Rec.Visit.trim()
		if n.Rec.Visit.activeCount() == 0 {
			n.closeVisit(now, ReasonEnde, !n.Present)
			acts = append(acts, Action{Kind: ActBannerOff}, Action{Kind: ActTamperCheck})
		}

	case EvHerPresent:
		n.Present = true
		if n.Rec.Visit != nil {
			n.Rec.Visit.SeenLive = true
			acts = append(acts, Action{Kind: ActBannerOn})
		}

	case EvHerAway:
		n.Present = false

	case EvAbsenceAck:
		// She saw the oldest Count pending notices (the window shows them
		// oldest first, a page at a time); the rest stay pending.
		left := e.Count
		for i := range n.Rec.History {
			if left <= 0 {
				break
			}
			if n.Rec.History[i].NeedsNotice() {
				n.Rec.History[i].Acked = true
				left--
			}
		}
	}
	// "After every session: the tamper check": whichever way a visit ended.
	if n.closedVisit {
		n.closedVisit = false
		if !hasAction(acts, ActTamperCheck) {
			acts = append(acts, Action{Kind: ActTamperCheck})
		}
	}
	return n, acts
}

func hasAction(acts []Action, k ActionKind) bool {
	for _, a := range acts {
		if a.Kind == k {
			return true
		}
	}
	return false
}

// closeVisit ends the open visit at now, moves it to the history, and marks
// whether it ended while she was away.
func (c *Core) closeVisit(now time.Time, reason string, away bool) {
	v := c.Rec.Visit
	if v == nil {
		return
	}
	for i := range v.Conns {
		if v.Conns[i].To.IsZero() {
			v.Conns[i].To = now
		}
	}
	v.To = now
	v.EndReason = reason
	v.EndedAway = away
	v.trim()
	c.closedVisit = true
	c.Rec.History = append(c.Rec.History, *v)
	if len(c.Rec.History) > HistoryCap {
		c.Rec.History = c.Rec.History[len(c.Rec.History)-HistoryCap:]
	}
	c.Rec.Visit = nil
}
