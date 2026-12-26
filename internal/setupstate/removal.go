package setupstate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// removal is the note of her Start-menu window: she removes support access.
type removal struct {
	At string `json:"at"` // RFC 3339
}

// removalPath is the note's place, beside the record: setup-state.support-removed.json.
//
// It is a file of its own because the window is a program of its own, and may be at work while the installer runs a step.
// The engine reads the record when a step starts and writes it as a whole later, so what somebody else had put there
// meanwhile would be gone.
//
// The two do not say different things for good: the installer writes «nicht einrichten» into the record itself once
// nothing of the support access is on her PC any more, and Update takes the note away as soon as the record says it, or a
// later consent, or none.
func removalPath(path string) string {
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + ".support-removed" + ext
}

// NoteRemoval notes that she removes support access at t. From then on Read says «nicht einrichten» for the record at
// path, until a later consent. takeBack is for a removal that did not run: what was noted before stands again.
//
// Without a consent that chose support access there is nothing to note, and no file is made.
func NoteRemoval(path string, t time.Time) (takeBack func() error, err error) {
	nothing := func() error { return nil }
	r, err := Read(path)
	if err != nil {
		return nothing, err
	}
	if r.Consent == nil || r.Consent.Support == SupportNone {
		return nothing, nil
	}
	note := removalPath(path)
	before, err := os.ReadFile(note)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nothing, err
	}
	b, err := json.Marshal(removal{At: t.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return nothing, err
	}
	if err := writeAtomic(note, append(b, '\n')); err != nil {
		return nothing, err
	}
	return func() error {
		if before != nil {
			return writeAtomic(note, before)
		}
		if err := os.Remove(note); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil // the installer has taken it over meanwhile
	}, nil
}

// removedSince: there is a note (noted), and she removed support access after this consent (since). A note that does not
// read says nothing.
func removedSince(path string, c *Consent) (noted, since bool) {
	b, err := os.ReadFile(removalPath(path))
	if err != nil {
		return false, false
	}
	var n removal
	if json.Unmarshal(b, &n) != nil {
		return true, false
	}
	at, err := time.Parse(time.RFC3339Nano, n.At)
	if err != nil {
		return true, false
	}
	yes, err := c.Time()
	return true, err == nil && at.After(yes)
}
