package gate

import (
	"reflect"
	"testing"
)

func setupFingerprint() Fingerprint {
	return Fingerprint{
		SshdStartType:       "manual",
		SshdDependsOnGate:   true,
		SshdConfigSHA256:    "aa11",
		SupportKeysSHA256:   "bb22",
		AdminKeysSHA256:     "",
		AdminMembers:        []string{"S-1-5-21-1-2-3-500", "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1005"},
		BlockEnabled:        true, // created enabled: closed from the start (setup item 6, r5)
		RuleShape:           BlockRuleShape,
		RuleRemote:          []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"},
		OtherPort22Rules:    nil,
		DefaultShell:        `C:\Program Files\PowerShell\7\pwsh.exe`,
		EventChannelEnabled: true,
		GuardTaskSHA256:     "cc33",
		ModeAndGrant:        "auf-anfrage grant=false locked=false",
		GateBinarySHA256:    "dd44",
	}
}

func TestCompareEqual(t *testing.T) {
	want := setupFingerprint()
	got := setupFingerprint()
	// Order of the lists never counts, and empty equals missing.
	got.AdminMembers = []string{"S-1-5-21-1-2-3-1005", "S-1-5-21-1-2-3-500", "S-1-5-21-1-2-3-1001"}
	got.OtherPort22Rules = []string{}
	if d := Compare(want, got); len(d) != 0 {
		t.Fatalf("equal fingerprints drift: %+v", d)
	}
}

// Every field is compared: drift each one alone and expect exactly that
// field. A field added to Fingerprint is covered by this loop.
func TestCompareEachField(t *testing.T) {
	typ := reflect.TypeOf(Fingerprint{})
	if typ.NumField() < 13 {
		t.Fatalf("Fingerprint has %d fields; the spoke's tamper list has 13 items", typ.NumField())
	}
	for i := 0; i < typ.NumField(); i++ {
		want := setupFingerprint()
		got := setupFingerprint()
		f := reflect.ValueOf(&got).Elem().Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString(f.String() + "-changed")
		case reflect.Bool:
			f.SetBool(!f.Bool())
		case reflect.Slice:
			f.Set(reflect.Append(f, reflect.ValueOf("S-1-5-21-9-9-9-1099")))
		default:
			t.Fatalf("field %s has kind %s; teach this test to drift it", typ.Field(i).Name, f.Kind())
		}
		d := Compare(want, got)
		name := typ.Field(i).Tag.Get("json")
		if len(d) != 1 || d[0].Field != name {
			t.Errorf("drifting %s: got %+v, want exactly one drift on %s", typ.Field(i).Name, d, name)
		}
	}
}

// The planted drifts of the spoke's evidence 8: the rule widened, the mode
// changed, a key added.
func TestComparePlantedDrift(t *testing.T) {
	want := setupFingerprint()
	got := setupFingerprint()
	got.RuleRemote = []string{"0.0.0.0/0"}
	got.ModeAndGrant = "staendig grant=false locked=false"
	got.SupportKeysSHA256 = "ee55"
	d := Compare(want, got)
	fields := map[string]bool{}
	for _, x := range d {
		fields[x.Field] = true
	}
	for _, f := range []string{"rule_remote", "mode_and_grant", "support_keys_sha256"} {
		if !fields[f] {
			t.Errorf("planted drift on %s not found in %+v", f, d)
		}
	}
	if len(d) != 3 {
		t.Errorf("%d drifts, want 3: %+v", len(d), d)
	}
}

func TestModeAndGrant(t *testing.T) {
	a := ModeAndGrant(Record{Mode: ModeAufAnfrage, Grant: true})
	b := ModeAndGrant(Record{Mode: ModeAufAnfrage, Grant: false})
	c := ModeAndGrant(Record{Mode: ModeStaendig})
	d := ModeAndGrant(Record{Mode: ModeStaendig, LockedByHer: true})
	seen := map[string]bool{a: true, b: true, c: true, d: true}
	if len(seen) != 4 {
		t.Fatalf("ModeAndGrant does not tell grant, mode and lock apart: %q %q %q %q", a, b, c, d)
	}
}
