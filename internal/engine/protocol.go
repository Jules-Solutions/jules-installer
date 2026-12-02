package engine

import (
	"encoding/json"
	"strings"
)

// LinePrefix starts every machine line a step writes under -Report json (guided-installer contracts.md section 1).
const LinePrefix = "##JS "

// Line is one machine line of a step: a check, a change (with its undo), a plan, a note or a miss.
type Line struct {
	V       int               `json:"v"`
	Step    string            `json:"step"`
	Kind    string            `json:"kind"`
	ID      string            `json:"id,omitempty"`
	TextKey string            `json:"text_key,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
	Undo    string            `json:"undo,omitempty"`
	Label   string            `json:"label,omitempty"`
	Text    string            `json:"text,omitempty"`
}

// Kinds are the line kinds of the protocol, version 1.
var Kinds = []string{"change", "check", "plan", "note", "miss"}

// ParseLine reads one line of a step's output. ok is false for a line that is not a machine line (the labelled
// German lines, anything else the step prints); err is set for a machine line that does not parse or is not
// protocol version 1 with a known kind.
func ParseLine(s string) (l Line, ok bool, err error) {
	s = strings.TrimRight(s, "\r\n")
	if !strings.HasPrefix(s, LinePrefix) {
		return Line{}, false, nil
	}
	if err := json.Unmarshal([]byte(s[len(LinePrefix):]), &l); err != nil {
		return Line{}, true, err
	}
	if l.V != 1 {
		return l, true, &LineError{Line: s, Reason: "version is not 1"}
	}
	known := false
	for _, k := range Kinds {
		if l.Kind == k {
			known = true
			break
		}
	}
	if !known {
		return l, true, &LineError{Line: s, Reason: "unknown kind " + l.Kind}
	}
	return l, true, nil
}

// LineError names a machine line that is not protocol version 1.
type LineError struct {
	Line   string
	Reason string
}

func (e *LineError) Error() string { return "engine line: " + e.Reason }

// ParseOutput splits a step's stdout into its machine lines; malformed counts the machine lines that did not parse.
func ParseOutput(out []byte) (lines []Line, malformed int) {
	for _, s := range strings.Split(string(out), "\n") {
		l, ok, err := ParseLine(s)
		if !ok {
			continue
		}
		if err != nil {
			malformed++
			continue
		}
		lines = append(lines, l)
	}
	return lines, malformed
}
