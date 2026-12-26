// Package setupstate is the program's part of the state record (guided-installer contracts.md, section 5):
// %LOCALAPPDATA%\JulesSolutions\setup-state.json, one file with two writers.
//
// The engine keeps its per-step record there (lib/Common.ps1: Get-SetupState, Save-SetupState). The program adds
// three keys, installer, consent and stages, and a fourth, undo, while an undo is not finished. It keeps every other
// property as it found it, in its order. The write
// is atomic: a temp file in the same folder, then a rename. A torn write would make the engine start fresh, and so
// lose its record and her consent. Timestamps are RFC 3339 strings, and no secret is ever stored here (REQ-GI-006).
//
// The program writes only at page 4 (her consent) and between stages, never while a step runs: that is the caller's
// rule, and Update does not lock the file against the engine. Her Start-menu window, a program of its own, cannot know
// that, so what it has to say lies in a file beside the record (removal.go).
package setupstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// EnvOverride names the variable that points the record elsewhere, for tests (contracts section 5). The engine
// reads the same variable.
const EnvOverride = "JULES_SETUP_STATE"

// Path is the record of her side: JULES_SETUP_STATE when set, else %LOCALAPPDATA%\JulesSolutions\setup-state.json.
func Path() (string, error) {
	if p := os.Getenv(EnvOverride); p != "" {
		return p, nil
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("setupstate: LOCALAPPDATA is not set")
	}
	return filepath.Join(base, "JulesSolutions", "setup-state.json"), nil
}

// The program's keys.
const (
	keyInstaller = "installer"
	keyConsent   = "consent"
	keyStages    = "stages"
	keyUndo      = "undo"
)

var programKeys = []string{keyInstaller, keyConsent, keyStages, keyUndo}

// Support modes her consent can record (the consent page's three choices).
const (
	SupportOnRequest = "auf-anfrage"
	SupportStanding  = "staendig"
	SupportNone      = "nicht"
)

// Stage states in "stages" (contracts.md section 5).
const (
	StageDone    = "done"
	StagePartial = "partial" // started and not finished
	StageWaiting = "waiting" // its own part is done; another part waits: for an admin, or for a later version
)

// Consent is her answer on page 4, as the record keeps it.
type Consent struct {
	At            string `json:"at"`      // RFC 3339
	Catalog       string `json:"catalog"` // the sha256 of the text catalog she read (i18n.Catalog.Version)
	Support       string `json:"support"`
	LeavesPCShown bool   `json:"leaves_pc_shown"`
}

// NewConsent is her consent at t, in UTC and RFC 3339.
func NewConsent(t time.Time, catalog, support string, leavesPCShown bool) *Consent {
	return &Consent{At: t.UTC().Format(time.RFC3339), Catalog: catalog, Support: support, LeavesPCShown: leavesPCShown}
}

// Time is when she consented. It accepts any RFC 3339 form, because a PowerShell 7 round trip of the file may
// re-format the string (contracts section 5).
func (c *Consent) Time() (time.Time, error) { return time.Parse(time.RFC3339Nano, c.At) }

// Undo is an undo that began and has not finished: written before its first step, and taken away only by the one that
// finishes. A start that finds it goes to page 10 and offers to finish it.
type Undo struct {
	Started string `json:"started"` // RFC 3339
}

// NewUndo is an undo that begins at t, in UTC and RFC 3339.
func NewUndo(t time.Time) *Undo { return &Undo{Started: t.UTC().Format(time.RFC3339)} }

// Time is when it began; the zero time when the record does not say it in a form that reads.
func (u *Undo) Time() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, u.Started)
	return t
}

// undoOf reads the undo key. Whatever stands there, an undo was begun: a value of another shape is one without a time.
func undoOf(raw json.RawMessage) *Undo {
	var u Undo
	_ = json.Unmarshal(raw, &u)
	return &u
}

func (c *Consent) check() error {
	if _, err := c.Time(); err != nil {
		return fmt.Errorf("setupstate: consent time %q is not RFC 3339", c.At)
	}
	switch c.Support {
	case SupportOnRequest, SupportStanding, SupportNone:
	default:
		return fmt.Errorf("setupstate: support %q is not a choice of the consent page", c.Support)
	}
	if c.Catalog == "" {
		return errors.New("setupstate: the consent names no catalog version")
	}
	return nil
}

// Record is the program's keys. Installer and Stages left empty, and Consent and Undo left nil, are not written; one
// Update had read and f emptied is taken out of the file.
type Record struct {
	Installer string
	Consent   *Consent
	Stages    map[string]string
	Undo      *Undo
	// Removed: Consent.Support says «nicht einrichten» because of the note of her Start-menu window, and the file still
	// says otherwise. Read sets it; it is not written.
	Removed bool
}

// Result says what Update did beside the write.
type Result struct {
	// MovedAside is where a record that did not parse as a JSON object went, before a fresh one was written.
	// Empty when there was none.
	MovedAside string
}

// member is one property of the file's top-level object, its value as found.
type member struct {
	name string
	raw  json.RawMessage
}

// Update reads the record at path, lets f change the program's keys, and writes it back atomically. Every other
// property keeps its value and its place. A missing or empty file starts empty. A file that is not a JSON object is
// renamed aside in the same folder, never deleted, and the record starts empty: the engine would start fresh on it
// too (Get-SetupState), and moving it keeps what was there.
func Update(path string, f func(r *Record) error) (Result, error) {
	var res Result
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("setupstate: read %s: %w", path, err)
	}
	members, perr := parseObject(data)
	if perr != nil {
		aside := asideName(path, time.Now())
		if err := rename(path, aside); err != nil {
			return res, fmt.Errorf("setupstate: %s is not a JSON object (%v) and could not be moved aside: %w", path, perr, err)
		}
		res.MovedAside, members = aside, nil
	}
	r := Record{Stages: map[string]string{}}
	for _, m := range members {
		switch m.name {
		case keyInstaller:
			_ = json.Unmarshal(m.raw, &r.Installer) // not a string: replaced below if f sets it
		case keyConsent:
			var c Consent
			if json.Unmarshal(m.raw, &c) == nil {
				r.Consent = &c
			}
		case keyStages:
			_ = json.Unmarshal(m.raw, &r.Stages)
			if r.Stages == nil {
				r.Stages = map[string]string{}
			}
		case keyUndo:
			r.Undo = undoOf(m.raw)
		}
	}
	before := r.snapshot()
	if err := f(&r); err != nil {
		return res, err
	}
	after := r.snapshot()
	for _, k := range programKeys {
		v, ok := after[k]
		if _, was := before[k]; !ok && was {
			members = remove(members, k)
			continue
		}
		if !ok || bytes.Equal(v, before[k]) && has(members, k) {
			continue // unchanged: the file keeps its own bytes for it
		}
		if k == keyConsent {
			if err := r.Consent.check(); err != nil {
				return res, err
			}
		}
		members = set(members, k, v)
	}
	out, err := encode(members)
	if err != nil {
		return res, err
	}
	if err := writeAtomic(path, out); err != nil {
		return res, err
	}
	// The note goes once the record says so itself, or when it is about a consent that is gone or older. Where there was
	// none, nothing goes: her window may write one right now.
	old := r.Consent == nil || r.Consent.Support == SupportNone
	if !old {
		noted, since := removedSince(path, r.Consent)
		old = noted && !since
	}
	if old {
		_ = removeFile(removalPath(path))
	}
	return res, nil
}

// Read returns the program's keys of the record at path without writing anything. A missing or empty file is an
// empty record; a file that is not a JSON object is an error (Update moves such a file aside, Read leaves it). A key
// whose value does not have the program's shape reads as absent, as Update reads it.
//
// Support access that she removed after her consent reads as not chosen, whatever the file says (NoteRemoval).
func Read(path string) (Record, error) {
	r := Record{Stages: map[string]string{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("setupstate: read %s: %w", path, err)
	}
	members, err := parseObject(data)
	if err != nil {
		return r, fmt.Errorf("setupstate: %s is not a JSON object: %w", path, err)
	}
	for _, m := range members {
		switch m.name {
		case keyInstaller:
			_ = json.Unmarshal(m.raw, &r.Installer)
		case keyConsent:
			var c Consent
			if json.Unmarshal(m.raw, &c) == nil && c.check() == nil {
				r.Consent = &c
			}
		case keyStages:
			var st map[string]string
			if json.Unmarshal(m.raw, &st) == nil && st != nil {
				r.Stages = st
			}
		case keyUndo:
			r.Undo = undoOf(m.raw)
		}
	}
	if r.Consent != nil && r.Consent.Support != SupportNone {
		if _, since := removedSince(path, r.Consent); since {
			r.Consent.Support, r.Removed = SupportNone, true
		}
	}
	return r, nil
}

// snapshot encodes the keys the record holds; an empty one is absent.
func (r *Record) snapshot() map[string]json.RawMessage {
	s := map[string]json.RawMessage{}
	if r.Installer != "" {
		s[keyInstaller], _ = json.Marshal(r.Installer)
	}
	if r.Consent != nil {
		s[keyConsent], _ = json.Marshal(r.Consent)
	}
	if len(r.Stages) > 0 {
		s[keyStages], _ = json.Marshal(r.Stages) // map keys sorted: stable
	}
	if r.Undo != nil {
		s[keyUndo], _ = json.Marshal(r.Undo)
	}
	return s
}

func has(ms []member, name string) bool {
	for _, m := range ms {
		if m.name == name {
			return true
		}
	}
	return false
}

// remove takes a property out.
func remove(ms []member, name string) []member {
	return slices.DeleteFunc(ms, func(m member) bool { return m.name == name })
}

// set replaces a property's value in place, or appends it.
func set(ms []member, name string, raw json.RawMessage) []member {
	for i := range ms {
		if ms[i].name == name {
			ms[i].raw = raw
			return ms
		}
	}
	return append(ms, member{name: name, raw: raw})
}

// parseObject reads a JSON object's properties in their order. Empty input (or a byte-order mark and white space
// only) is an empty object.
func parseObject(data []byte) ([]member, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	var ms []member
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, ok := tok.(string)
		if !ok {
			return nil, errors.New("a property name is not a string")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		ms = append(ms, member{name: name, raw: raw})
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("more after the object")
	}
	return ms, nil
}

// encode writes the properties as one indented JSON object. Values keep their text: json.Indent changes white
// space only.
func encode(ms []member) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		name, err := json.Marshal(m.name)
		if err != nil {
			return nil, err
		}
		b.Write(name)
		b.WriteByte(':')
		b.Write(m.raw)
	}
	b.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, b.Bytes(), "", "  "); err != nil {
		return nil, fmt.Errorf("setupstate: encode: %w", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// asideName is where an unreadable record goes: setup-state.unreadable-<UTC time>.json beside it.
func asideName(path string, now time.Time) string {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	return base + ".unreadable-" + now.UTC().Format("20060102T150405Z") + ext
}

// Hooks for the tests: the rename, the write of the bytes into the temp file, and the removal of her window's note.
var (
	rename     = os.Rename
	writeData  = func(w io.Writer, b []byte) error { _, err := w.Write(b); return err }
	removeFile = os.Remove
)

// writeAtomic writes data to a temp file in path's folder, then renames it over path. Until the rename the old file
// stays as it was; a failure leaves it and removes the temp file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("setupstate: create %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".setup-state-*.tmp")
	if err != nil {
		return fmt.Errorf("setupstate: temp file in %s: %w", dir, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("setupstate: write %s: %w", path, err)
	}
	if err := writeData(f, data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("setupstate: write %s: %w", path, err)
	}
	if err := rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("setupstate: replace %s: %w", path, err)
	}
	return nil
}
