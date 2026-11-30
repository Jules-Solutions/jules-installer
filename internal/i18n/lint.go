package i18n

import (
	"fmt"
	"regexp"
	"strings"
)

// Problem is one style finding in a catalog text.
type Problem struct {
	Key     Key
	Variant Address
	Msg     string
}

func (p Problem) String() string {
	return fmt.Sprintf("%s.%s: %s", p.Key, p.Variant, p.Msg)
}

// englishWords are common English interface words that are not German words.
// A catalog text holding one as a whole word is most likely an English string.
var englishWords = []string{
	"the", "and", "you", "your", "click", "please", "install", "installing",
	"cancel", "next", "back", "error", "done", "continue", "here", "download now",
}

var englishRE = regexp.MustCompile(`(?i)\b(` + strings.Join(englishWords, "|") + `)\b`)

// Lint checks the house style of every text: Swiss spelling (no sharp s), no
// em dash, no English interface words. Parse already refused structural faults;
// Lint finds what is valid but wrong. The tests require it to return nothing.
func (c *Catalog) Lint() []Problem {
	var out []Problem
	for _, k := range c.Keys() {
		v := c.texts[k]
		for _, a := range Addresses {
			text := v.get(a)
			if strings.ContainsRune(text, 'ß') {
				out = append(out, Problem{k, a, "sharp s; Swiss spelling uses ss"})
			}
			if strings.ContainsRune(text, '—') {
				out = append(out, Problem{k, a, "em dash"})
			}
			if m := englishRE.FindString(text); m != "" {
				out = append(out, Problem{k, a, fmt.Sprintf("English word %q", m)})
			}
		}
	}
	return out
}
