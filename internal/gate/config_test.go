package gate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func goodConfig() Config {
	return Config{Identity: testID, Offered: []Mode{ModeAufAnfrage}, Baseline: setupFingerprint()}
}

func writeConfig(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadConfig(t *testing.T) {
	c, err := LoadConfig(writeConfig(t, goodConfig()))
	if err != nil {
		t.Fatalf("a good config refused: %v", err)
	}
	if c.OwnerSID != testID.OwnerSID || c.SupportSID != testID.SupportSID || len(c.Offered) != 1 || c.Baseline.SshdStartType != "manual" {
		t.Fatalf("config read back as %+v", c)
	}

	bad := map[string]func(*Config){
		"owner not a SID":   func(c *Config) { c.OwnerSID = "Anna" },
		"support not a SID": func(c *Config) { c.SupportSID = "" },
		"same account":      func(c *Config) { c.SupportSID = c.OwnerSID },
		"no mode offered":   func(c *Config) { c.Offered = nil },
		"nicht offered":     func(c *Config) { c.Offered = []Mode{ModeNicht} },
		"invented mode":     func(c *Config) { c.Offered = []Mode{"immer"} },
		"no baseline":       func(c *Config) { c.Baseline = Fingerprint{} },
	}
	for name, mutate := range bad {
		c := goodConfig()
		mutate(&c)
		if _, err := LoadConfig(writeConfig(t, c)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Unknown fields are refused: a typo never silently drops a setting.
	m := map[string]any{"owner_sid": testID.OwnerSID, "support_sid": testID.SupportSID, "offered": []string{"auf-anfrage"},
		"baseline": setupFingerprint(), "ofered": []string{"staendig"}}
	if _, err := LoadConfig(writeConfig(t, m)); err == nil || !strings.Contains(err.Error(), "ofered") {
		t.Errorf("unknown field: err %v", err)
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing config was accepted")
	}
}

// Her form of address is parsed when the config loads: setup may write it in
// any case, a value that is neither du nor sie refuses the config, and an
// absent one stays empty (her helper and window then use Sie).
func TestLoadConfigAddress(t *testing.T) {
	with := func(addr any) map[string]any {
		m := map[string]any{"owner_sid": testID.OwnerSID, "support_sid": testID.SupportSID,
			"offered": []string{"auf-anfrage"}, "baseline": setupFingerprint()}
		if addr != nil {
			m["address"] = addr
		}
		return m
	}
	for in, want := range map[string]i18n.Address{"Sie": i18n.Sie, "sie": i18n.Sie, " DU ": i18n.Du} {
		c, err := LoadConfig(writeConfig(t, with(in)))
		if err != nil || string(c.Address) != string(want) {
			t.Errorf("address %q: read %q, %v; want %q", in, c.Address, err, want)
		}
	}
	if c, err := LoadConfig(writeConfig(t, with(nil))); err != nil || c.Address != "" {
		t.Errorf("no address: read %q, %v; want empty", c.Address, err)
	}
	if _, err := LoadConfig(writeConfig(t, with("ihr"))); err == nil {
		t.Error(`address "ihr" accepted`)
	}
}

func TestParseEventXML(t *testing.T) {
	// The shape EvtRender gives for an OpenSSH/Operational event; the
	// verbatim XML from the VM (P7) replaces this sample.
	const sample = `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'>` +
		`<System><Provider Name='OpenSSH' Guid='{c4b57d35-0636-4bc3-a262-370f249f9802}'/><EventID>4</EventID>` +
		`<EventRecordID>4711</EventRecordID><Channel>OpenSSH/Operational</Channel></System>` +
		`<EventData><Data Name='process'>sshd.exe</Data>` +
		`<Data Name='payload'>Accepted publickey for jules-support from 100.101.102.103 port 51234 ssh2: ED25519 SHA256:abc</Data>` +
		`</EventData></Event>`
	id, data, err := ParseEventXML(sample)
	if err != nil || id != 4711 || len(data) != 2 {
		t.Fatalf("id %d data %q err %v", id, data, err)
	}
	var found bool
	for _, d := range data {
		if a, ok := ParseAccepted(d); ok && a.User == SupportUser && a.Remote == "100.101.102.103" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no accept line found in %q", data)
	}
	if _, _, err := ParseEventXML("<Event><System>"); err == nil {
		t.Fatal("broken XML accepted")
	}
}
