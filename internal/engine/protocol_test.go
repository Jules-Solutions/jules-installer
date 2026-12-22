package engine

import "testing"

func TestParseLine(t *testing.T) {
	l, ok, err := ParseLine(`##JS {"v":1,"step":"20","kind":"change","id":"node","text_key":"engine.20.installiert","args":{"scope":"Machine"},"undo":"winget uninstall OpenJS.NodeJS.LTS","label":"OK","text":"node installiert"}` + "\r")
	if !ok || err != nil || l.Step != "20" || l.Kind != "change" || l.Args["scope"] != "Machine" || l.Undo == "" {
		t.Fatalf("a good line: %+v %v %v", l, ok, err)
	}
	if _, ok, _ := ParseLine("  OK      git 2.47.1"); ok {
		t.Error("a labelled line is taken for a machine line")
	}
	for _, s := range []string{`##JS {"v":2,"step":"20","kind":"check"}`, `##JS {"v":1,"step":"20","kind":"delete"}`, `##JS {not json`} {
		if _, ok, err := ParseLine(s); !ok || err == nil {
			t.Errorf("%s: ok %v err %v, want a machine line with an error", s, ok, err)
		}
	}
}

func TestParseOutput(t *testing.T) {
	out := "Schritt 20\r\n##JS {\"v\":1,\"step\":\"20\",\"kind\":\"check\",\"id\":\"git\"}\r\n  OK      git\r\n##JS {broken\r\n##JS {\"v\":1,\"step\":\"20\",\"kind\":\"plan\",\"id\":\"node\"}\r\n"
	lines, bad := ParseOutput([]byte(out))
	if len(lines) != 2 || bad != 1 || lines[1].ID != "node" {
		t.Fatalf("lines %+v, malformed %d", lines, bad)
	}
}
