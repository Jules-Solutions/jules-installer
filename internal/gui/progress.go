package gui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// jsPrefix starts every machine-readable engine line (contracts.md section 1).
const jsPrefix = "##JS "

// EngineVersion is the ##JS line format this window reads.
const EngineVersion = 1

// Engine line kinds.
const (
	KindChange = "change"
	KindCheck  = "check"
	KindPlan   = "plan"
	KindNote   = "note"
	KindMiss   = "miss"
)

var knownKinds = map[string]bool{KindChange: true, KindCheck: true, KindPlan: true, KindNote: true, KindMiss: true}

// idRequired: change, check and plan lines name their row; note and miss
// lines may come without an id and are then status-only rows (contracts
// section 1, gate review of #7, finding 7).
var idRequired = map[string]bool{KindChange: true, KindCheck: true, KindPlan: true}

// EngineEvent is one ##JS line.
type EngineEvent struct {
	V       int               `json:"v"`
	Step    string            `json:"step"`
	Kind    string            `json:"kind"`
	ID      string            `json:"id"`
	TextKey string            `json:"text_key"`
	Args    map[string]string `json:"-"`
	Undo    string            `json:"undo,omitempty"`
}

// ParseLine reads one line of engine output. ok is false for a line that is
// not a ##JS line (the labelled OK, HINWEIS, FEHLT, INFO and PLAN lines and
// anything else go to the log). A ##JS line that is malformed, of another
// format version, of an unknown kind, without a step, or a change, check or
// plan line without an id is an error.
func ParseLine(line string) (ev EngineEvent, ok bool, err error) {
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, jsPrefix) {
		return EngineEvent{}, false, nil
	}
	body := strings.TrimPrefix(line, jsPrefix)
	var raw struct {
		EngineEvent
		Args map[string]any `json:"args"`
	}
	dec := json.NewDecoder(strings.NewReader(body))
	if err := dec.Decode(&raw); err != nil {
		return EngineEvent{}, true, fmt.Errorf("engine line: %w", err)
	}
	ev = raw.EngineEvent
	if ev.V != EngineVersion {
		return EngineEvent{}, true, fmt.Errorf("engine line: format v%d, this window reads v%d", ev.V, EngineVersion)
	}
	if !knownKinds[ev.Kind] {
		return EngineEvent{}, true, fmt.Errorf("engine line: unknown kind %q", ev.Kind)
	}
	if ev.Step == "" {
		return EngineEvent{}, true, fmt.Errorf("engine line: step is required")
	}
	if ev.ID == "" && idRequired[ev.Kind] {
		return EngineEvent{}, true, fmt.Errorf("engine line: id is required on %s lines", ev.Kind)
	}
	if len(raw.Args) > 0 {
		ev.Args = make(map[string]string, len(raw.Args))
		for k, v := range raw.Args {
			ev.Args[k] = fmt.Sprint(v)
		}
	}
	return ev, true, nil
}

// Progress is a page's list of engine rows, one per step and id, in the order
// they first appeared.
type Progress struct {
	rows  []EngineEvent
	index map[string]int
}

// Apply records an engine event: a later line for the same step and id
// replaces the earlier one (plan, then change). A line without an id is a
// status-only row of its own.
func (p *Progress) Apply(ev EngineEvent) {
	if ev.ID == "" {
		p.rows = append(p.rows, ev)
		return
	}
	if p.index == nil {
		p.index = map[string]int{}
	}
	key := ev.Step + "/" + ev.ID
	if i, ok := p.index[key]; ok {
		p.rows[i] = ev
		return
	}
	p.index[key] = len(p.rows)
	p.rows = append(p.rows, ev)
}

// Len is the number of rows.
func (p *Progress) Len() int { return len(p.rows) }

// IDs lists the ids of the rows with the given kind, sorted.
func (p *Progress) IDs(kind string) []string {
	var out []string
	for _, r := range p.rows {
		if r.Kind == kind {
			out = append(out, r.ID)
		}
	}
	sort.Strings(out)
	return out
}

// toneOf maps an engine row to a tone.
func toneOf(ev EngineEvent) Tone {
	switch ev.Kind {
	case KindChange:
		return ToneOK
	case KindCheck:
		return ToneOK
	case KindPlan:
		return TonePlan
	case KindMiss:
		return ToneFail
	default:
		return ToneNote
	}
}

// Rows resolves the rows through the catalog in v's form of address. A line
// whose text_key is missing or unknown still shows (contracts section 1):
// args.label, else the row's catalog label, else its id; args.text, else the
// status of its kind. An unknown key is reported in unknown (it goes to the
// log; the contract test catches it before a release).
func (p *Progress) Rows(v i18n.View) (rows []Row, unknown []string) {
	for _, ev := range p.rows {
		line, err := v.EngineText(ev.ID, i18n.Key(ev.TextKey), ev.Args)
		if err != nil || ev.TextKey == "" {
			if ev.TextKey != "" {
				unknown = append(unknown, ev.TextKey)
			}
			rows = append(rows, fallbackRow(v, ev))
			continue
		}
		row := Row{Label: line.Label, Tone: toneOf(ev)}
		if line.Status != "" {
			row.Value = []Span{{Text: line.Status}}
		}
		rows = append(rows, row)
	}
	return rows, unknown
}

// fallbackRow is the row of a line the catalog cannot show by its key.
func fallbackRow(v i18n.View, ev EngineEvent) Row {
	label := ev.Args["label"]
	if label == "" {
		if l, ok := v.RowLabel(ev.ID); ok {
			label = l
		} else {
			label = ev.ID
		}
	}
	status := ev.Args["text"]
	if status == "" {
		status, _ = v.T(fallbackStatus(ev.Kind), nil)
	}
	if label == "" { // a status-only row: the status is the line
		label, status = status, ""
	}
	row := Row{Label: label, Tone: toneOf(ev)}
	if status != "" {
		row.Value = []Span{{Text: status}}
	}
	return row
}

func fallbackStatus(kind string) i18n.Key {
	switch kind {
	case KindChange, KindCheck:
		return "fortschritt.installiert"
	case KindPlan:
		return "fortschritt.plan"
	case KindMiss:
		return "fortschritt.fehlt"
	default:
		return "fortschritt.wartet"
	}
}
