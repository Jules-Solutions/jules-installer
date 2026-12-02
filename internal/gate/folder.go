package gate

import (
	"errors"
	"fmt"
)

// AdministratorsSID is BUILTIN\Administrators.
const AdministratorsSID = "S-1-5-32-544"

// Security is what the service reads about a folder or file of its own
// before it trusts it.
type Security struct {
	Path      string
	IsDir     bool
	Reparse   bool     // a junction, symbolic link or other reparse point
	Owner     string   // the owner's SID
	Links     uint32   // files: the hard-link count
	Protected bool     // folders: the DACL does not inherit from the parent
	Grantees  []string // folders: every SID an allow ACE names
	// OtherAllows counts allow ACEs of any type but the plain one (callback,
	// object, compound): their SID or condition is not checked, so any refuses.
	OtherAllows int
}

// ErrUntrusted: a folder or file of the gate failed the check at start.
var ErrUntrusted = errors.New("not trusted")

// trusted reports whether a SID may own the gate's folders or be granted
// access to the gate folder: SYSTEM and Administrators, never her.
func trusted(sid string) bool { return sid == LocalSystemSID || sid == AdministratorsSID }

// CheckRoot checks %ProgramData%\Jules Solutions\: no reparse point, owned
// by SYSTEM or Administrators. ProgramData is user-creatable, so anything
// else may be a folder she or a program planted before setup.
func CheckRoot(s Security) error {
	switch {
	case !s.IsDir:
		return fmt.Errorf("%s is not a folder: %w", s.Path, ErrUntrusted)
	case s.Reparse:
		return fmt.Errorf("%s is a reparse point: %w", s.Path, ErrUntrusted)
	case !trusted(s.Owner):
		return fmt.Errorf("%s is owned by %s, not SYSTEM or Administrators: %w", s.Path, s.Owner, ErrUntrusted)
	}
	return nil
}

// CheckGateDir checks the gate folder: as the root, plus a protected DACL
// whose allow entries name only SYSTEM and Administrators.
func CheckGateDir(s Security) error {
	if err := CheckRoot(s); err != nil {
		return err
	}
	if !s.Protected {
		return fmt.Errorf("%s inherits its DACL: %w", s.Path, ErrUntrusted)
	}
	if s.OtherAllows > 0 {
		return fmt.Errorf("%s has %d allow entries of a type other than the plain one: %w", s.Path, s.OtherAllows, ErrUntrusted)
	}
	for _, g := range s.Grantees {
		if !trusted(g) {
			return fmt.Errorf("%s grants access to %s: %w", s.Path, g, ErrUntrusted)
		}
	}
	return nil
}

// CheckGateFile checks a file the gate reads or replaces (config.json,
// state.json): no reparse point and no second hard link.
func CheckGateFile(s Security) error {
	switch {
	case s.IsDir:
		return fmt.Errorf("%s is a folder: %w", s.Path, ErrUntrusted)
	case s.Reparse:
		return fmt.Errorf("%s is a reparse point: %w", s.Path, ErrUntrusted)
	case s.Links > 1:
		return fmt.Errorf("%s has %d hard links: %w", s.Path, s.Links, ErrUntrusted)
	}
	return nil
}
