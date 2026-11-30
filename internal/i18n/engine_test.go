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

// protocolRE marks an engine script that speaks the ##JS protocol (t21).
var protocolRE = regexp.MustCompile(`(?i)##JS|text_?key`)

// engineDirs are the parts of engine/windows that run on her PC and send
// lines to the window; tools/ (Test-Sandbox and the like) are developer tools.
var engineDirs = []string{"steps", "lib"}

// TestEngineContract: every text_key an engine step emits can be shown. The
// engine lives in engine/windows (package tasks t20 and t21). Until it lands,
// or while it predates the ##JS protocol (t20 moves the engine before t21
// keys it), the test skips and says so. An engine that speaks the protocol
// but yields no key fails: then the regexp or the engine is wrong.
func TestEngineContract(t *testing.T) {
	root := filepath.Join("..", "..", "engine", "windows")
	if _, err := os.Stat(root); err != nil {
		t.Skipf("no engine yet at %s (t20/t21 bring it); the contract applies from then on", root)
	}
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	found, files, protocol := scanEngine(t, root, func(p, key string) {
		if !c.EngineKeyKnown(Key(key)) {
			t.Errorf("%s: text_key %q is not in the catalog", p, key)
		}
	})
	switch {
	case files == 0:
		t.Fatalf("no .ps1 under %s/{%s}; the engine layout changed", root, strings.Join(engineDirs, ","))
	case found == 0 && !protocol:
		t.Skipf("the engine at %s (%d scripts) predates the ##JS protocol: no text_key yet (t21 brings them)", root, files)
	case found == 0:
		t.Errorf("the engine at %s speaks the ##JS protocol but emits no text_key the regexp finds; the regexp or the engine is wrong", root)
	}
}

// scanEngine walks engineDirs under root, calls each for every text_key
// literal, and reports how many keys and scripts it saw and whether any
// script speaks the protocol.
func scanEngine(t *testing.T, root string, each func(path, key string)) (found, files int, protocol bool) {
	t.Helper()
	for _, d := range engineDirs {
		dir := filepath.Join(root, d)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.EqualFold(filepath.Ext(p), ".ps1") {
				return err
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			files++
			if protocolRE.Match(src) {
				protocol = true
			}
			for _, m := range textKeyRE.FindAllStringSubmatch(string(src), -1) {
				found++
				each(p, m[1])
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found, files, protocol
}

// The three outcomes of the scan, on fixture engines: a keyed engine is
// checked, a pre-protocol engine skips, a protocol engine without a key fails.
func TestScanEngineFixtures(t *testing.T) {
	write := func(root, rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	keyed := t.TempDir()
	write(keyed, "steps/20-Install.ps1", "Add-Report 'OK' 'x' -Id 'git' -TextKey 'engine.20.installiert' -Values @{}\n")
	write(keyed, "tools/Test-Sandbox.ps1", "Add-Report 'OK' 'x' -TextKey 'k'\n")
	var keys []string
	found, files, protocol := scanEngine(t, keyed, func(_, k string) { keys = append(keys, k) })
	if found != 1 || files != 1 || !protocol || keys[0] != "engine.20.installiert" {
		t.Errorf("keyed engine: found %d files %d protocol %v keys %v; tools/ must not be scanned", found, files, protocol, keys)
	}
	old := t.TempDir()
	write(old, "steps/20-Install.ps1", "Write-Host 'Git installiert'\n")
	if found, files, protocol := scanEngine(t, old, func(string, string) {}); found != 0 || files != 1 || protocol {
		t.Errorf("pre-protocol engine: found %d files %d protocol %v; want 0 1 false", found, files, protocol)
	}
	broken := t.TempDir()
	write(broken, "lib/Common.ps1", "Write-Output ('##JS ' + $json)\n")
	if found, _, protocol := scanEngine(t, broken, func(string, string) {}); found != 0 || !protocol {
		t.Errorf("protocol engine without keys: found %d protocol %v; want 0 true (the test then fails)", found, protocol)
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
