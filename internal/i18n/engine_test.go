package i18n

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Jules-Solutions/jules-installer/engine"
)

func TestEngineTextForms(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	v := c.For(Du)

	// A program row: the label from programme.<id>.name, the status from the engine key.
	line, err := v.EngineText("git", "engine.20.installiert", map[string]string{"id": "Git.Git", "name": "git", "scope": "User"})
	if err != nil {
		t.Fatal(err)
	}
	if line.Label != "Git für Windows" || line.Status != "fertig" {
		t.Errorf("git installiert = %+v", line)
	}
	// Args fill the placeholders.
	line, err = v.EngineText("git", "engine.20.version", map[string]string{"name": "git", "version": "2.47.1"})
	if err != nil || line.Status != "Version 2.47.1" {
		t.Errorf("git version = %+v, %v", line, err)
	}
	// A check row of step 00: the label from pruefen.zeile.<id>.
	line, err = v.EngineText("sac", "engine.00.sac_aus", map[string]string{"state": "off", "source": "registry"})
	if err != nil || line.Label != "Intelligente App-Steuerung" || line.Status != "Aus" {
		t.Errorf("sac = %+v, %v", line, err)
	}
	// A row id without a display name: the status alone is the line.
	line, err = v.EngineText("", "engine.20.winget_fehlt", nil)
	if err != nil || line.Status != "" || !strings.Contains(line.Label, "winget") {
		t.Errorf("winget_fehlt = %+v, %v", line, err)
	}
	line, err = v.EngineText("unbekannt", "engine.20.installiert", nil)
	if err != nil || line.Label != "fertig" {
		t.Errorf("unknown id = %+v, %v", line, err)
	}
	// An unknown key, and a known key without its placeholder value, are refused.
	if c.EngineKeyKnown("engine.20.zerbrochen") {
		t.Error("EngineKeyKnown(engine.20.zerbrochen) = true")
	}
	if _, err := v.EngineText("git", "engine.20.zerbrochen", nil); err == nil {
		t.Error("unknown key: want error")
	}
	if _, err := v.EngineText("git", "engine.20.fehlgeschlagen", map[string]string{"name": "git"}); err == nil {
		t.Error("fehlgeschlagen without {code}: want error")
	}
}

// textKeyRE finds the text keys an engine script emits: `text_key = '...'`,
// `TextKey = "..."` or `-TextKey '...'`.
var textKeyRE = regexp.MustCompile(`(?i)-?text_?key['"]?\s*[=:]?\s*['"]([a-z0-9][a-z0-9_.\-]*)['"]`)

// protocolRE marks an engine script that speaks the ##JS protocol (t21).
var protocolRE = regexp.MustCompile(`(?i)##JS|text_?key`)

// TestEngineContract: every text_key an engine script emits can be shown. It
// reads the scripts the binary carries (engine.FS), so a folder the engine
// adds is read as soon as it ships; windows/tools, the developer tools, is
// not in it. There is no way to skip: CI runs go test without -v, where a
// skip reads as ok.
func TestEngineContract(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	s := scanEngine(t, engine.FS, func(p, key string) {
		if !c.EngineKeyKnown(Key(key)) {
			t.Errorf("%s: text_key %q is not in the catalog", p, key)
		}
	})
	if problem := s.problem(); problem != "" {
		t.Errorf("%+v: %s", s, problem)
	}
}

// engineScan is what scanEngine saw.
type engineScan struct {
	Files    int  // scripts read
	Keys     int  // text_key literals in them
	Protocol bool // a script speaks the ##JS protocol
}

// problem says why a scan proves nothing about the engine's keys, or "" when
// it does: it has to have read scripts that speak the protocol and found
// keys in them.
func (s engineScan) problem() string {
	switch {
	case s.Files == 0:
		return "no .ps1 in the embedded engine; its layout changed"
	case !s.Protocol:
		return "no script of the engine speaks the ##JS protocol; its emitter moved out of what ships"
	case s.Keys == 0:
		return "the engine speaks the ##JS protocol but emits no text_key the regexp finds; the regexp or the engine is wrong"
	}
	return ""
}

// The decision, case by case: only an engine that speaks the protocol and
// yields keys passes, and nothing skips.
func TestEngineScanProblem(t *testing.T) {
	for _, x := range []struct {
		name string
		scan engineScan
		want string // the problem starts like this; "" is none
	}{
		{"a changed layout", engineScan{}, "no .ps1"},
		{"an engine without the protocol", engineScan{Files: 10}, "no script of the engine speaks"},
		{"the protocol without a key", engineScan{Files: 11, Protocol: true}, "the engine speaks the ##JS protocol but"},
		{"the protocol with keys", engineScan{Files: 11, Keys: 78, Protocol: true}, ""},
	} {
		if got := x.scan.problem(); (got == "") != (x.want == "") || !strings.HasPrefix(got, x.want) {
			t.Errorf("%s: problem %q, want %q", x.name, got, x.want)
		}
	}
}

// scanEngine reads every .ps1 under engine.Root in fsys and calls each for
// every text_key literal.
func scanEngine(t *testing.T, fsys fs.FS, each func(path, key string)) (s engineScan) {
	t.Helper()
	err := fs.WalkDir(fsys, engine.Root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.EqualFold(path.Ext(p), ".ps1") {
			return err
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		s.Files++
		s.Protocol = s.Protocol || protocolRE.Match(src)
		for _, m := range textKeyRE.FindAllStringSubmatch(string(src), -1) {
			s.Keys++
			each(p, m[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The scan reads scripts in every folder, a new one included, and nothing
// but scripts.
func TestScanEngineReadsEveryFolder(t *testing.T) {
	file := func(body string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(body)} }
	var got []string
	s := scanEngine(t, fstest.MapFS{
		"windows/steps/20-Install.ps1": file("Add-Report 'OK' 'x' -Id 'git' -TextKey 'engine.20.installiert' -Values @{}\n"),
		"windows/lib/Common.ps1":       file("Write-Output ('##JS ' + $json)\n"),
		"windows/neu/deep/90-Neu.PS1":  file("Add-Report 'OK' 'x' -TextKey 'engine.90.neu'\n"),
		"windows/mcp/package.json":     file(`{"text_key": "k"}`),
		"elsewhere/99-Other.ps1":       file("Add-Report 'OK' 'x' -TextKey 'engine.99.other'\n"),
	}, func(p, key string) { got = append(got, p+" "+key) })
	slices.Sort(got)
	want := []string{"windows/neu/deep/90-Neu.PS1 engine.90.neu", "windows/steps/20-Install.ps1 engine.20.installiert"}
	if (s != engineScan{Files: 3, Keys: 2, Protocol: true}) || !slices.Equal(got, want) {
		t.Errorf("scan %+v, keys %q; want 3 files, keys %q", s, got, want)
	}
	if s := scanEngine(t, fstest.MapFS{"windows/steps/20-Install.ps1": file("Write-Host 'Git installiert'\n")}, func(string, string) {}); (s != engineScan{Files: 1}) {
		t.Errorf("an engine without the protocol: scan %+v", s)
	}
}

func TestEngineKeyRegexp(t *testing.T) {
	src := `Write-JsLine -Kind change -Id git -TextKey 'engine.20.installiert'
$line = @{ text_key = "engine.20.vorhanden" }`
	var got []string
	for _, m := range textKeyRE.FindAllStringSubmatch(src, -1) {
		got = append(got, m[1])
	}
	if strings.Join(got, ",") != "engine.20.installiert,engine.20.vorhanden" {
		t.Errorf("found %v", got)
	}
}
