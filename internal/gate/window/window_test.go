package window

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

var (
	utc = time.UTC
	now = time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
)

// draft is the embedded catalog: the tests draw what she reads.
func draft(t *testing.T) *i18n.Catalog {
	t.Helper()
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func build(t *testing.T, m Model) gui.ViewModel {
	t.Helper()
	if m.Loc == nil {
		m.Now, m.Loc = now, utc
	}
	vm, err := Build(draft(t), m)
	if err != nil {
		t.Fatal(err)
	}
	return vm
}

func text(spans []gui.Span) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

func actionIDs(vm gui.ViewModel) []string {
	var ids []string
	for _, a := range vm.Actions {
		ids = append(ids, a.ID)
	}
	return ids
}

func primary(vm gui.ViewModel) string {
	for _, a := range vm.Actions {
		if a.Primary {
			return a.ID
		}
	}
	return ""
}

// "Jules hereinlassen" or "Sperren" by state (support-gate.md, Parts), with
// the state in words.
func TestBuildMainByState(t *testing.T) {
	since := now.Add(-20 * time.Minute)
	for _, c := range []struct {
		name    string
		resp    gate.Response
		lead    string
		primary string
	}{
		{"zu", gate.Response{OK: true, State: gate.Zu, Mode: gate.ModeAufAnfrage}, "Der Zugang ist zu.", ActHereinlassen},
		{"granted, watch not yet healthy", gate.Response{OK: true, State: gate.Zu, Mode: gate.ModeAufAnfrage, Granted: true}, "wird gerade geöffnet", ActSperren},
		{"offen", gate.Response{OK: true, State: gate.Offen, Mode: gate.ModeAufAnfrage, Granted: true}, "bis er sagt", ActSperren},
		{"ständig offen", gate.Response{OK: true, State: gate.Offen, Mode: gate.ModeStaendig, Granted: true}, "ständig offen", ActSperren},
		{"verbunden", gate.Response{OK: true, State: gate.Verbunden, Mode: gate.ModeAufAnfrage, Granted: true, Banner: &gate.Banner{Since: since}}, "verbunden seit 13:40", ActSperren},
	} {
		vm := build(t, Model{Resp: c.resp, Page: PageMain})
		if got := text(vm.Blocks[0].Spans); vm.Blocks[0].Kind != gui.BlockLead || !strings.Contains(got, c.lead) {
			t.Errorf("%s: lead %q, want it to contain %q", c.name, got, c.lead)
		}
		if p := primary(vm); p != c.primary {
			t.Errorf("%s: primary %q, want %q", c.name, p, c.primary)
		}
		ids := strings.Join(actionIDs(vm), ",")
		if !strings.Contains(ids, ActVerlauf) || !strings.Contains(ids, ActEntfernen) || strings.Contains(ids, ActReparieren) {
			t.Errorf("%s: actions %s", c.name, ids)
		}
	}
}

// The mode is a choice only when her profile offers more than one; "nicht"
// is never a choice here (removal is "Fernwartung entfernen").
func TestBuildModeChoice(t *testing.T) {
	choice := func(vm gui.ViewModel) *gui.Block {
		for i := range vm.Blocks {
			if vm.Blocks[i].Kind == gui.BlockChoice {
				return &vm.Blocks[i]
			}
		}
		return nil
	}
	one := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, Mode: gate.ModeAufAnfrage, Offered: []gate.Mode{gate.ModeAufAnfrage}}})
	if c := choice(one); c != nil {
		t.Fatalf("a choice with one mode offered: %+v", c)
	}
	two := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, Mode: gate.ModeStaendig,
		Offered: []gate.Mode{gate.ModeAufAnfrage, gate.ModeStaendig, gate.ModeNicht}}})
	c := choice(two)
	if c == nil || c.Name != ActModus || len(c.Options) != 2 {
		t.Fatalf("choice %+v, want auf-anfrage and staendig", c)
	}
	if c.Options[0].Selected || !c.Options[1].Selected || c.Options[1].ID != string(gate.ModeStaendig) {
		t.Fatalf("options %+v, want staendig selected", c.Options)
	}
}

// The tamper check's finding: the note, one row per field, "Reparieren".
func TestBuildDrift(t *testing.T) {
	vm := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, Drift: []gate.Drift{
		{Field: "admin_members", Want: "a", Got: "a,b"}, {Field: "block_enabled", Want: "true", Got: "false"},
	}}})
	var note, list bool
	for _, b := range vm.Blocks {
		if b.Kind == gui.BlockNote && b.Tone == gui.ToneStop && strings.Contains(text(b.Spans), "Achtung") {
			note = true
		}
		if b.Kind == gui.BlockList && len(b.Rows) == 2 && b.Rows[0].Label == "Mitglieder der Gruppe Administratoren" {
			list = true
		}
	}
	if !note || !list || !strings.Contains(strings.Join(actionIDs(vm), ","), ActReparieren) {
		t.Fatalf("drift not shown: %+v", vm)
	}
}

// A stand-in that an interrupted Repair left keeps the port shut, and only
// Repair takes it away: her window offers it, and does not call the rule
// somebody else's.
func TestBuildStandInOffersRepair(t *testing.T) {
	drift := gate.Compare(gate.Fingerprint{RuleShape: gate.BlockRuleShape}, gate.Fingerprint{RuleShape: gate.BlockRuleShape + gate.StandInLeft})
	vm := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, Drift: drift}})
	if ids := strings.Join(actionIDs(vm), ","); !strings.Contains(ids, ActReparieren) {
		t.Errorf("actions %s, want Reparieren", ids)
	}
	var rows []string
	for _, b := range vm.Blocks {
		if strings.Contains(text(b.Spans), "gehört nicht zur Fernwartung") {
			t.Errorf("the stand-in is shown as a foreign rule: %s", text(b.Spans))
		}
		for _, r := range b.Rows {
			rows = append(rows, r.Label)
		}
	}
	if !strings.Contains(strings.Join(rows, ","), "Form der Sperrregel") {
		t.Errorf("rows %q, want the block rule's shape", rows)
	}
}

// Another enabled allow rule for SSH is not the gate's: Reparieren never
// changes it (contracts.md section 6). It is shown apart, under a text that
// promises no repair, and alone it offers no Reparieren.
func TestBuildForeignRuleApart(t *testing.T) {
	ft, ok := reflect.TypeOf(gate.Fingerprint{}).FieldByName("OtherPort22Rules")
	if !ok || ft.Tag.Get("json") != fieldForeignRules {
		t.Fatalf("the tamper check reports the foreign rules as %q, the window looks for %q", ft.Tag.Get("json"), fieldForeignRules)
	}
	foreign := gate.Drift{Field: fieldForeignRules, Want: "", Got: "Mein SSH"}
	repairable := gate.Drift{Field: "admin_members", Want: "a", Got: "a,b"}
	notes := func(vm gui.ViewModel) (achtung, fremd []string) {
		for i, b := range vm.Blocks {
			if b.Kind != gui.BlockNote || b.Tone != gui.ToneStop {
				continue
			}
			var rows []string
			if i+1 < len(vm.Blocks) && vm.Blocks[i+1].Kind == gui.BlockList {
				for _, r := range vm.Blocks[i+1].Rows {
					rows = append(rows, r.Label)
				}
			}
			if strings.Contains(text(b.Spans), "gehört nicht zur Fernwartung") {
				fremd = rows
			} else {
				achtung = rows
			}
		}
		return achtung, fremd
	}

	alone := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, Drift: []gate.Drift{foreign}}})
	achtung, fremd := notes(alone)
	if achtung != nil || strings.Join(fremd, ",") != "Weitere Firewall-Regeln für SSH" {
		t.Errorf("foreign rule alone: repairable rows %v, apart %v; want it apart only", achtung, fremd)
	}
	if ids := strings.Join(actionIDs(alone), ","); strings.Contains(ids, ActReparieren) {
		t.Errorf("foreign rule alone offers %s: Reparieren would change nothing", ids)
	}

	both := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, Drift: []gate.Drift{foreign, repairable}}})
	achtung, fremd = notes(both)
	if strings.Join(achtung, ",") != "Mitglieder der Gruppe Administratoren" || strings.Join(fremd, ",") != "Weitere Firewall-Regeln für SSH" {
		t.Errorf("both: repairable rows %v, apart %v; want the administrators under Reparieren and the rule apart", achtung, fremd)
	}
	if ids := strings.Join(actionIDs(both), ","); !strings.Contains(ids, ActReparieren) {
		t.Errorf("both: actions %s, want Reparieren for the repairable drift", ids)
	}
}

// Every field the tamper check can report has its label, so a new field
// cannot reach her as a missing text.
func TestEveryDriftFieldHasALabel(t *testing.T) {
	c := draft(t)
	fields := []string{"record", "observe"}
	ft := reflect.TypeOf(gate.Fingerprint{})
	for i := 0; i < ft.NumField(); i++ {
		fields = append(fields, ft.Field(i).Tag.Get("json"))
	}
	for _, f := range fields {
		if !c.Has(i18n.Key(keyFeldPrefix + f)) {
			t.Errorf("no label for drift field %q", f)
		}
	}
}

// Every reason a visit can end with has its text.
func TestEveryEndReasonHasAText(t *testing.T) {
	c := draft(t)
	for _, r := range []string{gate.ReasonFertig, gate.ReasonSperren, gate.ReasonTrennen, gate.ReasonEntfernen,
		gate.ReasonModus, gate.ReasonEnde, gate.ReasonNeustart, gate.ReasonWatchDeaf, gate.ReasonHelperUnreachable,
		gate.ReasonFault, gate.ReasonUnerwartet} {
		if !c.Has(i18n.Key(keyEndePrefix + strings.ReplaceAll(r, "-", "_"))) {
			t.Errorf("no text for end reason %q", r)
		}
	}
	for _, cmd := range gate.WindowCommands {
		if !c.Has(i18n.Key(keyBefehlPrefix + string(cmd))) {
			t.Errorf("no text for an administrator's %q", cmd)
		}
	}
}

func TestBuildVerlauf(t *testing.T) {
	from := now.Add(-3 * time.Hour)
	resp := gate.Response{OK: true, State: gate.Zu, HistoryTotal: 25, History: []gate.Visit{
		{From: now.Add(-10 * time.Minute)},
		{From: from, To: from.Add(30 * time.Minute), EndReason: gate.ReasonFertig},
		{From: from, To: from.Add(time.Minute), EndReason: gate.ReasonWatchDeaf},
		{From: from, To: from.Add(time.Minute), EndReason: "neu-erfunden", Conns: []gate.Conn{{NoAccept: true}}},
	}, AdminActions: []gate.AdminAction{{At: from, Cmd: gate.CmdOpen}}}
	vm := build(t, Model{Resp: resp, Page: PageVerlauf, Offset: 10})
	var rows []gui.Row
	var admin bool
	for _, b := range vm.Blocks {
		if b.Kind == gui.BlockList && rows == nil {
			rows = b.Rows
		} else if b.Kind == gui.BlockList && len(b.Rows) == 1 && text(b.Rows[0].Value) == "hereingelassen" {
			admin = true
		}
	}
	if len(rows) != 4 || !admin {
		t.Fatalf("rows %+v admin %t", rows, admin)
	}
	want := []struct{ label, value string }{
		{"seit 13:50, noch verbunden", ""},
		{"11:00 bis 11:30", "Jules hat die Arbeit beendet"},
		{"11:00 bis 11:01", "Sicherheitshalber geschlossen: Anmeldungen nicht lesbar"},
		{"11:00 bis 11:01", "beendet · Anmeldung nicht im Protokoll"},
	}
	for i, w := range want {
		if rows[i].Label != w.label || text(rows[i].Value) != w.value {
			t.Errorf("row %d: %q / %q, want %q / %q", i, rows[i].Label, text(rows[i].Value), w.label, w.value)
		}
	}
	// A safety close and a connection without its accept line are each a
	// note on their own; a normal end is not.
	if rows[1].Tone != gui.ToneOK || rows[2].Tone != gui.ToneNote || rows[3].Tone != gui.ToneNote {
		t.Errorf("tones %s %s %s, want ok note note", rows[1].Tone, rows[2].Tone, rows[3].Tone)
	}
	if ids := strings.Join(actionIDs(vm), ","); ids != "zurueck,aelter,neuer" {
		t.Errorf("actions %s, want zurueck,aelter,neuer at offset 10 of 25", ids)
	}
	last := build(t, Model{Resp: gate.Response{OK: true, HistoryTotal: 21, History: resp.History[:1]}, Page: PageVerlauf, Offset: 20})
	if ids := strings.Join(actionIDs(last), ","); ids != "zurueck,neuer" {
		t.Errorf("last page actions %s", ids)
	}
	empty := build(t, Model{Resp: gate.Response{OK: true}, Page: PageVerlauf})
	if text(empty.Blocks[0].Spans) != "Jules war noch nie verbunden." || strings.Join(actionIDs(empty), ",") != "zurueck" {
		t.Errorf("empty Verlauf: %+v", empty)
	}
}

func TestAct(t *testing.T) {
	m := &Model{Resp: gate.Response{Offered: []gate.Mode{gate.ModeAufAnfrage, gate.ModeStaendig}, HistoryTotal: 25}, Page: PageMain}
	cmd := func(id, value string) gate.Request {
		t.Helper()
		in, err := Act(m, id, value)
		if err != nil || in.Request == nil || in.Removal {
			t.Fatalf("%s: %+v %v", id, in, err)
		}
		return *in.Request
	}
	if r := cmd(ActHereinlassen, ""); r.Cmd != gate.CmdOpen {
		t.Errorf("hereinlassen sent %s", r.Cmd)
	}
	if r := cmd(ActSperren, ""); r.Cmd != gate.CmdLock || r.Args["reason"] != "" {
		t.Errorf("sperren sent %+v", r)
	}
	if r := cmd(ActModus, "staendig"); r.Cmd != gate.CmdMode || r.Args["mode"] != "staendig" {
		t.Errorf("modus sent %+v", r)
	}
	if r := cmd(ActReparieren, ""); r.Cmd != gate.CmdRepair {
		t.Errorf("reparieren sent %s", r.Cmd)
	}
	for _, bad := range []string{"nicht", "irgendwas", ""} {
		if _, err := Act(m, ActModus, bad); err == nil {
			t.Errorf("mode %q accepted", bad)
		}
	}
	if r := cmd(ActVerlauf, ""); r.Cmd != gate.CmdHistory || r.Args["offset"] != "0" || m.Page != PageVerlauf {
		t.Errorf("verlauf sent %+v, page %s", r, m.Page)
	}
	for _, want := range []string{"10", "20", "20"} { // the last page stays the last
		if r := cmd(ActAelter, ""); r.Args["offset"] != want {
			t.Errorf("aelter: offset %s, want %s", r.Args["offset"], want)
		}
	}
	for _, want := range []string{"10", "0", "0"} {
		if r := cmd(ActNeuer, ""); r.Args["offset"] != want {
			t.Errorf("neuer: offset %s, want %s", r.Args["offset"], want)
		}
	}
	if r := cmd(ActZurueck, ""); r.Cmd != gate.CmdStatus || m.Page != PageMain {
		t.Errorf("zurueck sent %+v, page %s", r, m.Page)
	}
	if in, err := Act(m, ActEntfernen, ""); err != nil || in.Request != nil || in.Removal || !m.Confirm {
		t.Errorf("entfernen: %+v %v, confirm %t", in, err, m.Confirm)
	}
	if in, _ := Act(m, ActEntfernenNein, ""); in.Removal || m.Confirm {
		t.Errorf("entfernen_nein: %+v confirm %t", in, m.Confirm)
	}
	m.Confirm = true
	if in, _ := Act(m, ActEntfernenJa, ""); !in.Removal || in.Request != nil || m.Confirm {
		t.Errorf("entfernen_ja: %+v confirm %t", in, m.Confirm)
	}
	if _, err := Act(m, "fertig", ""); err == nil {
		t.Error("an unknown action was accepted: the window never sends fertig")
	}
}

// "Fernwartung entfernen" asks first; a refused request shows its text.
func TestBuildDialogAndError(t *testing.T) {
	vm := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu}, Confirm: true, LastErr: gate.ErrKeyModeNotOffered})
	if vm.Dialog == nil || len(vm.Dialog.Actions) != 2 || vm.Dialog.Actions[0].ID != ActEntfernenJa {
		t.Fatalf("dialog %+v", vm.Dialog)
	}
	if vm.Blocks[0].Kind != gui.BlockNote || vm.Blocks[0].Tone != gui.ToneFail {
		t.Fatalf("no error note first: %+v", vm.Blocks[0])
	}
}

// Without an answer from the gate (no state) the main page claims no state
// and offers nothing: busy while it is asked, else only the note. Her form
// of address is not known yet: Sie.
func TestBuildWithoutAnAnswer(t *testing.T) {
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := Build(c, Model{Now: now, Loc: utc})
	if err != nil {
		t.Fatal(err)
	}
	if !waiting.Busy || len(waiting.Blocks) != 0 || len(waiting.Actions) != 0 || waiting.Page != PageMain || waiting.Title != "Jules Fernwartung" {
		t.Errorf("waiting: %+v; want busy, the title, nothing else", waiting)
	}
	failed, err := Build(c, Model{LastErr: gate.ErrKeyInternal, Now: now, Loc: utc})
	if err != nil {
		t.Fatal(err)
	}
	if failed.Busy || len(failed.Blocks) != 1 ||
		text(failed.Blocks[0].Spans) != "Etwas hat nicht geklappt. Bitte rufen Sie Jules an." {
		t.Errorf("failed: %+v; want the note in Sie alone", failed)
	}
	// The only thing to click is asking again.
	if len(failed.Actions) != 1 || failed.Actions[0].ID != ActNochmals || !failed.Actions[0].Primary || failed.Actions[0].Label != "Nochmals versuchen" {
		t.Errorf("failed: actions %+v, want only Nochmals versuchen", failed.Actions)
	}
}

// Every state builds in both forms of address.
func TestBuildBothAddresses(t *testing.T) {
	for _, a := range []string{"du", "sie", ""} {
		for _, s := range []gate.State{gate.Zu, gate.Offen, gate.Verbunden} {
			r := gate.Response{OK: true, State: s, Address: a, Offered: []gate.Mode{gate.ModeAufAnfrage, gate.ModeStaendig},
				Drift: []gate.Drift{{Field: "record"}}}
			if s == gate.Verbunden {
				r.Banner = &gate.Banner{Since: now}
			}
			build(t, Model{Resp: r, Confirm: true})
			build(t, Model{Resp: r, Page: PageVerlauf})
		}
	}
}

// Every key the window shows is in the embedded catalog (Keys; the drift
// fields and end reasons have their own tests above).
func TestKeysInCatalog(t *testing.T) {
	c := draft(t)
	ks := Keys()
	// Control: the list holds the keys made from modes and commands too.
	has := map[i18n.Key]bool{}
	for _, k := range ks {
		has[k] = true
	}
	for _, k := range []i18n.Key{keyTitel, keyFremdeRegel, keyNochmals, modeKey(gate.ModeStaendig), befehlKey(gate.CmdRemove)} {
		if !has[k] {
			t.Errorf("Keys lacks %s", k)
		}
	}
	for _, k := range ks {
		if !c.Has(k) {
			t.Errorf("catalog lacks %s", k)
		}
	}
}

// What the gate sends that this window does not know (a newer gate's drift
// field, an administrator's command, an error key) reads as the general text;
// the page still draws.
func TestBuildFallbacks(t *testing.T) {
	m := Model{Resp: gate.Response{OK: true, State: gate.Zu, Address: "du", Drift: []gate.Drift{{Field: "neu_erfunden"}}},
		LastErr: "fernwartung.fehler.neu_erfunden"}
	vm := build(t, m)
	var label string
	for _, b := range vm.Blocks {
		if b.Kind == gui.BlockList && len(b.Rows) == 1 {
			label = b.Rows[0].Label
		}
	}
	if label != "Ein weiterer Teil der Fernwartung" || text(vm.Blocks[0].Spans) != "Etwas hat nicht geklappt. Ruf Jules an." {
		t.Errorf("unknown field %q, unknown error %q", label, text(vm.Blocks[0].Spans))
	}
	v := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu, HistoryTotal: 1,
		AdminActions: []gate.AdminAction{{At: now, Cmd: "neu-erfunden"}}}, Page: PageVerlauf})
	var cmd string
	for _, b := range v.Blocks {
		if b.Kind == gui.BlockList && len(b.Rows) == 1 && b.Rows[0].Label == "14:00" {
			cmd = text(b.Rows[0].Value)
		}
	}
	if cmd != "etwas anderes getan" {
		t.Errorf("unknown command reads %q", cmd)
	}
}

// A visit without its login line in the log says so, with its end reason or
// alone; the separator is the catalog's.
func TestBuildVerlaufNoAccept(t *testing.T) {
	from := now.Add(-time.Hour)
	vm := build(t, Model{Page: PageVerlauf, Resp: gate.Response{OK: true, State: gate.Zu, HistoryTotal: 2, History: []gate.Visit{
		{From: from, To: from.Add(time.Minute), EndReason: gate.ReasonFertig, Conns: []gate.Conn{{NoAccept: true}}},
		{From: from, To: from.Add(time.Minute), Conns: []gate.Conn{{NoAccept: true}}},
	}}})
	var got []string
	for _, b := range vm.Blocks {
		if b.Kind == gui.BlockList {
			for _, r := range b.Rows {
				got = append(got, text(r.Value))
			}
		}
	}
	want := []string{"Jules hat die Arbeit beendet · Anmeldung nicht im Protokoll", "Anmeldung nicht im Protokoll"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("values %q, want %q", got, want)
	}
}

// While a request is in flight the page says so and no button takes a click,
// the confirmation's included.
func TestBuildBusy(t *testing.T) {
	vm := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu}, Confirm: true, Busy: true})
	if !vm.Busy || vm.Dialog == nil {
		t.Fatalf("busy %t dialog %v", vm.Busy, vm.Dialog)
	}
	for _, a := range append(append([]gui.Action{}, vm.Actions...), vm.Dialog.Actions...) {
		if !a.Disabled {
			t.Errorf("%s takes a click while a request is in flight", a.ID)
		}
	}
	idle := build(t, Model{Resp: gate.Response{OK: true, State: gate.Zu}})
	for _, a := range idle.Actions {
		if a.Disabled {
			t.Errorf("%s disabled with nothing in flight", a.ID)
		}
	}
}
