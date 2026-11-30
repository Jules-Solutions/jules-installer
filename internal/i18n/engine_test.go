package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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

// TestEngineContract: every text_key an engine step emits can be shown. The
// engine lives in engine/windows (package tasks t20 and t21). Until it lands
// the test skips and says so.
func TestEngineContract(t *testing.T) {
	root := filepath.Join("..", "..", "engine", "windows")
	if _, err := os.Stat(root); err != nil {
		t.Skipf("no engine yet at %s (t20/t21 bring it); the contract applies from then on", root)
	}
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".ps1") {
			return err
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range textKeyRE.FindAllStringSubmatch(string(src), -1) {
			found++
			if !c.EngineKeyKnown(Key(m[1])) {
				t.Errorf("%s: text_key %q is not in the catalog", p, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Errorf("engine at %s emits no text_key at all; the regexp or the engine is wrong", root)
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
