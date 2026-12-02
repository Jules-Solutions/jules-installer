package i18n

import (
	"fmt"
	"strings"
)

// The engine's ##JS lines (contracts.md section 1) carry a row id, a
// text_key and string args. The engine's keys have the form
// engine.<step>.<event>, for example engine.20.installiert (agreed with the
// engine's seat, gi-engine-1, 30 Nov 2026). The window shows a line as:
//
//   - its status: the catalog text of text_key, with args as placeholders;
//   - its label: the catalog's programme.<row id>.name, for example id "git"
//     gives "Git für Windows", else pruefen.zeile.<row id> for a check row
//     (id "sac" gives "Intelligente App-Steuerung"). Without either, the
//     status alone is the line (a note such as engine.20.winget_fehlt).
//
// The line's own German "text" field goes to the log only: everything on
// screen comes from the catalog (REQ-GI-002).

// EngineLine is how the window shows one engine line.
type EngineLine struct {
	Label  string
	Status string
}

// EngineKeyKnown reports whether an engine text_key can be shown.
func (c *Catalog) EngineKeyKnown(k Key) bool { return c.Has(k) }

// EngineText resolves an engine line: its row id, text_key and args.
func (v View) EngineText(id string, k Key, args map[string]string) (EngineLine, error) {
	if !v.c.Has(k) {
		return EngineLine{}, fmt.Errorf("catalog: engine text_key %q is not in the catalog", k)
	}
	status, err := v.T(k, args)
	if err != nil {
		return EngineLine{}, err
	}
	name, ok := v.c.rowLabel(id)
	if !ok {
		return EngineLine{Label: status}, nil
	}
	label, err := v.T(name, args)
	if err != nil {
		return EngineLine{}, err
	}
	return EngineLine{Label: label, Status: status}, nil
}

// rowLabel finds a row's label: a program's display name
// (programme.<id>.name), else a check row's name (pruefen.zeile.<id>).
//
// A compound id falls back to its shorter forms, last segment first:
// netz-github-api tries netz-github, then netz; jules-local-mcp finds
// jules-local; sac-citool finds sac (the row ids of contracts section 1).
func (c *Catalog) rowLabel(id string) (Key, bool) {
	for id != "" {
		for _, k := range []Key{Key("programme." + id + ".name"), Key("pruefen.zeile." + id)} {
			if c.Has(k) {
				return k, true
			}
		}
		i := strings.LastIndexByte(id, '-')
		if i <= 0 {
			break
		}
		id = id[:i]
	}
	return "", false
}

// RowLabel is the label of a row id in v's form of address, for a line whose
// own key is missing (contracts section 1: such a line still shows).
func (v View) RowLabel(id string) (string, bool) {
	k, ok := v.c.rowLabel(id)
	if !ok {
		return "", false
	}
	s, err := v.T(k, nil)
	return s, err == nil
}
