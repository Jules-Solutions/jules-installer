package profile

import (
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// exampleJSON has the shape of contracts.md section 2's example (revision 4.2), with neutral values.
const exampleJSON = `{
  "v": 1,
  "client": "anna",
  "name": "Anna",
  "address": "du",
  "vault": { "mode": "clone", "repo": "Jules-Solutions/Beispiel.Life", "dir": "%USERPROFILE%\\Beispiel.Life",
             "legacy_path": "C:\\Users\\anna\\Beispiel_Alt",
             "rebuild": [ { "kind": "uv-venv", "python": "3.13", "path": ".Life/venv" },
                          { "kind": "pip-requirements", "venv": ".Life/venv", "files": [ "requirements.txt" ] },
                          { "kind": "npm-install", "path": ".Life/skills/beispiel_upload" } ] },
  "steps": [
    { "id": "30", "script": "setup/steps/30-New-Vault.ps1", "args": { "Mode": "clone" } },
    { "id": "40", "script": "setup/steps/40-Set-ClaudeConfig.ps1" },
    { "id": "60", "script": "setup/steps/60-Install-Terminal.ps1" },
    { "id": "70", "script": "setup/steps/70-Install-Launcher.ps1" }
  ],
  "extras": ["obsidian"],
  "texts": "i18n/profile.de.toml",
  "support": { "offer": true, "modes": ["auf-anfrage"], "tailnet": "tail000000" },
  "settings": { "theme": "beispiel", "port": 5173 }
}`

func TestParseContractExample(t *testing.T) {
	p, err := Parse([]byte(exampleJSON))
	if err != nil {
		t.Fatal(err)
	}
	if p.Client != "anna" || p.Name != "Anna" || p.Address != i18n.Du {
		t.Errorf("identity = %q %q %q", p.Client, p.Name, p.Address)
	}
	if p.Vault.Repo != "Jules-Solutions/Beispiel.Life" || len(p.Vault.Rebuild) != 3 || len(p.Steps) != 4 ||
		p.Vault.LegacyPath != `C:\Users\anna\Beispiel_Alt` || p.Vault.Rebuild[1].Venv != ".Life/venv" ||
		len(p.Vault.Rebuild[1].Files) != 1 || p.Settings["theme"] != "beispiel" {
		t.Errorf("vault/steps = %+v / %d steps", p.Vault, len(p.Steps))
	}
	if !p.Support.Offers(ModeOnRequest) || p.Support.Offers(ModeStanding) {
		t.Errorf("support modes = %v", p.Support.Modes)
	}
}

// The DoD of t22: the profile's address field picks the catalog variant.
func TestAddressPicksVariant(t *testing.T) {
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]string{"du": "Dein Konto bei Jules Solutions", "sie": "Ihr Konto bei Jules Solutions", "Sie": "Ihr Konto bei Jules Solutions"} {
		js := strings.Replace(exampleJSON, `"address": "du"`, `"address": "`+addr+`"`, 1)
		p, err := Parse([]byte(js))
		if err != nil {
			t.Fatalf("address %q: %v", addr, err)
		}
		got, err := p.View(c).T("einverstanden.gruppe.konto", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("address %q: got %q, want %q", addr, got, want)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	cases := map[string]struct{ from, to, want string }{
		"bad address":   {`"address": "du"`, `"address": "ihr"`, "unknown form of address"},
		"no address":    {`"address": "du",`, ``, "address is missing"},
		"wrong version": {`"v": 1`, `"v": 2`, "format v2"},
		"unknown field": {`"extras"`, `"extrass"`, "unknown field"},
		"bad mode":      {`["auf-anfrage"]`, `["immer"]`, "unknown support mode"},
		"empty client":  {`"client": "anna"`, `"client": ""`, "client is empty"},
		"bad vault":     {`"mode": "clone"`, `"mode": "copy"`, "unknown vault mode"},
		"old mode new":  {`"mode": "clone"`, `"mode": "new"`, "unknown vault mode"},
		"no vault mode": {`"mode": "clone", `, ``, "vault.mode is missing"},
		"bad rebuild":   {`"kind": "npm-install"`, `"kind": "yarn"`, "unknown rebuild kind"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			js := strings.Replace(exampleJSON, tc.from, tc.to, 1)
			if js == exampleJSON {
				t.Fatalf("fixture edit %q did not apply", tc.from)
			}
			_, err := Parse([]byte(js))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestStandingSpellings(t *testing.T) {
	js := strings.Replace(exampleJSON, `["auf-anfrage"]`, `["auf-anfrage", "ständig"]`, 1)
	p, err := Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Support.Offers(ModeStanding) {
		t.Errorf("modes = %v", p.Support.Modes)
	}
}

// Both of step 30's modes are taken and passed through as they are.
func TestVaultModes(t *testing.T) {
	for _, mode := range []string{VaultClone, VaultTemplate} {
		js := strings.Replace(exampleJSON, `"mode": "clone"`, `"mode": "`+mode+`"`, 1)
		p, err := Parse([]byte(js))
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if p.Vault.Mode != mode {
			t.Errorf("%s: parsed as %q", mode, p.Vault.Mode)
		}
	}
}
