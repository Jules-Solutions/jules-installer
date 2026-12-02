package helper

import (
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

var (
	zurich = mustLoc("Europe/Zurich")
	// 1 Dec 2026, 15:00 in Zurich.
	now = time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
)

func mustLoc(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone(name, 3600)
	}
	return loc
}

func testCatalog(t *testing.T) *i18n.Catalog {
	t.Helper()
	b, err := os.ReadFile("testdata/gate-keys.toml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := i18n.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClock(t *testing.T) {
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 1, 13, 5, 0, 0, time.UTC), "14:05"},
		{time.Date(2026, 11, 30, 22, 59, 0, 0, time.UTC), "30.11. 23:59"},
		{time.Date(2026, 11, 30, 23, 1, 0, 0, time.UTC), "00:01"}, // already 1 Dec in Zurich
		{time.Date(2025, 12, 31, 9, 0, 0, 0, time.UTC), "31.12.2025 10:00"},
	} {
		if got := Clock(c.at, now, zurich); got != c.want {
			t.Errorf("Clock(%s) = %q, want %q", c.at, got, c.want)
		}
	}
}

// Nothing shows with no active connection and nothing waiting (his answer
// to d5); the banner shows exactly when the gate reports an active visit.
func TestDecide(t *testing.T) {
	since := time.Date(2026, 12, 1, 13, 5, 0, 0, time.UTC)
	from := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	to := from.Add(40 * time.Minute)
	for _, c := range []struct {
		name   string
		resp   gate.Response
		banner bool
		lines  []Text
		more   string
	}{
		{name: "zu", resp: gate.Response{OK: true, State: gate.Zu}},
		{name: "offen", resp: gate.Response{OK: true, State: gate.Offen, Granted: true}},
		{name: "verbunden", resp: gate.Response{OK: true, State: gate.Verbunden, Banner: &gate.Banner{Since: since, Conns: 1}}, banner: true},
		{name: "a visit while she was away", resp: gate.Response{OK: true, State: gate.Zu,
			Notices: []gate.Visit{{From: from, To: to}}, NoticesTotal: 1},
			lines: []Text{{Key: KeyNoticeLine, Vars: map[string]string{"von": "30.11. 21:00", "bis": "30.11. 21:40"}}}},
		{name: "connected again, the old one waiting", resp: gate.Response{OK: true, State: gate.Verbunden,
			Banner:  &gate.Banner{Since: since, Conns: 2},
			Notices: []gate.Visit{{From: from, To: to}, {From: since}}, NoticesTotal: 5},
			banner: true,
			lines: []Text{
				{Key: KeyNoticeLine, Vars: map[string]string{"von": "30.11. 21:00", "bis": "30.11. 21:40"}},
				{Key: KeyNoticeLineActive, Vars: map[string]string{"von": "14:05"}},
			},
			more: "3"},
	} {
		s := Decide(c.resp, now, zurich)
		if (s.Banner != nil) != c.banner {
			t.Errorf("%s: banner %v, want %v", c.name, s.Banner != nil, c.banner)
		}
		if c.banner && s.Banner.Line.Vars["zeit"] != "14:05" {
			t.Errorf("%s: banner time %q", c.name, s.Banner.Line.Vars["zeit"])
		}
		if len(c.lines) == 0 {
			if s.Notice != nil {
				t.Errorf("%s: a notice shows: %+v", c.name, s.Notice)
			}
			if !c.banner && !s.Empty() {
				t.Errorf("%s: something shows: %+v", c.name, s)
			}
			continue
		}
		if s.Notice == nil {
			t.Fatalf("%s: no notice", c.name)
		}
		if !reflect.DeepEqual(s.Notice.Lines, c.lines) {
			t.Errorf("%s: lines %+v, want %+v", c.name, s.Notice.Lines, c.lines)
		}
		if s.Notice.Count != len(c.resp.Notices) {
			t.Errorf("%s: count %d, want the %d shown", c.name, s.Notice.Count, len(c.resp.Notices))
		}
		switch {
		case c.more == "" && s.Notice.More != nil:
			t.Errorf("%s: more %+v, want none", c.name, s.Notice.More)
		case c.more != "" && (s.Notice.More == nil || s.Notice.More.Vars["anzahl"] != c.more):
			t.Errorf("%s: more %+v, want %s", c.name, s.Notice.More, c.more)
		}
	}
}

func TestRenderBothAddresses(t *testing.T) {
	c := testCatalog(t)
	s := Decide(gate.Response{OK: true, State: gate.Verbunden,
		Banner:  &gate.Banner{Since: time.Date(2026, 12, 1, 13, 5, 0, 0, time.UTC)},
		Notices: []gate.Visit{{From: time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC), To: time.Date(2026, 11, 30, 20, 40, 0, 0, time.UTC)}}, NoticesTotal: 2,
	}, now, zurich)
	for _, a := range i18n.Addresses {
		r, err := Render(s, c.For(a))
		if err != nil {
			t.Fatalf("%s: %v", a, err)
		}
		if r.Banner.Line != "Jules ist verbunden seit 14:05" || r.Banner.Action != "Trennen" {
			t.Errorf("%s: banner %+v", a, r.Banner)
		}
		want := []string{"30.11. 21:00 bis 30.11. 21:40", "und 1 weitere Male"}
		if !reflect.DeepEqual(r.Notice.Lines, want) || r.Notice.Count != 1 {
			t.Errorf("%s: notice %+v", a, r.Notice)
		}
	}
	// A key the catalog lacks fails the whole render: nothing shows half.
	s.Banner.Action.Key = "gate.banner.fehlt"
	if _, err := Render(s, c.For(i18n.Du)); err == nil {
		t.Fatal("rendered with a missing key")
	}
}

// Every key the helper shows is in the embedded catalog, with the
// placeholders the helper fills. Red until gi-ui-1 adds the gate.* texts.
func TestKeysInCatalog(t *testing.T) {
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	draft := testCatalog(t)
	for _, k := range Keys {
		if !c.Has(k) {
			t.Errorf("catalog lacks %s", k)
			continue
		}
		if got, want := c.Placeholders(k), draft.Placeholders(k); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: placeholders %v, the helper fills %v", k, got, want)
		}
	}
}
