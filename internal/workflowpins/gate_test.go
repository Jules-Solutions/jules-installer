package workflowpins

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// job is one job of a workflow: its own keys, and the values a list under one
// of them holds. What is deeper (steps, a matrix) is left out.
type job struct {
	name string
	keys map[string][]string
}

var (
	jobName = regexp.MustCompile(`^  ([A-Za-z0-9_-]+):\s*(?:#.*)?$`)
	jobKey  = regexp.MustCompile(`^    ([a-z-]+):\s*(.*)$`)
	jobItem = regexp.MustCompile(`^      - ([A-Za-z0-9_-]+)\s*(?:#.*)?$`)
	goesOn  = regexp.MustCompile(`continue-on-error`) // in whatever form: none of these files needs one
)

// jobs reads the jobs of a workflow by indentation. A line at a job's or a
// key's place that it does not understand is an error, never passed over.
func jobs(text string) ([]job, error) {
	var out []job
	in, key := false, ""
	for i, line := range split(text) {
		if strings.TrimSpace(line) == "" || comment(line) {
			continue
		}
		if indent(line) == 0 {
			in = strings.HasPrefix(line, "jobs:")
			continue
		}
		if !in {
			continue
		}
		if at := indent(line); at > 2 && at != 4 && len(out) > 0 && len(out[len(out)-1].keys) == 0 {
			return nil, fmt.Errorf("line %d: the keys of job %s do not stand at 4 spaces: %q", i+1, out[len(out)-1].name, line)
		}
		switch indent(line) {
		case 2:
			m := jobName.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: not a job: %q", i+1, line)
			}
			out, key = append(out, job{m[1], map[string][]string{}}), ""
		case 4:
			m := jobKey.FindStringSubmatch(line)
			if m == nil || len(out) == 0 {
				return nil, fmt.Errorf("line %d: not a key of a job: %q", i+1, line)
			}
			key = m[1]
			value, _, _ := strings.Cut(m[2], " #")
			var values []string
			for _, v := range strings.Split(strings.Trim(strings.TrimSpace(value), "[]"), ",") {
				if v = strings.Trim(strings.TrimSpace(v), `"'`); v != "" {
					values = append(values, v)
				}
			}
			out[len(out)-1].keys[key] = values
		case 6:
			if m := jobItem.FindStringSubmatch(line); m != nil && key != "" {
				k := out[len(out)-1].keys
				k[key] = append(k[key], m[1])
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no jobs found")
	}
	return out, nil
}

// called are the workflows a release waits for.
var called = []string{"ci.yml", "integration.yml", "support-machine.yml"}

// gateFaults names the ways in which release.yml could publish without the
// tests having passed. GitHub runs a job when all it needs has passed, unless
// it has an `if:`; a job skipped by its own `if:` counts as passed, and so
// does a step with continue-on-error. Two ways are left to the reader: a
// step's own `if:`, which two steps have for good reason, and a command that
// cannot fail (`|| true`).
func gateFaults(files map[string]string) (faults []string) {
	fault := func(format string, a ...any) { faults = append(faults, fmt.Sprintf(format, a...)) }
	for _, f := range append([]string{"release.yml"}, called...) {
		js, err := jobs(files[f])
		if err != nil {
			fault("%s: %v", f, err)
			continue
		}
		for _, j := range js {
			if _, ok := j.keys["if"]; ok {
				fault("%s: job %s has an if", f, j.name)
			}
			if u, ok := j.keys["uses"]; ok && f != "release.yml" {
				fault("%s: job %s calls %q, which nobody reads here", f, j.name, u)
			}
		}
		for i, line := range split(files[f]) {
			if goesOn.MatchString(line) {
				fault("%s:%d: %s", f, i+1, strings.TrimSpace(line))
			}
		}
		if f != "release.yml" {
			continue
		}
		var calls []string // the jobs that call one of these workflows; every other job may publish
		waits := map[string]bool{}
		for _, j := range js {
			if u := j.keys["uses"]; len(u) == 1 {
				if c := strings.TrimPrefix(u[0], "./.github/workflows/"); slices.Contains(called, c) {
					calls = append(calls, j.name)
					waits[c] = true
				}
			}
		}
		for _, c := range called {
			if !waits[c] {
				fault("release.yml does not call %s", c)
			}
		}
		publishes := 0
		for _, j := range js {
			if slices.Contains(calls, j.name) {
				continue
			}
			publishes++
			for _, c := range calls {
				if !slices.Contains(j.keys["needs"], c) {
					fault("release.yml: job %s does not wait for %s", j.name, c)
				}
			}
		}
		if publishes == 0 {
			fault("release.yml has no job of its own: nothing was checked")
		}
	}
	return faults
}

func gateFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, f := range append([]string{"release.yml"}, called...) {
		data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", f))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = strings.Join(split(string(data)), "\n")
	}
	return files
}

// systems are the machines each called workflow has to ask for, and the line
// that asks for them: a release is built for all of them, and one left out is
// missed by nobody.
var systems = map[string][]string{
	"ci.yml":              {"os: [ubuntu-latest, macos-latest, windows-latest]", "runs-on: ${{ matrix.image || matrix.os }}", macImage},
	"integration.yml":     {"os: [ubuntu-latest, macos-latest, windows-latest]", "runs-on: ${{ matrix.os }}"},
	"support-machine.yml": {"runs-on: ${{ matrix.os }}", "- { os: windows-2022, openssh: none }", "- { os: windows-2025, openssh: unused }", "- { os: windows-2025, openssh: own }"},
}

// macImage is the one line that gives a job another machine than its name says:
// GitHub has Intel Macs for every run, arm64 ones not (ci.yml says more).
const macImage = "image: macos-26-intel"

// anotherImage is a line that names a machine in that way.
var anotherImage = regexp.MustCompile(`\bimage["']?\s*:`)

// leftOut takes machines out of a list again, in whatever form: none of these
// files needs it.
var leftOut = regexp.MustCompile(`\bexclude\b`)

// systemFaults names every line of systems that a workflow does not have, and
// every machine it takes out again.
func systemFaults(files map[string]string) (faults []string) {
	for _, f := range called {
		if len(systems[f]) == 0 {
			faults = append(faults, f+": nobody says here which machines it needs")
		}
		for _, want := range systems[f] {
			if !slices.ContainsFunc(split(files[f]), func(l string) bool { return strings.TrimSpace(l) == want }) {
				faults = append(faults, fmt.Sprintf("%s has no line %q", f, want))
			}
		}
		for i, l := range split(files[f]) {
			if !comment(l) && leftOut.MatchString(l) {
				faults = append(faults, fmt.Sprintf("%s:%d: exclude leaves machines out", f, i+1))
			}
			if anotherImage.MatchString(l) && strings.TrimSpace(l) != macImage {
				faults = append(faults, fmt.Sprintf("%s:%d: a job runs on another machine than its name says", f, i+1))
			}
		}
	}
	return faults
}

// A release waits for CI, the integration tests and the support setup on real machines, whole.
func TestReleaseWaitsForTheTests(t *testing.T) {
	files := gateFiles(t)
	for _, f := range append(gateFaults(files), systemFaults(files)...) {
		t.Error(f)
	}
}

// Each fault planted in the repository's own workflows is found.
func TestGateFaultsAreFound(t *testing.T) {
	const needs = "    needs: [ci, integration, support]\n"
	for _, c := range []struct{ name, file, old, new, want string }{
		{"waits for CI alone", "release.yml", needs, "    needs: [ci]\n", "does not wait for integration"},
		{"waits for one, as a list", "release.yml", needs, "    needs:\n      - integration\n      - support\n", "does not wait for ci"},
		{"does not wait for the real machines", "release.yml", needs, "    needs: [ci, integration]\n", "does not wait for support"},
		{"waits for nothing", "release.yml", needs, "", "does not wait for ci"},
		{"publishes always", "release.yml", needs, needs + "    if: always()\n", "job release has an if"},
		{"a second publishing job", "release.yml", "\n  release:\n", "\n  extra:\n    runs-on: ubuntu-latest\n\n  release:\n", "job extra does not wait for ci"},
		{"calls another workflow", "release.yml", "uses: ./.github/workflows/integration.yml", "uses: ./.github/workflows/other.yml", "does not call integration.yml"},
		{"does not call the real machines", "release.yml", "uses: ./.github/workflows/support-machine.yml", "uses: ./.github/workflows/ci.yml", "does not call support-machine.yml"},
		{"another workflow publishes", "release.yml", "\n  release:\n", "\n  extra:\n    uses: ./.github/workflows/other.yml\n\n  release:\n", "job extra does not wait for ci"},
		{"CI calls a third workflow", "ci.yml", "\n  engine-parse:\n", "\n  third:\n    uses: ./.github/workflows/other.yml\n\n  engine-parse:\n", "job third calls"},
		{"a call with a condition", "release.yml", "    name: CI\n", "    name: CI\n    if: false\n", "job ci has an if"},
		{"a job of CI with a condition", "ci.yml", "\n  engine-parse:\n", "\n  engine-parse:\n    if: github.event_name == 'pull_request'\n", "job engine-parse has an if"},
		{"a job of CI that may fail", "ci.yml", "    timeout-minutes: 20\n", "    timeout-minutes: 20\n    continue-on-error: true\n", "continue-on-error"},
		{"a step that may fail", "integration.yml", "      - name: Run integration tests\n", "      - name: Run integration tests\n        continue-on-error: true\n", "continue-on-error"},
		{"the same, in quotes", "integration.yml", "      - name: Run integration tests\n", "      - name: Run integration tests\n        \"continue-on-error\": true\n", "continue-on-error"},
		{"the same, in braces", "integration.yml", "    steps:\n", "    steps:\n      - {run: exit 1, continue-on-error: true}\n", "continue-on-error"},
		{"a job of the real machines with a condition", "support-machine.yml", "\n  setup-and-removal:\n", "\n  setup-and-removal:\n    if: false\n", "job setup-and-removal has an if"},
		{"a job with its keys further in", "ci.yml", "\n  engine-parse:\n", "\n  extra:\n      if: false\n      runs-on: ubuntu-latest\n\n  engine-parse:\n", "the keys of job extra"},
		{"a job with its keys at 3 spaces", "integration.yml", "\njobs:\n", "\njobs:\n  extra:\n   if: false\n   runs-on: ubuntu-latest\n\n", "the keys of job extra"},
		{"no Mac in the integration tests", "integration.yml", "ubuntu-latest, macos-latest,", "ubuntu-latest,", "integration.yml has no line"},
		{"one real machine left out", "support-machine.yml", "          - { os: windows-2025, openssh: own }\n", "", "support-machine.yml has no line"},
		{"one real machine in a comment", "support-machine.yml", "          - { os: windows-2022,", "          # - { os: windows-2022,", "support-machine.yml has no line"},
		{"a machine taken out again", "integration.yml", "windows-latest]\n", "windows-latest]\n        exclude:\n          - os: macos-latest\n", "exclude leaves machines out"},
		{"one machine for the whole list", "integration.yml", "runs-on: ${{ matrix.os }}", "runs-on: ubuntu-latest", "integration.yml has no line"},
		{"the same in CI", "ci.yml", "runs-on: ${{ matrix.image || matrix.os }}", "runs-on: ubuntu-latest", "ci.yml has no line"},
		{"Linux under the name of the Mac", "ci.yml", "image: macos-26-intel", "image: ubuntu-latest", "another machine than its name says"},
		{"no machine for the name of the Mac", "ci.yml", "            image: macos-26-intel\n", "", "ci.yml has no line"},
		{"Linux under the name of Windows, in braces", "ci.yml", "            image: macos-26-intel\n", "            image: macos-26-intel\n          - { os: windows-latest, image: ubuntu-latest }\n", "another machine than its name says"},
		{"one machine for the three real ones", "support-machine.yml", "runs-on: ${{ matrix.os }}", "runs-on: windows-2025", "support-machine.yml has no line"},
		{"a job in another form", "release.yml", "\n  release:\n", "\n  extra: {runs-on: ubuntu-latest}\n\n  release:\n", "not a job"},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := gateFiles(t)
			planted := strings.Replace(files[c.file], c.old, c.new, 1)
			if planted == files[c.file] {
				t.Fatalf("%q is not in %s: the fault was not planted", c.old, c.file)
			}
			files[c.file] = planted
			if faults := append(gateFaults(files), systemFaults(files)...); !strings.Contains(strings.Join(faults, "\n"), c.want) {
				t.Errorf("faults %q; want one with %q", faults, c.want)
			}
		})
	}
	// The other way to write the list is right too.
	files := gateFiles(t)
	files["release.yml"] = strings.Replace(files["release.yml"], needs, "    needs:\n      - ci\n      - integration\n      - support\n", 1)
	if faults := gateFaults(files); len(faults) != 0 {
		t.Errorf("needs as a list: faults %q; want none", faults)
	}
	// So is a comment that names the word.
	files = gateFiles(t)
	files["ci.yml"] = "# exclude nothing here\n" + files["ci.yml"]
	if faults := systemFaults(files); len(faults) != 0 {
		t.Errorf("exclude in a comment: faults %q; want none", faults)
	}
}
