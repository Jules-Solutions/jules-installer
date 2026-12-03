package elevate

import (
	"errors"
	"strings"
)

// The plan's paths are Windows paths, checked the same way on every OS the tests run on: an absolute path with a
// drive letter, backslashes, no "." or ".." segment, no empty segment, no character Windows reserves, no segment
// ending in a dot or a space (Windows would silently strip it, so two different strings could name one folder).
// UNC and \\?\ paths are refused: the elevated phase only ever names local folders.

var errPath = errors.New("path")

// cleanWinPath returns p in one canonical form (drive letter upper case, backslashes, no trailing backslash), or an
// error that names what is wrong with it.
func cleanWinPath(p string) (string, error) {
	if p == "" {
		return "", pathErr("empty")
	}
	p = strings.ReplaceAll(p, "/", `\`)
	if len(p) < 3 || !isLetter(p[0]) || p[1] != ':' || p[2] != '\\' {
		return "", pathErr("not an absolute path with a drive letter")
	}
	segs := strings.Split(p[3:], `\`)
	out := []string{strings.ToUpper(p[:1]) + ":"}
	for i, s := range segs {
		switch {
		case s == "" && i == len(segs)-1:
			continue // one trailing backslash
		case s == "":
			return "", pathErr("an empty segment")
		case s == "." || s == "..":
			return "", pathErr("a relative segment")
		case strings.ContainsAny(s, `<>:"|?*`):
			return "", pathErr("a reserved character")
		case strings.HasSuffix(s, ".") || strings.HasSuffix(s, " "):
			return "", pathErr("a segment ending in a dot or a space")
		}
		for _, r := range s {
			if r < 0x20 {
				return "", pathErr("a control character")
			}
		}
		out = append(out, s)
	}
	if len(out) == 1 {
		return out[0] + `\`, nil
	}
	return strings.Join(out, `\`), nil
}

func pathErr(why string) error { return &pathError{why: why} }

type pathError struct{ why string }

func (e *pathError) Error() string   { return "path: " + e.why }
func (e *pathError) Is(t error) bool { return t == errPath }

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// samePath compares two clean paths the way Windows does (case-insensitive).
func samePath(a, b string) bool { return strings.EqualFold(a, b) }

// strictlyUnder reports whether the clean path p lies inside the clean folder root, not root itself.
func strictlyUnder(root, p string) bool {
	root = strings.TrimSuffix(root, `\`)
	return len(p) > len(root)+1 && strings.EqualFold(p[:len(root)], root) && p[len(root)] == '\\'
}

// firstBelow returns root's child folder that p lies in (C:\Users and C:\Users\anna\x give C:\Users\anna).
func firstBelow(root, p string) string {
	root = strings.TrimSuffix(root, `\`)
	rest := p[len(root)+1:]
	if i := strings.IndexByte(rest, '\\'); i >= 0 {
		rest = rest[:i]
	}
	return root + `\` + rest
}
