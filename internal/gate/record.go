package gate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// RecordVersion is the version of the persisted record's format.
const RecordVersion = 1

// HistoryCap is the number of visits the history keeps.
const HistoryCap = 500

// Record is what the gate persists (in production
// %ProgramData%\Jules Solutions\gate\state.json, Administrators and SYSTEM
// only). It carries her intent, not the machine's state: whether access is
// granted, and the history she sees.
type Record struct {
	V           int     `json:"v"`
	Mode        Mode    `json:"mode"`
	Grant       bool    `json:"grant"`         // auf Anfrage: her yes is in force
	LockedByHer bool    `json:"locked_by_her"` // her Sperren or Trennen; holds across reboots in every mode
	LastClose   string  `json:"last_close,omitempty"`
	Visit       *Visit  `json:"visit,omitempty"` // the visit in progress
	History     []Visit `json:"history"`
	Drift       []Drift `json:"drift,omitempty"` // the last tamper check's findings, shown until repaired
	// AdminActions logs the commands another local administrator sent (her
	// IT on a managed PC), shown in her history.
	AdminActions []AdminAction `json:"admin_actions,omitempty"`
}

// AdminAction is one command another local administrator sent on the pipe.
type AdminAction struct {
	At  time.Time `json:"at"`
	SID string    `json:"sid"`
	Cmd Command   `json:"cmd"`
}

// Visit is one stretch of being connected: from the first connection to the
// end of the last. Each further connection is added as it arrives.
type Visit struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to,omitzero"`
	Conns     []Conn    `json:"conns"`
	EndReason string    `json:"end_reason,omitempty"`
	SeenLive  bool      `json:"seen_live"`  // she was present while it was active, so the banner showed it
	EndedAway bool      `json:"ended_away"` // it ended while she was away
	Acked     bool      `json:"acked"`      // she has seen the "Jules war verbunden" window for it
}

// Conn is one SSH session of jules-support.
type Conn struct {
	ID     string    `json:"id"`     // the session's sshd process id, with its start time
	Remote string    `json:"remote"` // the remote address from the accept line, when known
	From   time.Time `json:"from"`
	To     time.Time `json:"to,omitzero"`
}

// NeedsNotice reports whether the closed visit must be shown to her at her
// next sign-in or unlock: it ended while she was away, or she never saw it live.
func (v Visit) NeedsNotice() bool {
	return !v.To.IsZero() && !v.Acked && (v.EndedAway || !v.SeenLive)
}

// PendingNotices lists the visits for the "Jules war verbunden" window.
func (r Record) PendingNotices() []Visit {
	var out []Visit
	for _, v := range r.History {
		if v.NeedsNotice() {
			out = append(out, v)
		}
	}
	return out
}

func (c Conn) startedAt(now time.Time) Conn {
	if c.From.IsZero() {
		c.From = now
	}
	c.To = time.Time{}
	return c
}

func (v *Visit) has(id string) bool {
	for _, c := range v.Conns {
		if c.ID == id {
			return true
		}
	}
	return false
}

func (v *Visit) end(id string, now time.Time) {
	for i := range v.Conns {
		if v.Conns[i].ID == id && v.Conns[i].To.IsZero() {
			v.Conns[i].To = now
		}
	}
}

func (v *Visit) activeCount() int {
	n := 0
	for _, c := range v.Conns {
		if c.To.IsZero() {
			n++
		}
	}
	return n
}

func (v Visit) clone() Visit {
	v.Conns = append([]Conn(nil), v.Conns...)
	return v
}

// clone is a deep copy, so Step never changes its input.
func (r Record) clone() Record {
	out := r
	if r.Visit != nil {
		v := r.Visit.clone()
		out.Visit = &v
	}
	out.History = make([]Visit, len(r.History))
	for i, v := range r.History {
		out.History[i] = v.clone()
	}
	out.Drift = append([]Drift(nil), r.Drift...)
	out.AdminActions = append([]AdminAction(nil), r.AdminActions...)
	return out
}

// Validate checks a loaded record.
func (r Record) Validate() error {
	if r.V != RecordVersion {
		return fmt.Errorf("record version %d, want %d", r.V, RecordVersion)
	}
	if !r.Mode.Valid() {
		return fmt.Errorf("record mode %q unknown", r.Mode)
	}
	return nil
}

// ErrNoRecord: the record file does not exist (setup has not written it).
var ErrNoRecord = errors.New("gate record missing")

// Store reads and writes the record at Path.
type Store struct {
	Path string
	// replace renames tmp onto Path; tests inject failures. Nil means os.Rename.
	replace func(tmp, path string) error
	// sleep waits between replace attempts; nil means time.Sleep.
	sleep func(time.Duration)
}

// replaceAttempts and replaceWait bound the retries of the final rename: on
// Windows a reader holding the file open makes the rename fail with
// ERROR_ACCESS_DENIED or a sharing violation for a moment.
const (
	replaceAttempts = 20
	replaceWait     = 50 * time.Millisecond
)

// Load reads and validates the record.
func (s Store) Load() (Record, error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, ErrNoRecord
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("record unreadable: %w", err)
	}
	if err := r.Validate(); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Save writes the record atomically: a temp file in the same directory,
// synced, then renamed over the record.
func (s Store) Save(r Record) error {
	r.V = RecordVersion
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	f, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // a no-op once renamed
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	replace, sleep := s.replace, s.sleep
	if replace == nil {
		replace = os.Rename
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	for i := 0; ; i++ {
		err = replace(tmp, s.Path)
		if err == nil || i == replaceAttempts-1 {
			return err
		}
		sleep(replaceWait)
	}
}
