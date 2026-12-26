package support

import (
	"errors"
	"testing"
)

// The gate's folder answers; the service is asked only where the folder does not, and what nobody answers is an error,
// never a no.
func TestInstalled(t *testing.T) {
	say := func(there bool, err error) func() (bool, error) { return func() (bool, error) { return there, err } }
	denied := errors.New("access denied")
	never := func() (bool, error) { t.Error("the service is asked although the folder answered"); return false, nil }
	for name, c := range map[string]struct {
		folder, service func() (bool, error)
		want, fails     bool
	}{
		"the folder is there":                 {say(true, nil), never, true, false},
		"no folder":                           {say(false, nil), never, false, false},
		"set up by another person":            {say(false, denied), say(true, nil), true, false},
		"another person's folder, no service": {say(false, denied), say(false, nil), false, false},
		"neither answers":                     {say(false, denied), say(false, denied), false, true},
	} {
		if got, err := isInstalled(c.folder, c.service); got != c.want || (err != nil) != c.fails {
			t.Errorf("%s: %v, %v; want %v, an error %v", name, got, err, c.want, c.fails)
		}
	}
}

// On this PC the question itself needs no administrator: it answers without an error.
func TestInstalledAsksWithoutRights(t *testing.T) {
	if _, err := serviceThere(); err != nil {
		t.Errorf("the service: %v", err)
	}
	if _, err := Installed(); err != nil {
		t.Errorf("Installed: %v", err)
	}
	if _, err := EntryThere(); err != nil {
		t.Errorf("the Start-menu entry: %v", err)
	}
}
