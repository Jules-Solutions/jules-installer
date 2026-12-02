package gui

import (
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func TestParseLine(t *testing.T) {
	ev, ok, err := ParseLine(`##JS {"v":1,"step":"20","kind":"change","id":"git","text_key":"engine.20.installiert","args":{"version":"2.47.1","n":3},"undo":"winget uninstall Git.Git","label":"OK","text":"git installiert (Git.Git)"}` + "\r\n")
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if ev.Step != "20" || ev.Kind != KindChange || ev.ID != "git" || ev.TextKey != "engine.20.installiert" ||
		ev.Args["version"] != "2.47.1" || ev.Args["n"] != "3" || ev.Undo != "winget uninstall Git.Git" {
		t.Errorf("parsed %+v", ev)
	}
	// The labelled lines stay for the log.
	for _, plain := range []string{"OK    Git 2.47.1", "PLAN  winget install Git.Git", "", "## JS not a line"} {
		if _, ok, err := ParseLine(plain); ok || err != nil {
			t.Errorf("%q: ok %v err %v, want a plain line", plain, ok, err)
		}
	}
	// Malformed ##JS lines are errors, never rows.
	for line, want := range map[string]string{
		`##JS {"v":2,"step":"20","kind":"change","id":"git","text_key":"x"}`: "format v2",
		`##JS {"v":1,"step":"20","kind":"jump","id":"git","text_key":"x"}`:   "unknown kind",
		`##JS {"v":1,"step":"20","kind":"change","text_key":"x"}`:            "id is required on change",
		`##JS {"v":1,"step":"20","kind":"plan","text_key":"x"}`:              "id is required on plan",
		`##JS {"v":1,"kind":"note","id":"git","text_key":"x"}`:               "step is required",
		`##JS {"v":1,"step":"20","kind":"change","id":"git","text_key":"x"`:  "engine line",
		`##JS not json`: "engine line",
	} {
		_, ok, err := ParseLine(line)
		if !ok || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: ok %v err %v, want error containing %q", line, ok, err, want)
		}
	}
}

func TestProgressRows(t *testing.T) {
	cat := catalog(t)
	p := &Progress{}
	for _, l := range []string{
		`##JS {"v":1,"step":"20","kind":"plan","id":"git","text_key":"engine.20.installieren"}`,
		`##JS {"v":1,"step":"20","kind":"plan","id":"uv","text_key":"engine.20.installieren"}`,
		`##JS {"v":1,"step":"20","kind":"change","id":"git","text_key":"engine.20.installiert"}`,
		`##JS {"v":1,"step":"20","kind":"miss","id":"neu","text_key":"engine.20.kaputt"}`,
	} {
		ev, _, err := ParseLine(l)
		if err != nil {
			t.Fatal(err)
		}
		p.Apply(ev)
	}
	if p.Len() != 3 {
		t.Fatalf("rows = %d, want 3 (git replaced in place)", p.Len())
	}
	rows, unknown := p.Rows(cat.For(i18n.Du))
	if rows[0].Label != "Git für Windows" || rows[0].Tone != ToneOK || rows[0].Value[0].Text != "fertig" {
		t.Errorf("row 0 = %+v", rows[0])
	}
	if rows[1].Label != "uv (Python)" || rows[1].Tone != TonePlan {
		t.Errorf("row 1 = %+v", rows[1])
	}
	// An id the catalog does not know shows the id, never an English text, and is reported.
	if rows[2].Label != "neu" || rows[2].Tone != ToneFail || len(unknown) != 1 || unknown[0] != "engine.20.kaputt" {
		t.Errorf("row 2 = %+v, unknown %v", rows[2], unknown)
	}
}

// Contracts section 1 (gate review of #7, finding 7): note and miss lines may
// come without an id; each is a status-only row of its own and is never
// dropped. A line whose key the catalog lacks shows args.label and args.text.
func TestProgressRowsWithoutID(t *testing.T) {
	cat := catalog(t)
	p := &Progress{}
	for _, l := range []string{
		`##JS {"v":1,"step":"20","kind":"note","text_key":"engine.20.winget_fehlt"}`,
		`##JS {"v":1,"step":"00","kind":"miss","args":{"text":"Kein Netz"}}`,
		`##JS {"v":1,"step":"00","kind":"note","args":{"label":"Defender","text":"aktiv"}}`,
		`##JS {"v":1,"step":"00","kind":"check","id":"netz-github-api","text_key":"engine.00.gibt_es_nicht","args":{"text":"erreichbar"}}`,
		`##JS {"v":1,"step":"45","kind":"check","id":"jules-local-mcp","text_key":"engine.00.gibt_es_auch_nicht"}`,
	} {
		ev, ok, err := ParseLine(l)
		if !ok || err != nil {
			t.Fatalf("%s: ok %v err %v", l, ok, err)
		}
		p.Apply(ev)
	}
	if p.Len() != 5 {
		t.Fatalf("rows = %d, want 5 (lines without an id are never merged or dropped)", p.Len())
	}
	rows, unknown := p.Rows(cat.For(i18n.Du))
	if rows[0].Label == "" || len(rows[0].Value) != 0 || strings.Contains(rows[0].Label, "winget_fehlt") {
		t.Errorf("row 0 (keyed, no id) = %+v, want the catalog text as a status-only row", rows[0])
	}
	if rows[1].Label != "Kein Netz" || len(rows[1].Value) != 0 {
		t.Errorf("row 1 = %+v", rows[1])
	}
	if rows[2].Label != "Defender" || len(rows[2].Value) != 1 || rows[2].Value[0].Text != "aktiv" {
		t.Errorf("row 2 = %+v", rows[2])
	}
	netz, _ := cat.For(i18n.Du).RowLabel("netz")
	if rows[3].Label != netz || rows[3].Value[0].Text != "erreichbar" {
		t.Errorf("row 3 = %+v, want label %q", rows[3], netz)
	}
	jl, _ := cat.For(i18n.Du).RowLabel("jules-local")
	if rows[4].Label != jl || jl == "" {
		t.Errorf("row 4 = %+v, want label %q", rows[4], jl)
	}
	if len(unknown) != 2 {
		t.Errorf("unknown = %v, want the two missing keys (a keyless line is not unknown)", unknown)
	}
}
