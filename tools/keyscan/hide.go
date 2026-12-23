package main

import "io"

// minBody is the shortest rest of her key that is hidden on its own.
const minBody = 8

// hider passes text on to w with every platform key in it hidden. All output
// goes through one, so no line can show a key: a path holds it when a file or
// a folder is named with it, and so does a system error that names the path.
// Every print is one Write of whole lines, so no key is split across two.
type hider struct {
	w   io.Writer
	key *[]byte // her key's value, once it is read
}

func (h hider) Write(p []byte) (int, error) {
	if _, err := h.w.Write(hide(p, *h.key)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// hide replaces her key, its part after the prefix, and whatever follows the
// prefix as a key does. The letter case does not count: Windows takes a path
// in any case, so a key in one can come in another case than her key has.
func hide(p, key []byte) []byte {
	prefix := []byte(Prefix)
	var body []byte
	if hasFold(key, prefix) && len(key) >= len(prefix)+minBody {
		body = key[len(prefix):]
	}
	out := make([]byte, 0, len(p))
	for i := 0; i < len(p); {
		n, shown := 0, "[redacted]"
		for _, k := range [][]byte{key, body} {
			if len(k) > n && hasFold(p[i:], k) {
				n = len(k)
			}
		}
		if hasFold(p[i:], prefix) {
			end := i + len(prefix)
			for end < len(p) && keyChar(p[end]) {
				end++
			}
			if end-i > len(prefix) {
				n, shown = max(n, end-i), Prefix+"[redacted]"
			}
		}
		if n == 0 {
			out = append(out, p[i])
			i++
			continue
		}
		out = append(out, shown...)
		i += n
	}
	return out
}

// keyChar reports whether b can stand in a platform key after its prefix. The
// auth service makes them of letters and digits; - and _ are taken as well.
func keyChar(b byte) bool {
	return 'a' <= lower(b) && lower(b) <= 'z' || '0' <= b && b <= '9' || b == '-' || b == '_'
}

func lower(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + 'a' - 'A'
	}
	return b
}

// hasFold reports whether p starts with b, in any letter case (ASCII: a key
// has no other letters).
func hasFold(p, b []byte) bool {
	if len(p) < len(b) {
		return false
	}
	for i := range b {
		if lower(p[i]) != lower(b[i]) {
			return false
		}
	}
	return true
}

// countFold counts b in p, in any letter case.
func countFold(p, b []byte) int {
	n := 0
	for i := range p {
		if hasFold(p[i:], b) {
			n++
		}
	}
	return n
}

// wipe overwrites a copy of her key.
func wipe(b []byte) { clear(b) }
