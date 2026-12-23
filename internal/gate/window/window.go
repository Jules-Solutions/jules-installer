// Package window is her Start-menu window «Jules Fernwartung» (t31;
// platform repo docs/units/guided-installer/support-gate.md, Parts): "Jules
// hereinlassen" or "Sperren" by state, the mode, "Verlauf" and "Fernwartung
// entfernen", and the tamper check's finding with "Reparieren".
//
// Build draws a gui.ViewModel from the gate's last answer, and Act turns her
// click into what to send. Session is the gui.Model between them and the
// gate, and Main opens it in a gui.Host ("jules-installer gate window").
// The elevated removal is t32's.
package window

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gate/helper"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// The window's pages.
const (
	PageMain    gui.PageID = "fernwartung"
	PageVerlauf gui.PageID = "fernwartung-verlauf"
)

// Action ids the frontend sends back.
const (
	ActHereinlassen  = "hereinlassen"
	ActSperren       = "sperren"
	ActModus         = "modus" // value: the mode
	ActReparieren    = "reparieren"
	ActVerlauf       = "verlauf"
	ActAelter        = "aelter"
	ActNeuer         = "neuer"
	ActZurueck       = "zurueck"
	ActEntfernen     = "entfernen"
	ActEntfernenJa   = "entfernen_ja"
	ActEntfernenNein = "entfernen_nein"
	ActNochmals      = "nochmals" // ask the gate again, after it did not answer
)

// The catalog keys of the window (gate.fenster.*, gate.verlauf.*,
// gate.feld.*, gate.ende.*, gate.befehl.*).
const (
	keyTitel          i18n.Key = "gate.fenster.titel"
	keyZu             i18n.Key = "gate.fenster.zu"
	keyWirdGeoeffnet  i18n.Key = "gate.fenster.wird_geoeffnet"
	keyOffen          i18n.Key = "gate.fenster.offen"
	keyOffenStaendig  i18n.Key = "gate.fenster.offen_staendig"
	keyVerbunden      i18n.Key = "gate.fenster.verbunden" // {zeit}
	keyHereinlassen   i18n.Key = "gate.fenster.hereinlassen"
	keySperren        i18n.Key = "gate.fenster.sperren"
	keyModus          i18n.Key = "gate.fenster.modus"
	keyModusPrefix             = "gate.fenster.modus_" // + mode with - as _
	keyVerlauf        i18n.Key = "gate.fenster.verlauf"
	keyEntfernen      i18n.Key = "gate.fenster.entfernen"
	keyEntfernenFrage i18n.Key = "gate.fenster.entfernen_frage"
	keyEntfernenJa    i18n.Key = "gate.fenster.entfernen_ja"
	keyEntfernt       i18n.Key = "gate.fenster.entfernt"
	keyEntferntBleibt i18n.Key = "gate.fenster.entfernt_bleibt"
	keyEntferntBoot   i18n.Key = "gate.fenster.entfernt_neustart"
	keyNichtEntfernt  i18n.Key = "gate.fenster.nicht_entfernt"
	keyAbbrechen      i18n.Key = "common.abbrechen"
	keyZurueck        i18n.Key = "common.zurueck"
	keyAchtung        i18n.Key = "gate.fenster.achtung"
	keyReparieren     i18n.Key = "gate.fenster.reparieren"
	keyFremdeRegel    i18n.Key = "gate.fenster.fremde_regel"
	keyFeldPrefix              = "gate.feld."
	keyFeldUnbekannt  i18n.Key = "gate.feld.unbekannt"
	keyVerlaufLeer    i18n.Key = "gate.verlauf.leer"
	keyAelter         i18n.Key = "gate.verlauf.aelter"
	keyNeuer          i18n.Key = "gate.verlauf.neuer"
	keyAdmins         i18n.Key = "gate.verlauf.admins"
	keyOhneAnmeldung  i18n.Key = "gate.verlauf.ohne_anmeldung"
	keyEndeOhneAnm    i18n.Key = "gate.verlauf.ende_ohne_anmeldung" // {ende}
	keyEndePrefix              = "gate.ende."
	keyEndeUnbekannt  i18n.Key = "gate.ende.unbekannt"
	keyBefehlPrefix            = "gate.befehl."
	keyBefehlUnbek    i18n.Key = "gate.befehl.unbekannt"
	keyNochmals       i18n.Key = "common.nochmals"
	keyIntern         i18n.Key = gate.ErrKeyInternal
)

// Model is the window's state: the gate's last answer and where she is.
type Model struct {
	Resp    gate.Response
	Page    gui.PageID
	Offset  int    // the Verlauf page's offset, newest first
	Confirm bool   // "Fernwartung entfernen?" is open
	LastErr string // the error key of her last request, shown once
	// Removed: the removal is done. The gate is gone, so the page says so,
	// names what stays on the PC and offers nothing to click; AtBoot adds
	// that a rest goes at the next boot.
	Removed bool
	AtBoot  bool
	// Declined: she cancelled the administrator prompt of the removal, so
	// nothing was removed. Shown once, and not as a failure.
	Declined bool
	// Busy: a request to the gate is in flight. The page shows it, and its
	// buttons take no click until the answer is drawn.
	Busy bool
	Now  time.Time
	Loc  *time.Location
}

// Intent is what her click asks for: a request to the gate, the elevated
// removal (t32), or only a redraw (neither).
type Intent struct {
	Request *gate.Request
	Removal bool
	// Navigates: the click moves her to another page, and the move holds
	// even when the request fails («Zurück» never strands her on Verlauf).
	Navigates bool
}

// Act applies her click to the model and says what to send. The host sends
// the request, then sets Resp (or LastErr) from the answer and redraws.
func Act(m *Model, id, value string) (Intent, error) {
	req := func(cmd gate.Command, args map[string]string) (Intent, error) {
		return Intent{Request: &gate.Request{Cmd: cmd, Args: args}}, nil
	}
	m.LastErr, m.Declined = "", false
	switch id {
	case ActHereinlassen:
		return req(gate.CmdOpen, nil)
	case ActSperren:
		return req(gate.CmdLock, nil)
	case ActModus:
		mode := gate.Mode(value)
		if mode == gate.ModeNicht || !offered(m.Resp.Offered, mode) {
			return Intent{}, fmt.Errorf("mode %q is not offered", value)
		}
		return req(gate.CmdMode, map[string]string{"mode": value})
	case ActReparieren:
		return req(gate.CmdRepair, nil)
	case ActVerlauf:
		m.Page, m.Offset = PageVerlauf, 0
		return history(m)
	case ActAelter:
		if m.Offset+gate.HistoryPage < m.Resp.HistoryTotal {
			m.Offset += gate.HistoryPage
		}
		return history(m)
	case ActNeuer:
		m.Offset = max(0, m.Offset-gate.HistoryPage)
		return history(m)
	case ActZurueck:
		m.Page, m.Offset = PageMain, 0
		return Intent{Request: &gate.Request{Cmd: gate.CmdStatus}, Navigates: true}, nil
	case ActNochmals:
		return req(gate.CmdStatus, nil)
	case ActEntfernen:
		m.Confirm = true
		return Intent{}, nil
	case ActEntfernenNein:
		m.Confirm = false
		return Intent{}, nil
	case ActEntfernenJa:
		m.Confirm = false
		return Intent{Removal: true}, nil
	}
	return Intent{}, fmt.Errorf("unknown action %q", id)
}

func history(m *Model) (Intent, error) {
	return Intent{Request: &gate.Request{Cmd: gate.CmdHistory, Args: map[string]string{
		"offset": strconv.Itoa(m.Offset), "limit": strconv.Itoa(gate.HistoryPage),
	}}}, nil
}

func offered(modes []gate.Mode, m gate.Mode) bool {
	for _, o := range modes {
		if o == m {
			return true
		}
	}
	return false
}

// tr resolves keys and keeps the first error: a page with an error is not
// shown. A key made from what the gate sends falls back through or; a fixed
// key the catalog lacks is a build error, which TestKeysInCatalog catches.
type tr struct {
	v   i18n.View
	err error
}

func (t *tr) s(k i18n.Key, vars map[string]string) string {
	out, err := t.v.T(k, vars)
	if err != nil && t.err == nil {
		t.err = err
	}
	return out
}

func (t *tr) k(k i18n.Key) string { return t.s(k, nil) }

// or is k when the catalog has it, else fallback: a key made from what the
// gate sends (a field, a command, an error, an end reason) that this catalog
// does not know reads as the general text instead of failing the page.
func (t *tr) or(k, fallback i18n.Key) i18n.Key {
	if t.v.Catalog().Has(k) {
		return k
	}
	return fallback
}

// Build draws the model in her form of address. The gate's answer carries
// it; with no answer, or an unknown one, it is Sie (helper.Address, the one
// rule for her helper and her window).
func Build(c *i18n.Catalog, m Model) (gui.ViewModel, error) {
	t := &tr{v: c.For(helper.Address(m.Resp.Address))}
	vm := gui.ViewModel{Lang: "de-CH", WindowTitle: t.k(keyTitel), Page: m.Page, Rail: []gui.Rail{}}
	if m.LastErr != "" {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockNote, Tone: gui.ToneFail, Spans: gui.Rich(t.k(t.or(i18n.Key(m.LastErr), keyIntern)))})
	}
	if m.Declined {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockNote, Tone: gui.ToneNote, Spans: gui.Rich(t.k(keyNichtEntfernt))})
	}
	switch {
	case m.Removed:
		vm.Page = PageMain
		vm.Title = t.k(keyTitel)
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockLead, Spans: gui.Rich(t.k(keyEntfernt))})
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockText, Spans: gui.Rich(t.k(keyEntferntBleibt))})
		if m.AtBoot {
			vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockText, Spans: gui.Rich(t.k(keyEntferntBoot))})
		}
	case m.Page == PageVerlauf:
		buildVerlauf(t, m, &vm)
	case m.Resp.State == "":
		// The gate always reports a state; without one it has not answered
		// yet (busy) or could not be asked (the note). No state is claimed
		// and nothing is offered to click.
		vm.Page = PageMain
		vm.Title = t.k(keyTitel)
		vm.Busy = m.LastErr == ""
		if m.LastErr != "" {
			vm.Actions = append(vm.Actions, gui.Action{ID: ActNochmals, Label: t.k(keyNochmals), Primary: true})
		}
	default:
		vm.Page = PageMain
		buildMain(t, m, &vm)
	}
	if m.Busy {
		vm.Busy = true
		disable(vm.Actions)
		if vm.Dialog != nil {
			disable(vm.Dialog.Actions)
		}
	}
	if t.err != nil {
		return gui.ViewModel{}, t.err
	}
	return vm, nil
}

func disable(as []gui.Action) {
	for i := range as {
		as[i].Disabled = true
	}
}

func buildMain(t *tr, m Model, vm *gui.ViewModel) {
	r := m.Resp
	vm.Title = t.k(keyTitel)
	var lead string
	switch {
	case r.Banner != nil:
		lead = t.s(keyVerbunden, map[string]string{"zeit": helper.Clock(r.Banner.Since, m.Now, m.Loc)})
	case r.State == gate.Offen && r.Mode == gate.ModeStaendig:
		lead = t.k(keyOffenStaendig)
	case r.State == gate.Offen || r.State == gate.Verbunden:
		lead = t.k(keyOffen)
	case r.Granted:
		lead = t.k(keyWirdGeoeffnet) // a grant, the watch not healthy yet
	default:
		lead = t.k(keyZu)
	}
	vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockLead, Spans: gui.Rich(lead)})

	repair, foreign := splitDrift(r.Drift)
	if len(repair) > 0 {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockNote, Tone: gui.ToneStop, Spans: gui.Rich(t.k(keyAchtung))})
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockList, Rows: driftRows(t, repair)})
	}
	if len(foreign) > 0 {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockNote, Tone: gui.ToneStop, Spans: gui.Rich(t.k(keyFremdeRegel))})
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockList, Rows: driftRows(t, foreign)})
	}

	var modes []gate.Mode
	for _, o := range r.Offered {
		if o != gate.ModeNicht {
			modes = append(modes, o)
		}
	}
	if len(modes) > 1 {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockGroup, Spans: []gui.Span{{Text: t.k(keyModus)}}})
		choice := gui.Block{Kind: gui.BlockChoice, Name: ActModus}
		for _, o := range modes {
			choice.Options = append(choice.Options, gui.Option{ID: string(o), Label: t.k(modeKey(o)), Selected: o == r.Mode})
		}
		vm.Blocks = append(vm.Blocks, choice)
	}

	if r.Granted || r.Banner != nil {
		vm.Actions = append(vm.Actions, gui.Action{ID: ActSperren, Label: t.k(keySperren), Primary: true})
	} else {
		vm.Actions = append(vm.Actions, gui.Action{ID: ActHereinlassen, Label: t.k(keyHereinlassen), Primary: true})
	}
	if len(repair) > 0 {
		vm.Actions = append(vm.Actions, gui.Action{ID: ActReparieren, Label: t.k(keyReparieren)})
	}
	vm.Actions = append(vm.Actions,
		gui.Action{ID: ActVerlauf, Label: t.k(keyVerlauf)},
		gui.Action{ID: ActEntfernen, Label: t.k(keyEntfernen), Quiet: true},
	)
	if m.Confirm {
		vm.Dialog = &gui.Dialog{
			Spans: gui.Rich(t.k(keyEntfernenFrage)),
			Actions: []gui.Action{
				{ID: ActEntfernenJa, Label: t.k(keyEntfernenJa), Primary: true},
				{ID: ActEntfernenNein, Label: t.k(keyAbbrechen)},
			},
		}
	}
}

// fieldForeignRules is the tamper check's field for the other enabled
// inbound allow rules for TCP 22 (gate.Fingerprint.OtherPort22Rules). Those
// rules are not the gate's: Reparieren never changes them, and the item stays
// shown until setup's re-run (t34) or Jules, in a session, clears its cause
// (contracts.md section 6). So it is shown apart, under a text that promises
// no repair.
const fieldForeignRules = "other_port22_rules"

// splitDrift separates what Reparieren restores from what it never changes.
func splitDrift(all []gate.Drift) (repair, foreign []gate.Drift) {
	for _, d := range all {
		if d.Field == fieldForeignRules {
			foreign = append(foreign, d)
		} else {
			repair = append(repair, d)
		}
	}
	return repair, foreign
}

func driftRows(t *tr, ds []gate.Drift) []gui.Row {
	rows := make([]gui.Row, 0, len(ds))
	for _, d := range ds {
		rows = append(rows, gui.Row{Label: t.k(t.or(i18n.Key(keyFeldPrefix+d.Field), keyFeldUnbekannt)), Tone: gui.ToneStop})
	}
	return rows
}

func modeKey(m gate.Mode) i18n.Key {
	return i18n.Key(keyModusPrefix + strings.ReplaceAll(string(m), "-", "_"))
}

func buildVerlauf(t *tr, m Model, vm *gui.ViewModel) {
	r := m.Resp
	vm.Title = t.k(keyVerlauf)
	if r.HistoryTotal == 0 {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockText, Spans: gui.Rich(t.k(keyVerlaufLeer))})
	}
	var rows []gui.Row
	for _, v := range r.History {
		label := t.s(helper.KeyNoticeLineActive, map[string]string{"von": helper.Clock(v.From, m.Now, m.Loc)})
		if !v.To.IsZero() {
			label = t.s(helper.KeyNoticeLine, map[string]string{
				"von": helper.Clock(v.From, m.Now, m.Loc), "bis": helper.Clock(v.To, m.Now, m.Loc),
			})
		}
		row := gui.Row{Label: label, Tone: gui.ToneOK}
		end := ""
		if v.EndReason != "" {
			end = t.k(endKey(t, v.EndReason))
			if safety(v.EndReason) {
				row.Tone = gui.ToneNote
			}
		}
		noAccept := false
		for _, c := range v.Conns {
			noAccept = noAccept || c.NoAccept
		}
		switch {
		case noAccept && end != "":
			row.Value, row.Tone = gui.Rich(t.s(keyEndeOhneAnm, map[string]string{"ende": end})), gui.ToneNote
		case noAccept:
			row.Value, row.Tone = gui.Rich(t.k(keyOhneAnmeldung)), gui.ToneNote
		case end != "":
			row.Value = gui.Rich(end)
		}
		rows = append(rows, row)
	}
	if len(rows) > 0 {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockList, Rows: rows})
	}
	if len(r.AdminActions) > 0 {
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockGroup, Spans: []gui.Span{{Text: t.k(keyAdmins)}}})
		var admin []gui.Row
		for _, a := range r.AdminActions {
			admin = append(admin, gui.Row{
				Label: helper.Clock(a.At, m.Now, m.Loc),
				Value: gui.Rich(t.k(t.or(befehlKey(a.Cmd), keyBefehlUnbek))),
			})
		}
		vm.Blocks = append(vm.Blocks, gui.Block{Kind: gui.BlockList, Rows: admin})
	}
	vm.Actions = append(vm.Actions, gui.Action{ID: ActZurueck, Label: t.k(keyZurueck)})
	if m.Offset+len(r.History) < r.HistoryTotal {
		vm.Actions = append(vm.Actions, gui.Action{ID: ActAelter, Label: t.k(keyAelter)})
	}
	if m.Offset > 0 {
		vm.Actions = append(vm.Actions, gui.Action{ID: ActNeuer, Label: t.k(keyNeuer)})
	}
}

// endKey is the text of a visit's end reason; an unknown reason reads
// "beendet" rather than failing the page.
func endKey(t *tr, reason string) i18n.Key {
	return t.or(i18n.Key(keyEndePrefix+strings.ReplaceAll(reason, "-", "_")), keyEndeUnbekannt)
}

// befehlKey is the text of another administrator's command.
func befehlKey(c gate.Command) i18n.Key { return i18n.Key(keyBefehlPrefix + string(c)) }

// Keys is every fixed key the window shows, the texts for every mode it can
// offer and every command another administrator can send, and the general
// texts its fallbacks use. A test checks each against the catalog; the keys
// made from a drift field or an end reason are checked by theirs.
func Keys() []i18n.Key {
	ks := []i18n.Key{
		keyTitel, keyZu, keyWirdGeoeffnet, keyOffen, keyOffenStaendig, keyVerbunden,
		keyHereinlassen, keySperren, keyModus, keyVerlauf, keyEntfernen, keyEntfernenFrage,
		keyEntfernenJa, keyEntfernt, keyEntferntBoot, keyNichtEntfernt, keyAbbrechen, keyZurueck, keyAchtung, keyReparieren, keyFremdeRegel,
		keyFeldUnbekannt, keyVerlaufLeer, keyAelter, keyNeuer, keyAdmins, keyOhneAnmeldung,
		keyEndeOhneAnm, keyEndeUnbekannt, keyBefehlUnbek, keyNochmals, keyIntern,
		helper.KeyNoticeLine, helper.KeyNoticeLineActive,
	}
	for _, m := range []gate.Mode{gate.ModeAufAnfrage, gate.ModeStaendig} {
		ks = append(ks, modeKey(m))
	}
	for _, c := range gate.WindowCommands {
		ks = append(ks, befehlKey(c))
	}
	return ks
}

// safety reports the reasons where the gate closed by itself for safety.
func safety(reason string) bool {
	switch reason {
	case gate.ReasonWatchDeaf, gate.ReasonHelperUnreachable, gate.ReasonFault, gate.ReasonUnerwartet:
		return true
	}
	return false
}
