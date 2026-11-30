// Package secret holds her platform key in memory only (design section 4.4):
// from the code exchange on page 2 until it is in her key store on page 5.
//
// A Secret never prints (every fmt verb shows "<secret>"), never marshals to
// JSON or text, and is wiped when it is no longer needed. Hold it as *Secret:
// a value copy inside a struct with unexported fields would print its bytes.
//
// Best effort, stated plainly: the Go runtime may keep copies the program
// cannot reach (a header string for net/http, garbage not yet collected).
// This package makes sure the installer itself never makes a string copy, a
// file, a log line or an argument out of the key.
package secret

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
)

const redacted = "<secret>"

// ErrNotSerialisable is returned by MarshalJSON and MarshalText.
var ErrNotSerialisable = errors.New("secret: a key is never serialised")

// Secret is a key held in memory. A nil *Secret is empty.
type Secret struct{ b []byte }

// New takes ownership of b: the caller must not keep, reuse or print it.
func New(b []byte) *Secret { return &Secret{b: b} }

// Bytes lends the key's bytes to a caller that writes them to a pipe or
// compares them. The caller must not keep them.
func (s *Secret) Bytes() []byte {
	if s == nil {
		return nil
	}
	return s.b
}

// Len is the key's length in bytes.
func (s *Secret) Len() int { return len(s.Bytes()) }

// Empty reports whether there is no key (nil, wiped or zero length).
func (s *Secret) Empty() bool { return s.Len() == 0 }

// Equal compares the key with b in constant time.
func (s *Secret) Equal(b []byte) bool {
	k := s.Bytes()
	return len(k) == len(b) && len(k) > 0 && subtle.ConstantTimeCompare(k, b) == 1
}

// Wipe overwrites the key with zeros and drops it.
func (s *Secret) Wipe() {
	if s == nil {
		return
	}
	Zero(s.b)
	s.b = nil
}

// Zero overwrites b with zeros: for buffers that held the key on the way in
// or out (an HTTP body, a pipe's input, a program's answer).
func Zero(b []byte) { clear(b) }

// String, GoString and Format make every fmt verb print "<secret>".
func (Secret) String() string { return redacted }

// GoString is the %#v form.
func (Secret) GoString() string { return redacted }

// Format handles every verb, %x and %q included.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// MarshalJSON refuses: a key is never serialised.
func (Secret) MarshalJSON() ([]byte, error) { return nil, ErrNotSerialisable }

// MarshalText refuses: a key is never serialised.
func (Secret) MarshalText() ([]byte, error) { return nil, ErrNotSerialisable }
