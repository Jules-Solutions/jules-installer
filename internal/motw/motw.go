// Package motw reads her name and form of address before sign-in, from the
// Mark of the Web on the downloaded installer (flow.md page 1, revision 4.1).
//
// The download link carries c, a and n (client id, du or Sie, first name).
// Windows records where the file came from in the file's Zone.Identifier
// stream (HostUrl, ReferrerUrl), and the program reads them there. Missing or
// unusable values fall back: "Sie" and no name. From page 2 on, her profile
// is the source.
//
// The hint is trusted only from https://jules.solutions or one of its
// subdomains, and every value is checked: a name a link could abuse ("Ruf
// 0900 ... an") is dropped, because it would stand in the welcome sentence.
package motw

import (
	"bufio"
	"bytes"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Hint is what the download link said. Empty fields were absent or unusable.
type Hint struct {
	Client  string       // the client id, c
	Address i18n.Address // du or sie, a
	Name    string       // her first name, n
	From    string       // HostUrl or ReferrerUrl: where it was read
}

// Empty reports whether the hint carries nothing usable.
func (h Hint) Empty() bool { return h.Client == "" && h.Address == "" && h.Name == "" }

// Domain is the site a hint must come from (or one of its subdomains).
const Domain = "jules.solutions"

// maxName is the longest first name taken (in characters).
const maxName = 30

var clientID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Parse reads a Zone.Identifier stream. HostUrl (the download's own URL) is
// read first, then ReferrerUrl (the page it was started from); the first one
// from Domain that carries any usable value wins.
func Parse(zone []byte) Hint {
	vals := entries(decode(zone))
	for _, k := range []string{"HostUrl", "ReferrerUrl"} {
		if h, ok := fromURL(vals[strings.ToLower(k)]); ok {
			h.From = k
			return h
		}
	}
	return Hint{}
}

// decode turns the stream into text: UTF-16LE when it has the BOM (some
// writers use it), else UTF-8 or ANSI (the URL part is ASCII either way).
func decode(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		return string(utf16.Decode(u))
	}
	return string(bytes.TrimPrefix(b, []byte("\xEF\xBB\xBF")))
}

// entries reads the key=value lines of the [ZoneTransfer] section; keys are
// lower-cased.
func entries(s string) map[string]string {
	out := map[string]string{}
	in := false
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			in = strings.EqualFold(line, "[ZoneTransfer]")
			continue
		}
		if !in {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return out
}

func fromURL(raw string) (Hint, bool) {
	if raw == "" {
		return Hint{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return Hint{}, false
	}
	host := strings.ToLower(u.Hostname())
	if host != Domain && !strings.HasSuffix(host, "."+Domain) {
		return Hint{}, false
	}
	q := u.Query()
	var h Hint
	if c := q.Get("c"); clientID.MatchString(c) {
		h.Client = c
	}
	if a, err := i18n.ParseAddress(q.Get("a")); err == nil {
		h.Address = a
	}
	if n := strings.TrimSpace(q.Get("n")); nameOK(n) {
		h.Name = n
	}
	return h, !h.Empty()
}

// nameOK accepts a first name: letters, with single spaces, hyphens or
// apostrophes between them ("Anna-Lena", "D'Arcy", "Marie Claire"), at most
// maxName characters. Digits, punctuation and markup are refused.
func nameOK(n string) bool {
	if n == "" || !utf8.ValidString(n) || utf8.RuneCountInString(n) > maxName {
		return false
	}
	prevSep := true // no separator first
	for _, r := range n {
		switch {
		case unicode.IsLetter(r):
			prevSep = false
		case r == ' ' || r == '-' || r == '\'' || r == '’':
			if prevSep {
				return false
			}
			prevSep = true
		default:
			return false
		}
	}
	return !prevSep // no separator last
}
