package gate

import "time"

// Bounds of the fail-closed watch (support-gate.md, Trust boundary, "Fail
// closed"). Prototype row P7 measures the banner's latency on the VM; these
// are the design's bounds, which that measurement must meet.
const (
	// DeafAfter: the event source or the TCP table unreadable this long closes.
	DeafAfter = 10 * time.Second
	// HelperGrace: a connection active, she present, and no banner
	// acknowledgment this long closes.
	HelperGrace = 15 * time.Second
	// HeartbeatEvery: her helper's heartbeat interval.
	HeartbeatEvery = 5 * time.Second
)

type watchPhase int

const (
	phasePending watchPhase = iota // armed, no reading yet, inside the grace
	phaseHealthy
	phaseFailed
)

// Watch tracks whether the gate can see: the OpenSSH/Operational event
// source, the TCP table of port 22, and her helper. It is pure: the engine feeds it
// readings with their times and asks it for events.
type Watch struct {
	armed     bool
	armedAt   time.Time
	sourceOK  time.Time // last successful read of the event source
	connOK    time.Time // last successful read of the TCP table
	ack       time.Time // last heartbeat that carried the banner-visible acknowledgment
	needSince time.Time // since when a banner is needed; zero when none is
	helperBad bool      // HelperGrace passed without an acknowledgment, until her helper beats again or she leaves
	holdUntil time.Time // no healthy verdict before this (Hold)
	phase     watchPhase
}

// FaultHold is how long the gate stays closed after a failure the watch did
// not see itself (an effect of opening failed, the record unwritable) before
// a healthy verdict may open it again: in ständig, a broken effect is
// retried at this pace, not every tick.
const FaultHold = 30 * time.Second

// Hold marks the watch failed until until. The engine calls it when it
// closes for a reason of its own, so that re-opening needs a fresh healthy
// verdict, which the state machine waits for.
func (w *Watch) Hold(until time.Time) {
	if w.phase == phaseHealthy {
		w.phase = phaseFailed
	}
	w.holdUntil = until
}

// Arm starts the count. At boot the engine arms only once the EventLog
// service runs, so a grant survives the reboot instead of being dropped by
// the boot itself. Before Arm the watch reports nothing, and the gate stays
// closed because it is not healthy.
func (w *Watch) Arm(now time.Time) {
	if w.armed {
		return
	}
	w.armed = true
	w.armedAt = now
}

// Armed reports whether the count runs.
func (w *Watch) Armed() bool { return w.armed }

// Healthy reports whether the watch last reported healthy.
func (w *Watch) Healthy() bool { return w.phase == phaseHealthy }

// SourceRead records a read of the event source.
func (w *Watch) SourceRead(ok bool, now time.Time) {
	if ok {
		w.sourceOK = now
	}
}

// ConnRead records a read of the TCP table of port 22 (support-gate.md r5:
// the session witness with the accept lines).
func (w *Watch) ConnRead(ok bool, now time.Time) {
	if ok {
		w.connOK = now
	}
}

// Heartbeat records a heartbeat of her helper. bannerShown is its
// acknowledgment that the banner window is shown and topmost; a heartbeat
// without it counts as no banner. Any heartbeat shows the helper is alive
// again after a failure.
func (w *Watch) Heartbeat(bannerShown bool, now time.Time) {
	if bannerShown {
		w.ack = now
	}
	w.helperBad = false
}

// Evaluate returns the watch's event at now, if its verdict changed.
// connected and present come from the state machine: a banner is needed
// while a connection is active and she is signed in and unlocked. When she
// is away nothing needs her helper; the visit is shown to her later instead.
func (w *Watch) Evaluate(now time.Time, connected, present bool) []EventKind {
	if !w.armed {
		return nil
	}
	since := func(t time.Time) time.Time {
		if t.Before(w.armedAt) {
			return w.armedAt
		}
		return t
	}
	deaf := now.Sub(since(w.sourceOK)) >= DeafAfter || now.Sub(since(w.connOK)) >= DeafAfter
	read := !w.sourceOK.Before(w.armedAt) && !w.connOK.Before(w.armedAt) && !deaf

	if !present {
		w.helperBad = false
	}
	need := connected && present
	switch {
	case !need:
		w.needSince = time.Time{}
	case w.needSince.IsZero():
		w.needSince = now
	}
	if need && !w.helperBad {
		last := w.ack
		if last.Before(w.needSince) {
			last = w.needSince
		}
		if now.Sub(last) >= HelperGrace {
			w.helperBad = true
			w.needSince = time.Time{}
		}
	}

	held := now.Before(w.holdUntil)
	switch w.phase {
	case phasePending:
		if deaf {
			w.phase = phaseFailed
			return []EventKind{EvWatchDeaf}
		}
		if read && !w.helperBad && !held {
			w.phase = phaseHealthy
			return []EventKind{EvWatchHealthy}
		}
	case phaseHealthy:
		if deaf {
			w.phase = phaseFailed
			return []EventKind{EvWatchDeaf}
		}
		if w.helperBad {
			w.phase = phaseFailed
			return []EventKind{EvHelperUnreachable}
		}
	case phaseFailed:
		if read && !w.helperBad && !held {
			w.phase = phaseHealthy
			return []EventKind{EvWatchHealthy}
		}
	}
	return nil
}
