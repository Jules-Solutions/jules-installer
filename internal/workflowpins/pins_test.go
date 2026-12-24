// Package workflowpins checks the GitHub workflows: every action they use is
// pinned to a full commit sha, with the release it is in a comment beside it,
// Go and GoReleaser stand at one exact version everywhere, so a workflow runs
// what was reviewed and nothing newer, and a release waits for the tests
// (gate_test.go).
//
// Whether a sha is the commit of the release beside it is not checked here:
// that needs the network. Whoever changes a pin compares it with the tag.
package workflowpins

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// `uses:` as a step key (`- uses:`) or a job key (reusable workflow).
	usesLine = regexp.MustCompile(`^(\s*(?:-\s+)?)uses:\s*(.*)$`)
	// The key in any other form, in quotes or in braces, is refused.
	usesKey = regexp.MustCompile(`(?:^|[\s{,"'])uses["']?\s*:`)
	// owner/repo[/path]@<40 hex>, whitespace, then `# v1.2.3` (anything may
	// follow the version).
	pinnedAction = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(?:/[^@\s]+)?@[0-9a-f]{40}\s+#\s*v\d+(?:\.\d+)*\b`)
	// docker://image@sha256:<64 hex>
	pinnedDocker = regexp.MustCompile(`^docker://[^@\s]+@sha256:[0-9a-f]{64}(?:\s|$)`)
)

// tools are the versions a workflow installs: the action that installs one,
// the key it takes the version under, and the form of an exact one.
var tools = []struct {
	name, action string
	key, exact   *regexp.Regexp
}{
	{"Go", "actions/setup-go@", regexp.MustCompile(`^\s*go-version:\s*["']?([^"'\s#]+)`), regexp.MustCompile(`^\d+\.\d+\.\d+$`)},
	{"GoReleaser", "goreleaser/goreleaser-action@", regexp.MustCompile(`^\s*version:\s*["']?([^"'\s#]+)`), regexp.MustCompile(`^v\d+\.\d+\.\d+$`)},
}

// checkUses returns "" when the value of a `uses:` key is pinned, else why not.
func checkUses(value string) string {
	v := strings.TrimSpace(value)
	// Quotes around the reference: "owner/repo@sha" # v1
	if len(v) > 0 && (v[0] == '"' || v[0] == '\'') {
		q := v[0]
		if end := strings.IndexByte(v[1:], q); end >= 0 {
			v = v[1:1+end] + v[2+end:]
		}
	}
	switch {
	case v == "":
		return "empty uses"
	case strings.HasPrefix(v, "./.github/"):
		return "" // an action or workflow in this repository: read here too
	case strings.HasPrefix(v, "docker://"):
		if pinnedDocker.MatchString(v) {
			return ""
		}
		return "docker image not pinned by @sha256:<64 hex>"
	case pinnedAction.MatchString(v):
		return ""
	default:
		return "not pinned as owner/repo@<40-hex commit sha>  # vX.Y.Z"
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// source is one workflow, or one action of this repository.
type source struct {
	name  string // from the root, with slashes
	lines []string
}

// sources reads every workflow and every action of the repository at root.
func sources(root string) ([]source, error) {
	var out []source
	for _, dir := range []string{"workflows", "actions"} {
		err := filepath.WalkDir(filepath.Join(root, ".github", dir), func(p string, d fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if ext := filepath.Ext(p); d.IsDir() || ext != ".yml" && ext != ".yaml" {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			out = append(out, source{filepath.ToSlash(rel), split(string(data))})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func split(s string) []string { return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }

func indent(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

func comment(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "#") }

// step is the lines of the step whose `uses:` is at line i, the key in column col.
func step(lines []string, i, col int) []string {
	from, to := i, i+1
	for from > 0 && !strings.HasPrefix(strings.TrimLeft(lines[from], " "), "- ") {
		from--
	}
	for to < len(lines) && (strings.TrimSpace(lines[to]) == "" || indent(lines[to]) >= col) {
		to++
	}
	return lines[from:to]
}

// pinFaults names every `uses:` that is not pinned, every tool without one
// exact version, and every tool that stands at two. seen counts what was
// looked at: "uses" and each tool's name.
func pinFaults(srcs []source) (faults []string, seen map[string]int) {
	seen = map[string]int{}
	first := map[string]string{}
	for _, s := range srcs {
		for i, line := range s.lines {
			m := usesLine.FindStringSubmatch(line)
			if m == nil && !comment(line) && usesKey.MatchString(line) {
				faults = append(faults, fmt.Sprintf("%s:%d: write uses: on a line of its own, without quotes: %s", s.name, i+1, strings.TrimSpace(line)))
			}
			if m == nil || comment(line) {
				continue
			}
			seen["uses"]++
			at := fmt.Sprintf("%s:%d", s.name, i+1)
			if why := checkUses(m[2]); why != "" {
				faults = append(faults, fmt.Sprintf("%s: %s: %s", at, why, strings.TrimSpace(line)))
			}
			for _, tool := range tools {
				if !strings.HasPrefix(strings.TrimLeft(m[2], `"'`), tool.action) {
					continue
				}
				seen[tool.name]++
				version := ""
				for _, l := range step(s.lines, i, len(m[1])) {
					if k := tool.key.FindStringSubmatch(l); k != nil {
						version = k[1]
					}
				}
				if !tool.exact.MatchString(version) {
					faults = append(faults, fmt.Sprintf("%s: %s has the version %q, not one exact version", at, tool.name, version))
					continue
				}
				if first[tool.name] == "" {
					first[tool.name] = version
				}
				if version != first[tool.name] {
					faults = append(faults, fmt.Sprintf("%s: %s %s, elsewhere %s", at, tool.name, version, first[tool.name]))
				}
			}
		}
	}
	return faults, seen
}

func TestWorkflowsArePinned(t *testing.T) {
	srcs, err := sources(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	faults, seen := pinFaults(srcs)
	for _, f := range faults {
		t.Error(f)
	}
	for _, what := range []string{"uses", "Go", "GoReleaser"} {
		if seen[what] == 0 {
			t.Errorf("no workflow with %s found: nothing was checked", what)
		}
	}
}

// Each fault planted in the repository's own workflows is found.
func TestPinFaultsAreFound(t *testing.T) {
	const at = "@40f1582b2485089dde7abd97c1529aa768e1baff  # v5.6.0"
	for _, c := range []struct{ name, file, old, new, want string }{
		{"an action at its tag", "release.yml", "setup-go" + at, "setup-go@v5", "not pinned"},
		{"an action in braces", "integration.yml", "    steps:\n", "    steps:\n      - {uses: actions/cache@v4}\n", "on a line of its own"},
		{"an action in braces, not first", "integration.yml", "    steps:\n", "    steps:\n      - {name: x, uses: actions/cache@v4}\n", "on a line of its own"},
		{"the key in quotes", "integration.yml", "    steps:\n", "    steps:\n      - \"uses\": actions/cache@v4\n", "on a line of its own"},
		{"an action of ours elsewhere", "integration.yml", "    steps:\n", "    steps:\n      - uses: ./tools/action\n", "not pinned"},
		{"GoReleaser at latest", "release.yml", `version: "v2.20.6"`, "version: latest", `GoReleaser has the version "latest"`},
		{"no GoReleaser version", "release.yml", `          version: "v2.20.6"` + "\n", "", `GoReleaser has the version ""`},
		{"no Go version", "integration.yml", `          go-version: "1.26.12"` + "\n", "", `Go has the version ""`},
		{"Go without its last number", "integration.yml", `"1.26.12"`, `"1.26"`, `Go has the version "1.26"`},
		{"another Go in the release", "release.yml", `"1.26.12"`, `"1.26.11"`, "elsewhere"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srcs, err := sources(repoRoot(t))
			if err != nil {
				t.Fatal(err)
			}
			planted := false
			for i, s := range srcs {
				if s.name == ".github/workflows/"+c.file {
					text := strings.Join(s.lines, "\n")
					changed := strings.Replace(text, c.old, c.new, 1)
					planted, srcs[i].lines = changed != text, split(changed)
				}
			}
			if !planted {
				t.Fatalf("%q is not in %s: the fault was not planted", c.old, c.file)
			}
			faults, _ := pinFaults(srcs)
			if !strings.Contains(strings.Join(faults, "\n"), c.want) {
				t.Errorf("faults %q; want one with %q", faults, c.want)
			}
		})
	}
}

// An action of our own is read like a workflow.
func TestOwnActionsAreRead(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".github", "actions", "build")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "action.yml"), []byte("runs:\n  using: composite\n  steps:\n    - uses: actions/checkout@v4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcs, err := sources(root)
	if err != nil {
		t.Fatal(err)
	}
	if faults, _ := pinFaults(srcs); len(faults) != 1 || !strings.HasPrefix(faults[0], ".github/actions/build/action.yml:4: not pinned") {
		t.Errorf("faults %q; want the one unpinned action", faults)
	}
}

func TestCheckUses(t *testing.T) {
	sha := "11d5960a326750d5838078e36cf38b85af677262"
	ok := []string{
		"actions/checkout@" + sha + "  # v4.4.0",
		"actions/checkout@" + sha + " # v4",
		"github/codeql-action/init@" + sha + "  # v3.28.0",
		`"actions/checkout@` + sha + `"  # v4.4.0`,
		"./.github/workflows/test.yml",
		"./.github/actions/setup",
		"docker://alpine@sha256:" + strings.Repeat("a", 64),
	}
	bad := []string{
		"actions/checkout@v4",
		"actions/checkout@v4.4.0  # v4.4.0",
		"actions/checkout@main",
		"actions/checkout@" + sha,                // no version comment
		"actions/checkout@" + sha + "  # main",   // comment is no version
		"actions/checkout@" + sha[:39] + " # v4", // short sha
		"actions/checkout@" + strings.ToUpper(sha) + " # v4",
		"docker://alpine:3.20",
		"docker://alpine",
		"./tools/action", // not read by sources
		"",
	}
	for _, v := range ok {
		if why := checkUses(v); why != "" {
			t.Errorf("checkUses(%q) refused (%s), want accepted", v, why)
		}
	}
	for _, v := range bad {
		if checkUses(v) == "" {
			t.Errorf("checkUses(%q) accepted, want refused", v)
		}
	}
}
