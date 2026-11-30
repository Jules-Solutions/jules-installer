// Package i18n holds the guided installer's German text catalog and its loader.
//
// Every text the client can see comes from de.toml (REQ-GI-002 of the guided
// installer design). Each text has two variants, "du" and "sie"; the client's
// profile picks one through its address field. There is no English fallback:
// an unknown key or a missing variable is an error, and the tests make sure no
// shipped page reaches one.
package i18n

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

//go:embed de.toml
var catalogTOML []byte

// Address is the client's form of address: "du" or "sie".
type Address string

// The two forms of address. Their values are the variant names in de.toml and
// the values of the profile's address field.
const (
	Du  Address = "du"
	Sie Address = "sie"
)

// Addresses lists both forms, in catalog order.
var Addresses = []Address{Du, Sie}

// ParseAddress accepts "du" or "sie" in any letter case and refuses anything else.
func ParseAddress(s string) (Address, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(Du):
		return Du, nil
	case string(Sie):
		return Sie, nil
	default:
		return "", fmt.Errorf("unknown form of address %q (expected du or sie)", s)
	}
}

// UnmarshalText lets an Address be read straight from JSON or TOML.
func (a *Address) UnmarshalText(b []byte) error {
	v, err := ParseAddress(string(b))
	if err != nil {
		return err
	}
	*a = v
	return nil
}

// MarshalText writes the canonical lower-case form.
func (a Address) MarshalText() ([]byte, error) {
	if _, err := ParseAddress(string(a)); err != nil {
		return nil, err
	}
	return []byte(a), nil
}

// Key names one text in the catalog, for example "willkommen.titel".
type Key string

// Catalog is a parsed, validated text catalog.
type Catalog struct {
	texts   map[Key]variants
	version string
}

type variants struct {
	du, sie string
}

func (v variants) get(a Address) string {
	if a == Sie {
		return v.sie
	}
	return v.du
}

var placeholderRE = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

var (
	defaultOnce sync.Once
	defaultCat  *Catalog
	defaultErr  error
)

// Default returns the embedded catalog, parsed once.
func Default() (*Catalog, error) {
	defaultOnce.Do(func() {
		defaultCat, defaultErr = Parse(catalogTOML)
	})
	return defaultCat, defaultErr
}

// Embedded returns the raw bytes of the embedded catalog.
func Embedded() []byte {
	return bytes.Clone(catalogTOML)
}

// Parse reads a catalog and refuses all of it when any text is malformed:
//   - a table holding "du" or "sie" must hold exactly both, as non-empty strings;
//   - no third field may sit beside them;
//   - both variants must use the same set of {placeholders};
//   - a value that is not a table of variants is refused.
func Parse(data []byte) (*Catalog, error) {
	var root map[string]any
	if _, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&root); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	c := &Catalog{texts: map[Key]variants{}}
	var problems []string
	walk("", root, c.texts, &problems)
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("catalog refused:\n  %s", strings.Join(problems, "\n  "))
	}
	if len(c.texts) == 0 {
		return nil, fmt.Errorf("catalog refused: no texts")
	}
	sum := sha256.Sum256(data)
	c.version = hex.EncodeToString(sum[:])
	return c, nil
}

func walk(prefix string, table map[string]any, out map[Key]variants, problems *[]string) {
	_, hasDu := table[string(Du)]
	_, hasSie := table[string(Sie)]
	if hasDu || hasSie {
		leaf(prefix, table, out, problems)
		return
	}
	for name, v := range table {
		key := name
		if prefix != "" {
			key = prefix + "." + name
		}
		sub, ok := v.(map[string]any)
		if !ok {
			*problems = append(*problems, fmt.Sprintf("%s: a text needs a du and a sie variant, found a bare value", key))
			continue
		}
		walk(key, sub, out, problems)
	}
}

func leaf(key string, table map[string]any, out map[Key]variants, problems *[]string) {
	if key == "" {
		*problems = append(*problems, "the catalog root cannot be a text")
		return
	}
	var vs variants
	ok := true
	for name, v := range table {
		switch Address(name) {
		case Du, Sie:
			s, isStr := v.(string)
			if !isStr {
				*problems = append(*problems, fmt.Sprintf("%s.%s: variant is not a string", key, name))
				ok = false
				continue
			}
			if strings.TrimSpace(s) == "" {
				*problems = append(*problems, fmt.Sprintf("%s.%s: variant is empty", key, name))
				ok = false
				continue
			}
			if Address(name) == Du {
				vs.du = s
			} else {
				vs.sie = s
			}
		default:
			*problems = append(*problems, fmt.Sprintf("%s: unexpected field %q (only du and sie)", key, name))
			ok = false
		}
	}
	for _, a := range Addresses {
		if _, present := table[string(a)]; !present {
			*problems = append(*problems, fmt.Sprintf("%s: missing variant %s", key, a))
			ok = false
		}
	}
	if !ok {
		return
	}
	pd, ps := placeholders(vs.du), placeholders(vs.sie)
	if strings.Join(pd, ",") != strings.Join(ps, ",") {
		*problems = append(*problems, fmt.Sprintf("%s: placeholders differ: du has {%s}, sie has {%s}",
			key, strings.Join(pd, "},{"), strings.Join(ps, "},{")))
		return
	}
	out[Key(key)] = vs
}

func placeholders(s string) []string {
	seen := map[string]bool{}
	for _, m := range placeholderRE.FindAllStringSubmatch(s, -1) {
		seen[m[1]] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Version is the sha256 of the catalog's bytes, recorded with her consent
// (contracts.md section 5, consent.catalog).
func (c *Catalog) Version() string { return c.version }

// Has reports whether key names a text.
func (c *Catalog) Has(k Key) bool {
	_, ok := c.texts[k]
	return ok
}

// Keys returns every key, sorted.
func (c *Catalog) Keys() []Key {
	out := make([]Key, 0, len(c.texts))
	for k := range c.texts {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Raw returns one variant without filling placeholders.
func (c *Catalog) Raw(k Key, a Address) (string, bool) {
	v, ok := c.texts[k]
	if !ok {
		return "", false
	}
	return v.get(a), true
}

// For binds the catalog to one form of address.
func (c *Catalog) For(a Address) View {
	if a != Sie {
		a = Du
	}
	return View{c: c, a: a}
}

// View is the catalog seen in one form of address.
type View struct {
	c *Catalog
	a Address
}

// Address is the form of address this view shows.
func (v View) Address() Address { return v.a }

// Catalog is the catalog behind this view.
func (v View) Catalog() *Catalog { return v.c }

// T returns the text for key with its placeholders filled from vars. It fails
// on an unknown key and on a placeholder without a value; extra vars are ignored.
func (v View) T(k Key, vars map[string]string) (string, error) {
	text, ok := v.c.Raw(k, v.a)
	if !ok {
		return "", fmt.Errorf("catalog: unknown key %q", k)
	}
	var missing []string
	out := placeholderRE.ReplaceAllStringFunc(text, func(m string) string {
		name := m[1 : len(m)-1]
		val, ok := vars[name]
		if !ok {
			missing = append(missing, name)
			return m
		}
		return val
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("catalog: %s needs {%s}", k, strings.Join(missing, "},{"))
	}
	return out, nil
}

// Placeholders lists the {names} a key's text needs.
func (c *Catalog) Placeholders(k Key) []string {
	v, ok := c.texts[k]
	if !ok {
		return nil
	}
	return placeholders(v.du)
}
