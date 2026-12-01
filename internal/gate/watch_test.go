package gate

import (
	"reflect"
	"testing"
	"time"
)

// feed reads both sources successfully at now.
func feed(w *Watch, now time.Time) {
	w.SourceRead(true, now)
	w.ConnRead(true, now)
}

func evals(w *Watch, now time.Time, connected, present bool) []EventKind {
	return w.Evaluate(now, connected, present)
}

func TestWatchNotArmedReportsNothing(t *testing.T) {
	var w Watch
	// Boot: the EventLog service not running yet. Hours pass; nothing counts.
	if got := evals(&w, at(3600), false, false); got != nil {
		t.Fatalf("unarmed watch reported %v", got)
	}
	if w.Healthy() {
		t.Fatal("unarmed watch healthy")
	}
}

func TestWatchHealthyNeedsReadsAfterArming(t *testing.T) {
	var w Watch
	feed(&w, at(0)) // a read before arming does not count
	w.Arm(at(5))
	if got := evals(&w, at(6), false, false); got != nil {
		t.Fatalf("no read since arming: %v, want nothing yet", got)
	}
	feed(&w, at(7))
	if got := evals(&w, at(7), false, false); !reflect.DeepEqual(got, []EventKind{EvWatchHealthy}) {
		t.Fatalf("reads after arming: %v, want healthy", got)
	}
	if got := evals(&w, at(8), false, false); got != nil {
		t.Fatalf("healthy again reported %v; events report changes only", got)
	}
}

// At boot the 10 s count starts only once the event-log service runs.
func TestWatchBootGrace(t *testing.T) {
	var w Watch
	w.Arm(at(100))
	if got := evals(&w, at(100).Add(DeafAfter-time.Millisecond), false, false); got != nil {
		t.Fatalf("inside the grace: %v", got)
	}
	if got := evals(&w, at(100).Add(DeafAfter), false, false); !reflect.DeepEqual(got, []EventKind{EvWatchDeaf}) {
		t.Fatalf("no read for DeafAfter after arming: %v, want deaf", got)
	}
}

func TestWatchDeafAfter(t *testing.T) {
	for _, which := range []string{"source", "process list"} {
		var w Watch
		w.Arm(at(0))
		feed(&w, at(0))
		evals(&w, at(0), false, false)
		// One source keeps reading, the other stops at 1 s.
		feed(&w, at(1))
		for s := 2; s <= 11; s++ {
			if which == "source" {
				w.ConnRead(true, at(s))
				w.SourceRead(false, at(s))
			} else {
				w.SourceRead(true, at(s))
				w.ConnRead(false, at(s))
			}
		}
		if got := evals(&w, at(1).Add(DeafAfter-100*time.Millisecond), false, false); got != nil {
			t.Fatalf("%s unreadable 9.9 s: %v, want nothing", which, got)
		}
		if got := evals(&w, at(1).Add(DeafAfter), false, false); !reflect.DeepEqual(got, []EventKind{EvWatchDeaf}) {
			t.Fatalf("%s unreadable 10 s: %v, want deaf", which, got)
		}
		feed(&w, at(12))
		if got := evals(&w, at(12), false, false); !reflect.DeepEqual(got, []EventKind{EvWatchHealthy}) {
			t.Fatalf("%s readable again: %v, want healthy", which, got)
		}
	}
}

func healthyWatch(now time.Time) *Watch {
	w := &Watch{}
	w.Arm(now)
	feed(w, now)
	w.Evaluate(now, false, false)
	return w
}

// A heartbeat without the banner acknowledgment counts as no banner.
func TestWatchHelperNeedsAcknowledgment(t *testing.T) {
	w := healthyWatch(at(0))
	// A connection starts while she is present at 1 s; her helper beats but
	// never acknowledges a shown banner.
	for s := 1; s <= 16; s++ {
		feed(w, at(s))
		w.Heartbeat(false, at(s))
		got := evals(w, at(s), true, true)
		if s < 16 && got != nil {
			t.Fatalf("at %d s: %v, want nothing yet", s, got)
		}
		if s == 16 && !reflect.DeepEqual(got, []EventKind{EvHelperUnreachable}) {
			t.Fatalf("15 s without acknowledgment: %v, want helper-unreachable", got)
		}
	}
}

func TestWatchHelperAcknowledged(t *testing.T) {
	w := healthyWatch(at(0))
	for s := 1; s <= 60; s++ {
		feed(w, at(s))
		if s%5 == 0 {
			w.Heartbeat(true, at(s))
		}
		if got := evals(w, at(s), true, true); got != nil {
			t.Fatalf("at %d s with acknowledgments every 5 s: %v", s, got)
		}
	}
}

// When she is away nothing needs her helper: no close, the visit is shown later.
func TestWatchAwayNeedsNoHelper(t *testing.T) {
	w := healthyWatch(at(0))
	for s := 1; s <= 120; s++ {
		feed(w, at(s))
		if got := evals(w, at(s), true, false); got != nil {
			t.Fatalf("away at %d s: %v, want nothing", s, got)
		}
	}
}

// The grace starts when the banner becomes needed, not at the last
// acknowledgment long before.
func TestWatchHelperGraceStartsWhenNeeded(t *testing.T) {
	w := healthyWatch(at(0))
	w.Heartbeat(true, at(0))
	for s := 1; s <= 100; s++ {
		feed(w, at(s))
		evals(w, at(s), false, true)
	}
	// Connected at 100 s: the acknowledgment of 0 s is stale, but the grace
	// runs from 100 s.
	feed(w, at(110))
	if got := evals(w, at(110), true, true); got != nil {
		t.Fatalf("10 s into the need: %v", got)
	}
}

// After a helper failure, health comes back with a heartbeat, or when she leaves.
func TestWatchHelperRecovery(t *testing.T) {
	w := healthyWatch(at(0))
	feed(w, at(16))
	evals(w, at(1), true, true)
	if got := evals(w, at(16), true, true); !reflect.DeepEqual(got, []EventKind{EvHelperUnreachable}) {
		t.Fatalf("setup: %v", got)
	}
	// The gate closed, so not connected. Without a heartbeat it stays failed.
	feed(w, at(20))
	if got := evals(w, at(20), false, true); got != nil {
		t.Fatalf("no heartbeat yet: %v, want nothing", got)
	}
	w.Heartbeat(false, at(21))
	feed(w, at(21))
	if got := evals(w, at(21), false, true); !reflect.DeepEqual(got, []EventKind{EvWatchHealthy}) {
		t.Fatalf("heartbeat back: %v, want healthy", got)
	}

	w2 := healthyWatch(at(0))
	evals(w2, at(1), true, true)
	feed(w2, at(16))
	evals(w2, at(16), true, true)
	feed(w2, at(20))
	if got := evals(w2, at(20), false, false); !reflect.DeepEqual(got, []EventKind{EvWatchHealthy}) {
		t.Fatalf("she left: %v, want healthy", got)
	}
}

func TestWatchBounds(t *testing.T) {
	// The spoke's numbers: closed within 10 s, helper restarted within 15 s,
	// heartbeat every 5 s.
	if DeafAfter != 10*time.Second || HelperGrace != 15*time.Second || HeartbeatEvery != 5*time.Second {
		t.Fatalf("bounds %v %v %v, want 10 s, 15 s, 5 s (support-gate.md)", DeafAfter, HelperGrace, HeartbeatEvery)
	}
	if HelperGrace < 2*HeartbeatEvery {
		t.Fatal("the helper grace must cover at least two heartbeats")
	}
}
