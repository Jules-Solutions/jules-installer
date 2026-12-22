// Package workflowpins holds one test: every action the GitHub workflows use
// is pinned to a full commit sha, with the release it is in a comment beside
// it, so a workflow runs the code that was reviewed and nothing newer.
package workflowpins

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// `uses:` as a step key (`- uses:`) or a job key (reusable workflow).
	usesLine = regexp.MustCompile(`^\s*(?:-\s+)?uses:\s*(.*)$`)
	// owner/repo[/path]@<40 hex>, whitespace, then `# v1.2.3` (anything may
	// follow the version).
	pinnedAction = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(?:/[^@\s]+)?@[0-9a-f]{40}\s+#\s*v\d+(?:\.\d+)*\b`)
	// docker://image@sha256:<64 hex>
	pinnedDocker = regexp.MustCompile(`^docker://[^@\s]+@sha256:[0-9a-f]{64}(?:\s|$)`)
)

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
	case strings.HasPrefix(v, "./"):
		return "" // an action or workflow in this repository: reviewed with it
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

func TestWorkflowActionsArePinned(t *testing.T) {
	root := repoRoot(t)
	var files []string
	for _, pat := range []string{"*.yml", "*.yaml"} {
		m, err := filepath.Glob(filepath.Join(root, ".github", "workflows", pat))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no workflow files found: nothing was checked")
	}
	checked := 0
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(fh)
		n := 0
		for sc.Scan() {
			n++
			line := sc.Text()
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			m := usesLine.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			checked++
			if why := checkUses(m[1]); why != "" {
				t.Errorf("%s:%d: %s: %s", filepath.ToSlash(rel(root, f)), n, why, strings.TrimSpace(line))
			}
		}
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
		fh.Close()
	}
	if checked == 0 {
		t.Fatal("no uses: lines found: nothing was checked")
	}
}

func rel(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return r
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
