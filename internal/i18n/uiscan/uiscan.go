// Package uiscan finds visible text in the window's source that does not come
// from the catalog (REQ-GI-002: every visible string comes from the catalog).
//
// It reads three kinds of file:
//   - Go: every string literal that reads as prose and is not a catalog key,
//     except literals handed to fmt.Errorf, errors.New, log and slog, which go
//     to the log file and never to her screen;
//   - HTML: every text node with a letter outside <script> and <style>, and
//     the visible attributes title, alt, placeholder and aria-label when they
//     hold a letter;
//   - JavaScript: every string or template literal that reads as prose.
//
// "Reads as prose" is a heuristic: two words separated by whitespace, or one
// capitalised word. A lower-case single word ("weiter") in Go or JavaScript is
// not caught; the pages put no text in Go or JavaScript literals at all, so the
// heuristic is a backstop, not the design.
package uiscan

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Finding is one piece of visible text outside the catalog.
type Finding struct {
	File string
	Line int
	Text string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: %q", f.File, f.Line, f.Text)
}

var (
	twoWords   = regexp.MustCompile(`\p{L}{2,}[ \t\n]+\p{L}{2,}`)
	capitalRun = regexp.MustCompile(`^\p{Lu}\p{Ll}+[.!?:]?$`)
	anyLetter  = regexp.MustCompile(`\p{L}`)
)

// IsProse reports whether s reads like visible text.
func IsProse(s string) bool {
	s = strings.TrimSpace(s)
	return twoWords.MatchString(s) || capitalRun.MatchString(s)
}

// logCalls are the callees whose string arguments go to the log, not the screen.
var logCalls = map[string]map[string]bool{
	"fmt":    {"Errorf": true},
	"errors": {"New": true},
	"log":    nil, // every function
	"slog":   nil,
}

// ScanGo scans one Go source file. isKey reports catalog keys, which are allowed.
func ScanGo(path string, src []byte, isKey func(string) bool) ([]Finding, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	skip := map[*ast.BasicLit]bool{}
	for _, imp := range file.Imports {
		skip[imp.Path] = true
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if x.Tag != nil {
				skip[x.Tag] = true
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			funcs, known := logCalls[pkg.Name]
			if !known || (funcs != nil && !funcs[sel.Sel.Name]) {
				return true
			}
			for _, arg := range x.Args {
				ast.Inspect(arg, func(m ast.Node) bool {
					if lit, ok := m.(*ast.BasicLit); ok {
						skip[lit] = true
					}
					return true
				})
			}
		}
		return true
	})
	var out []Finding
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING || skip[lit] {
			return true
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		if isKey != nil && isKey(s) {
			return true
		}
		if IsProse(s) {
			out = append(out, Finding{File: path, Line: fset.Position(lit.Pos()).Line, Text: s})
		}
		return true
	})
	return out, nil
}

var visibleAttrs = map[string]bool{"title": true, "alt": true, "placeholder": true, "aria-label": true, "value": true}

// ScanHTML scans one HTML file.
func ScanHTML(path string, src []byte) ([]Finding, error) {
	z := html.NewTokenizer(bytes.NewReader(src))
	var out []Finding
	line := 1
	inRaw := 0
	for {
		tt := z.Next()
		raw := z.Raw()
		switch tt {
		case html.ErrorToken:
			return out, nil
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			if tt == html.StartTagToken && (string(name) == "script" || string(name) == "style") {
				inRaw++
			}
			for hasAttr {
				var k, v []byte
				k, v, hasAttr = z.TagAttr()
				if visibleAttrs[string(k)] && anyLetter.Match(v) {
					out = append(out, Finding{File: path, Line: line, Text: string(v)})
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if (string(name) == "script" || string(name) == "style") && inRaw > 0 {
				inRaw--
			}
		case html.TextToken:
			if inRaw == 0 {
				t := strings.TrimSpace(string(z.Text()))
				if anyLetter.MatchString(t) {
					out = append(out, Finding{File: path, Line: line, Text: t})
				}
			}
		}
		line += bytes.Count(raw, []byte("\n"))
	}
}

// jsDirectives are string literals JavaScript reads as instructions, never shown.
var jsDirectives = map[string]bool{"use strict": true}

// ScanJS scans one JavaScript file: string and template literals, comments skipped.
func ScanJS(path string, src []byte) []Finding {
	var out []Finding
	s := string(src)
	line := 1
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\n':
			line++
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i < len(s) && s[i] != '\n' {
				i++
			}
			line++
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return out
			}
			line += strings.Count(s[i:i+2+end+2], "\n")
			i += 2 + end + 1
		case c == '"' || c == '\'' || c == '`':
			start := line
			var b strings.Builder
			j := i + 1
			for ; j < len(s) && s[j] != c; j++ {
				if s[j] == '\\' && j+1 < len(s) {
					j++
					b.WriteByte(s[j])
					continue
				}
				if c == '`' && s[j] == '$' && j+1 < len(s) && s[j+1] == '{' {
					// skip the expression; its own literals are not scanned
					depth := 0
					for ; j < len(s); j++ {
						if s[j] == '{' {
							depth++
						} else if s[j] == '}' {
							depth--
							if depth == 0 {
								break
							}
						}
					}
					b.WriteByte(' ')
					continue
				}
				if s[j] == '\n' {
					line++
				}
				b.WriteByte(s[j])
			}
			if IsProse(b.String()) && !jsDirectives[b.String()] {
				out = append(out, Finding{File: path, Line: start, Text: b.String()})
			}
			i = j
		}
	}
	return out
}

// walk calls f for every file ScanDir reads: .go (tests excluded), .html and
// .js, skipping testdata directories.
func walk(root string, f func(p string) error) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(p)
		if ext != ".go" && ext != ".html" && ext != ".js" {
			return nil
		}
		if strings.HasSuffix(p, "_test.go") {
			return nil
		}
		return f(p)
	})
}

// Files lists the files ScanDir reads below root, as slash paths relative to root.
func Files(root string) (map[string]bool, error) {
	out := map[string]bool{}
	err := walk(root, func(p string) error {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = true
		return nil
	})
	return out, err
}

// ScanDir walks root and scans every .go file (tests excluded), .html and .js
// file below it, skipping testdata directories.
func ScanDir(root string, isKey func(string) bool) ([]Finding, error) {
	var out []Finding
	err := walk(root, func(p string) error {
		ext := filepath.Ext(p)
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		switch ext {
		case ".go":
			f, err := ScanGo(p, src, isKey)
			if err != nil {
				return err
			}
			out = append(out, f...)
		case ".html":
			f, err := ScanHTML(p, src)
			if err != nil {
				return err
			}
			out = append(out, f...)
		case ".js":
			out = append(out, ScanJS(p, src)...)
		}
		return nil
	})
	return out, err
}
