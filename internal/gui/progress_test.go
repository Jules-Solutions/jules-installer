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
		`##JS {"v":1,"step":"20","kind":"change","text_key":"x"}`:            "step and id",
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
