package i18n

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// TestEmbeddedCatalogLoads is the permit side: the shipped catalog parses, every
// key has both variants, and its version is the sha256 of the shipped bytes.
func TestEmbeddedCatalogLoads(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatalf("embedded catalog refused: %v", err)
	}
	keys := c.Keys()
	if len(keys) < 100 {
		t.Fatalf("embedded catalog has %d keys; flow.md pages 0 to 10 need more than 100", len(keys))
	}
	for _, k := range keys {
		for _, a := range Addresses {
			s, ok := c.Raw(k, a)
			if !ok || strings.TrimSpace(s) == "" {
				t.Errorf("%s.%s: empty or missing", k, a)
			}
		}
	}
	sum := sha256.Sum256(Embedded())
	if got, want := c.Version(), hex.EncodeToString(sum[:]); got != want {
		t.Errorf("Version() = %s, want sha256 of de.toml %s", got, want)
	}
}

// TestEmbeddedCatalogStyle: Swiss ss, no em dash, no English interface words.
func TestEmbeddedCatalogStyle(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Lint() {
		t.Errorf("style: %s", p)
	}
}

// TestFlowKeysPresent pins the texts flow.md (design revision 4.1: page 2 is
// the platform sign-in, 1Password is page 5a) names, page by page, so a key a
// page needs cannot disappear from the catalog unnoticed.
func TestFlowKeysPresent(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	want := []Key{
		"download.begruessung", "download.begruessung_ohne_name", "download.einleitung", "download.sac_titel",
		"download.browser_titel", "download.smartscreen_titel", "download.smartscreen_unsigniert", "download.uac_titel",
		"download.nicht_verfuegbar",
		"download.smartscreen", "download.browser_warnung", "download.uac_gelb", "download.sac_pruefen",
		"willkommen.text", "willkommen.text_ohne_name", "willkommen.los", "willkommen.was_wird_installiert",
		"pruefen.alles_bereit", "pruefen.admin_nein", "pruefen.sac_auswertung", "pruefen.stopp_richtlinie",
		"pruefen.fernzugriff_gefunden", "common.bericht_senden",
		"einverstanden.schluss", "einverstanden.ja", "einverstanden.nein", "einverstanden.arbeitsbereich_alias",
		"einverstanden.fernwartung.zu", "einverstanden.fernwartung.sehen", "einverstanden.fernwartung.wie",
		"einverstanden.fernwartung.was", "einverstanden.fernwartung.ehrlich", "einverstanden.fernwartung.verlauf",
		"einverstanden.fernwartung.staendig_offen", "einverstanden.fernwartung.staendig_sehen",
		"einverstanden.fernwartung.wahl_anfrage", "einverstanden.fernwartung.wahl_staendig",
		"einverstanden.fernwartung.wahl_nicht",
		"einverstanden.verlaesst.schluessel", "einverstanden.verlaesst.claude", "einverstanden.verlaesst.updates",
		"einverstanden.verlaesst.tailscale", "einverstanden.verlaesst.arbeitsbereich",
		"einverstanden.verlaesst.index", "einverstanden.verlaesst.bericht",
		"anmelden.konto_anleitung", "anmelden.nicht_freigegeben", "anmelden.abgelaufen", "anmelden.fertig",
		"programme.1p_anleitung", "programme.1p_fertig",
		"programme.uac", "programme.uac_taskleiste", "programme.spaeter",
		"jules_local.text", "profil.github", "profil.klon", "profil.zwei_geraete",
		"claude.anmelden", "fernwartung.falsches_netz", "fernwartung.test_1", "fernwartung.entfernen_hinweis",
		"fertig.hilfe", "fertig.loeschen_frage",
		"bild.smartscreen-mehr-infos", "bild.1password-cli-verbinden", "bild.uac-ja", "bild.uac-taskleiste",
		"bild.github-anmelden", "bild.claude-login", "bild.tailscale-teilen", "bild.tailscale-ablauf-aus",
		"bild.startmenue-fernwartung",
	}
	for _, k := range want {
		if !c.Has(k) {
			t.Errorf("flow.md text %s is not in the catalog", k)
		}
	}
}

func TestViewPicksVariant(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	du, err := c.For(Du).T("willkommen.text", map[string]string{"name": "Anna"})
	if err != nil {
		t.Fatal(err)
	}
	sie, err := c.For(Sie).T("willkommen.text", map[string]string{"name": "Peter"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(du, "Hallo Anna.") || !strings.Contains(du, "deinen Laptop") {
		t.Errorf("du variant = %q", du)
	}
	if !strings.HasPrefix(sie, "Guten Tag Peter.") || !strings.Contains(sie, "Ihren Computer") {
		t.Errorf("sie variant = %q", sie)
	}
}

func TestTRefusesUnknownKeyAndMissingVar(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	v := c.For(Du)
	if _, err := v.T("gibt.es.nicht", nil); err == nil {
		t.Error("unknown key: want error")
	}
	_, err = v.T("willkommen.text", nil)
	if err == nil || !strings.Contains(err.Error(), "{name}") {
		t.Errorf("missing {name}: want an error naming it, got %v", err)
	}
}

// The deny side: each malformed catalog is refused, and the error names the key.
func TestParseRefuses(t *testing.T) {
	cases := []struct {
		name, toml, want string
	}{
		{"missing sie", "[a.b]\ndu = \"Hallo\"\n", "a.b: missing variant sie"},
		{"missing du", "[a.b]\nsie = \"Guten Tag\"\n", "a.b: missing variant du"},
		{"empty du", "[a.b]\ndu = \"  \"\nsie = \"Guten Tag\"\n", "a.b.du: variant is empty"},
		{"extra field", "[a.b]\ndu = \"Hallo\"\nsie = \"Guten Tag\"\nen = \"Hello\"\n", `a.b: unexpected field "en"`},
		{"placeholders differ", "[a.b]\ndu = \"Hallo {name}\"\nsie = \"Guten Tag\"\n", "a.b: placeholders differ"},
		{"bare value", "[a]\nb = \"Hallo\"\n", "a.b: a text needs a du and a sie variant"},
		{"not a string", "[a.b]\ndu = 1\nsie = \"Guten Tag\"\n", "a.b.du: variant is not a string"},
		{"empty catalog", "", "no texts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.toml))
			if err == nil {
				t.Fatalf("want refusal containing %q, got a catalog", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// The permit side of Parse with a minimal valid catalog.
func TestParseAcceptsMinimal(t *testing.T) {
	c, err := Parse([]byte("[a.b]\ndu = \"Hallo {name}\"\nsie = \"Guten Tag {name}\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Has("a.b") || len(c.Keys()) != 1 {
		t.Fatalf("keys = %v", c.Keys())
	}
}

func TestLintFindings(t *testing.T) {
	c, err := Parse([]byte(`
[a.scharf]
du = "Grüße"
sie = "Grüsse"
[a.strich]
du = "eins — zwei"
sie = "eins, zwei"
[a.englisch]
du = "Click here to continue"
sie = "Weiter"
[a.gut]
du = "Schliessen"
sie = "Schliessen"
`))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range c.Lint() {
		got[string(p.Key)+"."+string(p.Variant)] = true
	}
	for _, want := range []string{"a.scharf.du", "a.strich.du", "a.englisch.du"} {
		if !got[want] {
			t.Errorf("Lint missed %s; got %v", want, got)
		}
	}
	for _, clean := range []string{"a.scharf.sie", "a.strich.sie", "a.englisch.sie", "a.gut.du", "a.gut.sie"} {
		if got[clean] {
			t.Errorf("Lint flagged clean text %s", clean)
		}
	}
}

func TestParseAddress(t *testing.T) {
	for in, want := range map[string]Address{"du": Du, "Du": Du, "sie": Sie, "Sie": Sie, " SIE ": Sie} {
		got, err := ParseAddress(in)
		if err != nil || got != want {
			t.Errorf("ParseAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ihr", "you"} {
		if _, err := ParseAddress(bad); err == nil {
			t.Errorf("ParseAddress(%q): want error", bad)
		}
	}
}
