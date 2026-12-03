package gate

import (
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func ev(k EventKind, sec int) Event { return Event{Kind: k, At: at(sec)} }

func conn(id string) Conn { return Conn{ID: id, Remote: "100.101.102.103"} }

func actKinds(acts []Action) []ActionKind {
	out := make([]ActionKind, 0, len(acts))
	for _, a := range acts {
		out = append(out, a.Kind)
	}
	return out
}

func seq(parts ...[]ActionKind) []ActionKind {
	out := []ActionKind{}
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func one(k ActionKind) []ActionKind { return []ActionKind{k} }

// core builds a core in a mode, healthy and present unless told otherwise.
func core(m Mode, grant, locked bool) Core {
	return Core{Rec: Record{V: RecordVersion, Mode: m, Grant: grant, LockedByHer: locked}, Healthy: true, Present: true}
}

func run(t *testing.T, c Core, evs ...Event) (Core, []ActionKind) {
	t.Helper()
	var all []ActionKind
	for _, e := range evs {
		var acts []Action
		c, acts = Step(c, e)
		all = append(all, actKinds(acts)...)
	}
	return c, all
}

func TestStateDerivation(t *testing.T) {
	cases := []struct {
		name string
		c    Core
		want State
	}{
		{"auf Anfrage without grant", core(ModeAufAnfrage, false, false), Zu},
		{"auf Anfrage with grant", core(ModeAufAnfrage, true, false), Offen},
		{"auf Anfrage with grant, watch not healthy", Core{Rec: Record{Mode: ModeAufAnfrage, Grant: true}}, Zu},
		{"ständig", core(ModeStaendig, false, false), Offen},
		{"ständig locked by her", core(ModeStaendig, false, true), Zu},
		{"nicht", core(ModeNicht, true, false), Zu},
	}
	for _, tc := range cases {
		if got := tc.c.State(); got != tc.want {
			t.Errorf("%s: State() = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// The spoke's States block: zu --her "Jules hereinlassen"--> offen --Jules
// connects--> verbunden --last connection ends--> offen.
func TestHappyPathAufAnfrage(t *testing.T) {
	c := core(ModeAufAnfrage, false, false)

	c, acts := run(t, c, ev(EvHerOpen, 0))
	if c.State() != Offen || !reflect.DeepEqual(acts, OpenOrder) {
		t.Fatalf("her open: state %s actions %v, want offen %v", c.State(), acts, OpenOrder)
	}

	c, acts = run(t, c, Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")})
	if c.State() != Verbunden || !reflect.DeepEqual(acts, one(ActBannerOn)) {
		t.Fatalf("connect: state %s actions %v, want verbunden [banner-on]", c.State(), acts)
	}

	// A further connection is added to the same visit, with no second banner.
	c, acts = run(t, c, Event{Kind: EvSessionStarted, At: at(20), Conn: conn("b")})
	if len(acts) != 0 || len(c.Rec.Visit.Conns) != 2 {
		t.Fatalf("second connection: actions %v conns %d, want none and 2", acts, len(c.Rec.Visit.Conns))
	}

	c, acts = run(t, c, Event{Kind: EvSessionEnded, At: at(30), Conn: conn("a")})
	if c.State() != Verbunden || len(acts) != 0 {
		t.Fatalf("first ends: state %s actions %v, want verbunden and none", c.State(), acts)
	}

	c, acts = run(t, c, Event{Kind: EvSessionEnded, At: at(40), Conn: conn("b")})
	if c.State() != Offen || !reflect.DeepEqual(acts, []ActionKind{ActBannerOff, ActTamperCheck}) {
		t.Fatalf("last ends: state %s actions %v, want offen [banner-off tamper-check]", c.State(), acts)
	}
	if len(c.Rec.History) != 1 {
		t.Fatalf("history %d entries, want 1", len(c.Rec.History))
	}
	v := c.Rec.History[0]
	if !v.From.Equal(at(10)) || !v.To.Equal(at(40)) || v.EndReason != ReasonEnde || !v.SeenLive || v.EndedAway || v.NeedsNotice() {
		t.Fatalf("history entry %+v: want 10..40, ende, seen live, no notice", v)
	}
	if !c.Rec.Grant {
		t.Fatal("the grant ended with the connection; it lasts until fertig or Sperren")
	}
}

// offen | verbunden --(fertig | Sperren | Trennen | watch deaf | helper unreachable)--> zu
func TestCloseEdgesAufAnfrage(t *testing.T) {
	cases := []struct {
		name   string
		ev     Event
		reason string
		tamper bool
	}{
		{"fertig", ev(EvFertig, 50), ReasonFertig, true},
		{"Sperren", Event{Kind: EvHerLock, At: at(50), Reason: ReasonSperren}, ReasonSperren, false},
		{"Trennen", Event{Kind: EvHerLock, At: at(50), Reason: ReasonTrennen}, ReasonTrennen, false},
		{"watch deaf", ev(EvWatchDeaf, 50), ReasonWatchDeaf, false},
		{"helper unreachable", ev(EvHelperUnreachable, 50), ReasonHelperUnreachable, false},
		{"fault", ev(EvFault, 50), ReasonFault, false},
	}
	for _, tc := range cases {
		for _, connected := range []bool{false, true} {
			c := core(ModeAufAnfrage, true, false)
			if connected {
				c, _ = run(t, c, Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")})
			}
			c, acts := run(t, c, tc.ev)
			if c.State() != Zu {
				t.Errorf("%s (connected %t): state %s, want zu", tc.name, connected, c.State())
			}
			if c.Rec.Grant {
				t.Errorf("%s (connected %t): grant kept; re-opening must take her click", tc.name, connected)
			}
			want := []ActionKind{}
			if connected {
				want = append(want, ActBannerOff)
			}
			want = append(want, CloseOrder...)
			// "After every session": a tamper check whenever a visit closed, and on fertig.
			if tc.tamper || connected {
				want = append(want, ActTamperCheck)
			}
			if !reflect.DeepEqual(acts, want) {
				t.Errorf("%s (connected %t): actions %v, want %v", tc.name, connected, acts, want)
			}
			if connected {
				if len(c.Rec.History) != 1 || c.Rec.History[0].EndReason != tc.reason {
					t.Errorf("%s: history %+v, want one visit ended by %s", tc.name, c.Rec.History, tc.reason)
				}
				if c.Rec.Visit != nil {
					t.Errorf("%s: visit still open", tc.name)
				}
			}
			if c.Rec.LastClose != tc.reason {
				t.Errorf("%s: last close %q, want %q", tc.name, c.Rec.LastClose, tc.reason)
			}
		}
	}
}

// "Sperren" and "Trennen" hold across reboots in every mode (Q2: Trennen is a Sperren).
func TestLockHoldsAcrossReboot(t *testing.T) {
	for _, m := range []Mode{ModeAufAnfrage, ModeStaendig} {
		for _, reason := range []string{ReasonSperren, ReasonTrennen} {
			c := core(m, m == ModeAufAnfrage, false)
			c, _ = run(t, c, Event{Kind: EvHerLock, At: at(1), Reason: reason})
			c, acts := run(t, c, ev(EvBoot, 100), ev(EvWatchHealthy, 101))
			if c.State() != Zu {
				t.Errorf("%s after %s and a reboot: state %s, want zu", m, reason, c.State())
			}
			if !reflect.DeepEqual(acts, CloseOrder) {
				t.Errorf("%s after %s and a reboot: actions %v, want only the re-assert %v", m, reason, acts, CloseOrder)
			}
		}
	}
}

// reboot: zu stays zu; a grant stays offen (after the watch is healthy, never
// before); ständig stays offen unless she locked it.
func TestBoot(t *testing.T) {
	cases := []struct {
		name       string
		c          Core
		bootActs   []ActionKind
		healthActs []ActionKind
		after      State
	}{
		{"zu stays zu (auf Anfrage)", core(ModeAufAnfrage, false, false), CloseOrder, []ActionKind{}, Zu},
		{"a grant stays offen", core(ModeAufAnfrage, true, false), []ActionKind{}, OpenOrder, Offen},
		{"ständig stays offen", core(ModeStaendig, false, false), []ActionKind{}, OpenOrder, Offen},
		{"ständig locked stays zu", core(ModeStaendig, false, true), CloseOrder, []ActionKind{}, Zu},
		{"nicht stays zu", core(ModeNicht, false, false), CloseOrder, []ActionKind{}, Zu},
	}
	for _, tc := range cases {
		c, acts := run(t, tc.c, ev(EvBoot, 0))
		if c.Healthy || c.Present {
			t.Errorf("%s: boot left healthy %t present %t, want both false", tc.name, c.Healthy, c.Present)
		}
		if c.State() != Zu {
			t.Errorf("%s: before the watch is healthy the state is %s, want zu (sshd not started)", tc.name, c.State())
		}
		if !reflect.DeepEqual(seq(acts), seq(tc.bootActs)) {
			t.Errorf("%s: boot actions %v, want %v", tc.name, acts, tc.bootActs)
		}
		c, acts = run(t, c, ev(EvWatchHealthy, 5))
		if !reflect.DeepEqual(seq(acts), seq(tc.healthActs)) {
			t.Errorf("%s: healthy actions %v, want %v", tc.name, acts, tc.healthActs)
		}
		if c.State() != tc.after {
			t.Errorf("%s: state after healthy %s, want %s", tc.name, c.State(), tc.after)
		}
	}
}

// A visit open when the service went down is closed at boot and shown to her.
func TestBootClosesOpenVisit(t *testing.T) {
	c := core(ModeAufAnfrage, true, false)
	c, _ = run(t, c, Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")})
	c, _ = run(t, c, ev(EvBoot, 100))
	if c.Rec.Visit != nil || len(c.Rec.History) != 1 {
		t.Fatalf("visit %v history %d, want closed into the history", c.Rec.Visit, len(c.Rec.History))
	}
	v := c.Rec.History[0]
	if v.EndReason != ReasonNeustart || !v.NeedsNotice() {
		t.Fatalf("entry %+v: want ended by neustart, needing notice", v)
	}
	if !c.Rec.Grant {
		t.Fatal("a grant survives the reboot")
	}
	// Its tamper check waits for the healthy watch, then runs once.
	if !c.Rec.TamperPending {
		t.Fatal("the visit closed at boot left no tamper check pending")
	}
	c, acts := run(t, c, ev(EvWatchHealthy, 101))
	if !reflect.DeepEqual(acts, seq(OpenOrder, one(ActTamperCheck))) || c.Rec.TamperPending {
		t.Fatalf("healthy after boot: actions %v pending %t, want open then the tamper check", acts, c.Rec.TamperPending)
	}
}

// Fail closed, then: in auf Anfrage re-opening takes her click; in ständig
// the gate re-opens by itself once the watch is healthy.
func TestReopenAfterFailClosed(t *testing.T) {
	for _, k := range []EventKind{EvWatchDeaf, EvHelperUnreachable, EvFault} {
		c, _ := run(t, core(ModeAufAnfrage, true, false), ev(k, 1))
		c, acts := run(t, c, ev(EvWatchHealthy, 2))
		if c.State() != Zu || len(acts) != 0 {
			t.Errorf("auf Anfrage after %s then healthy: state %s actions %v, want zu and none", k, c.State(), acts)
		}
		c, acts = run(t, c, ev(EvHerOpen, 3))
		if c.State() != Offen || !reflect.DeepEqual(acts, OpenOrder) {
			t.Errorf("auf Anfrage after %s, her click: state %s actions %v", k, c.State(), acts)
		}

		s, _ := run(t, core(ModeStaendig, false, false), ev(k, 1))
		if s.State() != Zu {
			t.Errorf("ständig after %s: state %s, want zu", k, s.State())
		}
		s, acts = run(t, s, ev(EvWatchHealthy, 2))
		if s.State() != Offen || !reflect.DeepEqual(acts, OpenOrder) {
			t.Errorf("ständig after %s then healthy: state %s actions %v, want offen %v", k, s.State(), acts, OpenOrder)
		}
	}
}

// Q1: in ständig, "fertig" ends the visit and the standing grant stays.
func TestFertigInStaendig(t *testing.T) {
	c := core(ModeStaendig, false, false)
	c, _ = run(t, c, Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")})
	c, acts := run(t, c, ev(EvFertig, 20))
	if c.State() != Offen {
		t.Fatalf("state %s, want offen", c.State())
	}
	want := seq(one(ActBannerOff), CloseOrder, OpenOrder, one(ActTamperCheck))
	if !reflect.DeepEqual(acts, want) {
		t.Fatalf("actions %v, want %v", acts, want)
	}
	if len(c.Rec.History) != 1 || c.Rec.History[0].EndReason != ReasonFertig {
		t.Fatalf("history %+v, want one visit ended by fertig", c.Rec.History)
	}
}

func TestHerOpen(t *testing.T) {
	// From zu in auf Anfrage: opens.
	c, acts := run(t, core(ModeAufAnfrage, false, false), ev(EvHerOpen, 1))
	if c.State() != Offen || !reflect.DeepEqual(acts, OpenOrder) || !c.Rec.Grant {
		t.Fatalf("auf Anfrage: state %s actions %v grant %t", c.State(), acts, c.Rec.Grant)
	}
	// Already open: nothing to do.
	_, acts = run(t, c, ev(EvHerOpen, 2))
	if len(acts) != 0 {
		t.Fatalf("open twice: actions %v, want none", acts)
	}
	// ständig locked: her click unlocks.
	c, acts = run(t, core(ModeStaendig, false, true), ev(EvHerOpen, 1))
	if c.State() != Offen || c.Rec.LockedByHer || !reflect.DeepEqual(acts, OpenOrder) {
		t.Fatalf("ständig locked: state %s locked %t actions %v", c.State(), c.Rec.LockedByHer, acts)
	}
	// Not healthy yet: the grant is recorded, nothing opens until healthy.
	c = core(ModeAufAnfrage, false, false)
	c.Healthy = false
	c, acts = run(t, c, ev(EvHerOpen, 1))
	if c.State() != Zu || len(acts) != 0 || !c.Rec.Grant {
		t.Fatalf("not healthy: state %s actions %v grant %t", c.State(), acts, c.Rec.Grant)
	}
	c, acts = run(t, c, ev(EvWatchHealthy, 2))
	if c.State() != Offen || !reflect.DeepEqual(acts, OpenOrder) {
		t.Fatalf("then healthy: state %s actions %v", c.State(), acts)
	}
	// nicht: no support installed, nothing happens.
	c, acts = run(t, core(ModeNicht, false, false), ev(EvHerOpen, 1))
	if c.State() != Zu || len(acts) != 0 || c.Rec.Grant {
		t.Fatalf("nicht: state %s actions %v grant %t", c.State(), acts, c.Rec.Grant)
	}
}

func TestModeSet(t *testing.T) {
	// auf Anfrage (zu) -> ständig: opens.
	c, acts := run(t, core(ModeAufAnfrage, false, false), Event{Kind: EvModeSet, At: at(1), Mode: ModeStaendig})
	if c.Rec.Mode != ModeStaendig || c.State() != Offen || !reflect.DeepEqual(acts, OpenOrder) {
		t.Fatalf("to ständig: mode %s state %s actions %v", c.Rec.Mode, c.State(), acts)
	}
	// ständig (connected) -> auf Anfrage: the standing grant ends, sessions end.
	c, _ = run(t, c, Event{Kind: EvSessionStarted, At: at(2), Conn: conn("a")})
	c, acts = run(t, c, Event{Kind: EvModeSet, At: at(3), Mode: ModeAufAnfrage})
	if c.Rec.Mode != ModeAufAnfrage || c.State() != Zu || !reflect.DeepEqual(acts, seq(one(ActBannerOff), CloseOrder, one(ActTamperCheck))) {
		t.Fatalf("to auf Anfrage: mode %s state %s actions %v", c.Rec.Mode, c.State(), acts)
	}
	// Same mode, or nicht, or unknown: nothing.
	for _, m := range []Mode{ModeAufAnfrage, ModeNicht, Mode("immer")} {
		c2, acts := run(t, c, Event{Kind: EvModeSet, At: at(4), Mode: m})
		if c2.Rec.Mode != ModeAufAnfrage || len(acts) != 0 {
			t.Errorf("mode %q: mode %s actions %v, want unchanged", m, c2.Rec.Mode, acts)
		}
	}
}

// A session while the gate is zu: recorded, shown to her, and closed.
func TestUnexpectedSession(t *testing.T) {
	c, acts := run(t, core(ModeAufAnfrage, false, false), Event{Kind: EvSessionStarted, At: at(5), Conn: conn("x")})
	if want := seq(CloseOrder, one(ActTamperCheck)); c.State() != Zu || !reflect.DeepEqual(acts, want) {
		t.Fatalf("state %s actions %v, want zu %v", c.State(), acts, want)
	}
	if len(c.Rec.History) != 1 || c.Rec.History[0].EndReason != ReasonUnerwartet || !c.Rec.History[0].NeedsNotice() {
		t.Fatalf("history %+v, want one unexpected visit needing notice", c.Rec.History)
	}
}

// Away: an entry that began or ended while she was away is shown at her
// next sign-in or unlock; one she watched live is not.
func TestAbsenceNotices(t *testing.T) {
	away := core(ModeAufAnfrage, true, false)
	away.Present = false

	// Began and ended while she was away.
	c, _ := run(t, away,
		Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")},
		Event{Kind: EvSessionEnded, At: at(20), Conn: conn("a")})
	if n := c.Rec.PendingNotices(); len(n) != 1 {
		t.Fatalf("away visit: %d notices, want 1", len(n))
	}
	// She comes back: a banner only if a connection is still active.
	c, acts := run(t, c, ev(EvHerPresent, 30))
	if len(acts) != 0 {
		t.Fatalf("present with no connection: actions %v, want none (nothing shows)", acts)
	}
	c, _ = run(t, c, Event{Kind: EvAbsenceAck, At: at(31), Count: 1})
	if n := c.Rec.PendingNotices(); len(n) != 0 {
		t.Fatalf("after her ack: %d notices, want 0", len(n))
	}

	// Began while present, ended while she was away: shown.
	c, _ = run(t, core(ModeAufAnfrage, true, false),
		Event{Kind: EvSessionStarted, At: at(10), Conn: conn("b")},
		ev(EvHerAway, 15),
		Event{Kind: EvSessionEnded, At: at(20), Conn: conn("b")})
	if n := c.Rec.PendingNotices(); len(n) != 1 {
		t.Fatalf("ended away: %d notices, want 1", len(n))
	}

	// Began while away, she came back during it, it ended while present: the
	// banner showed it, so no notice.
	c, acts = run(t, away,
		Event{Kind: EvSessionStarted, At: at(10), Conn: conn("c")},
		ev(EvHerPresent, 15))
	if !reflect.DeepEqual(acts, []ActionKind{ActBannerOn, ActBannerOn}) {
		t.Fatalf("began away then present: actions %v, want banner-on twice (start, return)", acts)
	}
	c, _ = run(t, c, Event{Kind: EvSessionEnded, At: at(20), Conn: conn("c")})
	if n := c.Rec.PendingNotices(); len(n) != 0 {
		t.Fatalf("seen live: %d notices, want 0", len(n))
	}

	// Closed because her banner could not be shown while she was present:
	// she did not see it, so it is shown later.
	c, _ = run(t, core(ModeAufAnfrage, true, false),
		Event{Kind: EvSessionStarted, At: at(10), Conn: conn("d")},
		ev(EvHelperUnreachable, 25))
	if n := c.Rec.PendingNotices(); len(n) != 1 {
		t.Fatalf("helper unreachable: %d notices, want 1", len(n))
	}
}

func TestStepDoesNotMutateInput(t *testing.T) {
	c := core(ModeAufAnfrage, true, false)
	c, _ = run(t, c, Event{Kind: EvSessionStarted, At: at(10), Conn: conn("a")})
	before := c.Rec.clone()
	_, _ = Step(c, Event{Kind: EvSessionEnded, At: at(20), Conn: conn("a")})
	_, _ = Step(c, ev(EvFertig, 20))
	if !reflect.DeepEqual(before, c.Rec) {
		t.Fatal("Step changed its input record")
	}
}

func TestHistoryCap(t *testing.T) {
	c := core(ModeAufAnfrage, true, false)
	for i := 0; i < HistoryCap+5; i++ {
		id := string(rune('a' + i%26))
		c, _ = run(t, c,
			Event{Kind: EvSessionStarted, At: at(2 * i), Conn: Conn{ID: id}},
			Event{Kind: EvSessionEnded, At: at(2*i + 1), Conn: Conn{ID: id}})
	}
	if len(c.Rec.History) != HistoryCap {
		t.Fatalf("history %d, want %d", len(c.Rec.History), HistoryCap)
	}
	if !c.Rec.History[HistoryCap-1].From.Equal(at(2 * (HistoryCap + 4))) {
		t.Fatal("the cap dropped the newest visit instead of the oldest")
	}
}

// Every event kind the package names is handled by Step without panicking,
// from every state.
func TestStepTotal(t *testing.T) {
	kinds := []EventKind{EvBoot, EvWatchHealthy, EvWatchDeaf, EvHelperUnreachable, EvFault, EvHerOpen, EvHerLock,
		EvFertig, EvModeSet, EvSessionStarted, EvSessionEnded, EvHerPresent, EvHerAway, EvAbsenceAck}
	starts := []Core{
		core(ModeAufAnfrage, false, false), core(ModeAufAnfrage, true, false),
		core(ModeStaendig, false, false), core(ModeStaendig, false, true), core(ModeNicht, false, false),
	}
	for _, s := range starts {
		for _, k := range kinds {
			e := Event{Kind: k, At: at(1), Conn: conn("a"), Mode: ModeStaendig}
			n, _ := Step(s, e)
			if n.Rec.Mode == "" {
				t.Fatalf("%s from %s lost the mode", k, s.Rec.Mode)
			}
		}
	}
}
