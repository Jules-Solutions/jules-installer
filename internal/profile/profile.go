// Package profile reads a client profile's profile.json (contracts.md section 2
// of the guided installer design; the bundle is published by jules-setup).
//
// The installer uses it to pick her form of address, her name, her workspace
// and the support modes she may choose, and later to run the profile's steps.
package profile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Version is the profile.json format this package reads.
const Version = 1

// Support modes a profile may offer (support-gate spoke).
const (
	ModeOnRequest = "auf-anfrage"
	ModeStanding  = "staendig"
)

// Profile is profile.json, format v1.
type Profile struct {
	V       int          `json:"v"`
	Client  string       `json:"client"`
	Name    string       `json:"name"`
	Address i18n.Address `json:"address"`
	Vault   Vault        `json:"vault"`
	Steps   []Step       `json:"steps"`
	Extras  []string     `json:"extras"`
	Texts   string       `json:"texts"`
	Support Support      `json:"support"`
	// Settings holds the template values the profile's steps need (optional;
	// contracts section 2, revision 4.2). The installer passes them on.
	Settings map[string]any `json:"settings,omitempty"`
}

// The vault modes are step 30's -Mode values, the only ones it takes
// (contracts section 2): the installer passes the mode through as -Mode.
const (
	VaultClone    = "clone"    // her existing repo
	VaultTemplate = "template" // a new vault from the vault template
)

// Vault describes her workspace: cloned from her repo or made from the vault
// template.
type Vault struct {
	Mode        string    `json:"mode"`
	Repo        string    `json:"repo"`
	Dir         string    `json:"dir"`
	Rebuild     []Rebuild `json:"rebuild"`
	TwoMachines bool      `json:"two_machines"`
	// LegacyPath is the absolute path her repo's files were written against.
	// When her PC's own path differs, the elevated phase makes it a junction to
	// Dir (the vault alias, contracts section 1, revision 4.2).
	LegacyPath string `json:"legacy_path"`
	// SizeHint is the clone's size as shown on the consent page ("etwa 4 GB").
	// Proposed to the contract owner (jules-setup); absent means not shown.
	SizeHint string `json:"size_hint"`
}

// Rebuild is one environment rebuilt in the vault after the clone.
type Rebuild struct {
	Kind   string   `json:"kind"`   // one of RebuildKinds
	Python string   `json:"python"` // uv-venv
	Path   string   `json:"path"`   // uv-venv, npm-ci, npm-install
	Venv   string   `json:"venv"`   // pip-requirements
	Files  []string `json:"files"`  // pip-requirements
}

// RebuildKinds are the rebuild kinds of contracts section 2 (revision 4.2).
var RebuildKinds = map[string]bool{"uv-venv": true, "pip-requirements": true, "npm-ci": true, "npm-install": true}

// Step is one profile step, run on the engine protocol in user scope.
type Step struct {
	ID     string            `json:"id"`
	Script string            `json:"script"`
	Args   map[string]string `json:"args"`
}

// Support is what the profile offers for support access.
type Support struct {
	Offer   bool     `json:"offer"`
	Modes   []string `json:"modes"`
	Tailnet string   `json:"tailnet"`
}

// Offers reports whether the profile lets her choose mode.
func (s Support) Offers(mode string) bool {
	if !s.Offer {
		return false
	}
	for _, m := range s.Modes {
		if m == mode {
			return true
		}
	}
	return false
}

// Parse reads and checks a profile.json. Unknown fields are refused, so a typo
// in a published profile fails here instead of being silently ignored.
func Parse(data []byte) (*Profile, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Profile
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("profile.json: %w", err)
	}
	if p.V != Version {
		return nil, fmt.Errorf("profile.json: format v%d, this installer reads v%d", p.V, Version)
	}
	if strings.TrimSpace(p.Client) == "" {
		return nil, fmt.Errorf("profile.json: client is empty")
	}
	if p.Address == "" {
		return nil, fmt.Errorf("profile.json: address is missing (du or sie)")
	}
	for i, m := range p.Support.Modes {
		switch m {
		case ModeOnRequest, ModeStanding:
		case "ständig":
			p.Support.Modes[i] = ModeStanding
		default:
			return nil, fmt.Errorf("profile.json: unknown support mode %q", m)
		}
	}
	switch p.Vault.Mode {
	case VaultClone, VaultTemplate:
	case "":
		return nil, fmt.Errorf("profile.json: vault.mode is missing (clone or template)")
	default:
		return nil, fmt.Errorf("profile.json: unknown vault mode %q (clone or template)", p.Vault.Mode)
	}
	for _, r := range p.Vault.Rebuild {
		if !RebuildKinds[r.Kind] {
			return nil, fmt.Errorf("profile.json: unknown rebuild kind %q", r.Kind)
		}
	}
	return &p, nil
}

// View returns the catalog in her form of address: the profile's address
// field picks the variant.
func (p *Profile) View(c *i18n.Catalog) i18n.View { return c.For(p.Address) }
