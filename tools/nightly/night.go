package main

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// title names the one issue. It is ours only when GitHub's own bot opened it: anybody can open one on a public
// repository.
const title = "The nightly tests are red"

const (
	greenToClose = 3 // so many green nights in a row close the issue
	sayAgain     = 7 // so many red nights in a row, and every so many after them, are said again
	noneToOpen   = 3 // so many nights in a row without a machine for the same system open it
)

// leg is how one job of the night ended.
type leg struct {
	name string
	url  string
	how  how
	what []string // the tests that failed; with none, one text that says what did
}

type how int

const (
	passed how = iota
	testFailed
	otherwise // it ran, or should have, and did not pass, and no test says why
	noMachine
)

// job is one job in GitHub's answer.
type job struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"html_url"`
	RunnerID   int64  `json:"runner_id"`
	Steps      []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

var system = regexp.MustCompile(`\(([^()]+)\)$`)

// judge says how a job ended. log is the job's own, and is asked for only when a step of it failed.
func judge(j job, log func(id int64) ([]string, error)) leg {
	l := leg{name: j.Name, url: j.URL}
	if m := system.FindStringSubmatch(j.Name); m != nil {
		l.name = m[1]
	}
	if j.Status == "completed" && j.Conclusion == "success" {
		return l
	}
	l.how = otherwise
	switch {
	case j.Status != "completed":
		l.what = []string{"the job had not ended"}
		return l
	case len(j.Steps) == 0 && j.RunnerID == 0 && (j.Conclusion == "cancelled" || j.Conclusion == "failure"):
		l.how = noMachine
		return l
	}
	step := ""
	for _, s := range j.Steps {
		if s.Conclusion == j.Conclusion {
			step = s.Name
			break
		}
	}
	l.what = []string{fmt.Sprintf("the job ended as %q", j.Conclusion)}
	if step != "" {
		l.what[0] += fmt.Sprintf(" in the step %q", step)
	}
	if j.Conclusion != "failure" {
		return l
	}
	tests, err := log(j.ID)
	switch {
	case err != nil:
		l.what[0] += ", and its log could not be read"
	case len(tests) > 0:
		l.how, l.what = testFailed, tests
	}
	return l
}

// A line of a job's log begins with its time. A subtest's line stands further in; the test it belongs to is named.
var failLine = regexp.MustCompile(`(?m)^(?:\x{FEFF})?(?:\d{4}-\d\d-\d\dT[\d:.]+Z )?--- FAIL: ([A-Z][A-Za-z0-9_]*) `)

// failedTests are the tests that a job's log says failed.
func failedTests(log io.Reader) ([]string, error) {
	text, err := io.ReadAll(log)
	if err != nil {
		return nil, err
	}
	var tests []string
	for _, m := range failLine.FindAllStringSubmatch(string(text), -1) {
		if !slices.Contains(tests, m[1]) {
			tests = append(tests, m[1])
		}
	}
	return tests, nil
}

// night is one run of the tests.
type night struct {
	run      int64
	workflow int64
	url      string
	commit   string
	day      time.Time
	legs     []leg
}

func (n night) red() bool {
	return len(n.legs) == 0 || slices.ContainsFunc(n.legs, func(l leg) bool { return l.how != passed })
}

// without are the systems GitHub gave no machine for.
func (n night) without() []string {
	var out []string
	for _, l := range n.legs {
		if l.how == noMachine {
			out = append(out, l.name)
		}
	}
	return out
}

// failures are what a person has to look at, one line each. A missing machine is not among them.
func (n night) failures() []string {
	var out []string
	if len(n.legs) == 0 {
		out = append(out, "no tests ran at all")
	}
	for _, l := range n.legs {
		if l.how == testFailed || l.how == otherwise {
			for _, w := range l.what {
				out = append(out, l.name+": "+w)
			}
		}
	}
	return out
}

// state is what the issue remembers from night to night, in a comment of its text that nobody sees.
type state struct {
	Run      int64    `json:"run"`
	Red      int      `json:"red"`   // red nights in a row
	Green    int      `json:"green"` // green nights in a row since
	Since    string   `json:"since"` // the first of the red nights
	Failures []string `json:"failures"`
}

var remembered = regexp.MustCompile(`<!-- nightly (\{.*\}) -->`)

// recall reads the state out of an issue's text. Without one, nothing was red before, and all that fails is new.
func recall(text string) state {
	var s state
	if m := remembered.FindStringSubmatch(text); m == nil || json.Unmarshal([]byte(m[1]), &s) != nil {
		return state{}
	}
	return s
}

// next is the state after the night. The same run a second time (somebody ran its failed jobs again) is the same night.
func (s state) next(n night) state {
	again := s.Run == n.run
	out := state{Run: n.run, Red: s.Red, Green: s.Green, Since: s.Since}
	if !n.red() {
		if !again || s.Green == 0 {
			out.Green++
		}
		out.Red = 0
		return out
	}
	if s.Red == 0 {
		out.Since, out.Red = n.day.Format(time.DateOnly), 0
	}
	if !again || s.Red == 0 {
		out.Red++
	}
	out.Green, out.Failures = 0, n.failures()
	return out
}

// news is what has to reach a person after a red night: failures that were not there the night before, and again after
// every week of red nights.
func news(before, after state, n night) string {
	if !n.red() {
		return ""
	}
	var fresh []string
	for _, f := range after.Failures {
		if !slices.Contains(before.Failures, f) {
			fresh = append(fresh, "- "+f)
		}
	}
	if len(fresh) > 0 {
		return fmt.Sprintf("New in the night of %s ([run](%s)):\n\n%s\n", long(n.day), n.url, strings.Join(fresh, "\n"))
	}
	if after.Red%sayAgain == 0 && after.Red != before.Red {
		return fmt.Sprintf("Red for %d nights in a row now ([run](%s)). The text above says what it is.\n", after.Red, n.url)
	}
	return ""
}

func (s state) since() string {
	first, _ := time.Parse(time.DateOnly, s.Since)
	return long(first)
}

func long(day time.Time) string { return day.Format("2 January 2006") }

// text is the whole text of the issue after the night.
func text(n night, s state) string {
	var b strings.Builder
	commit := n.commit
	if len(commit) > 7 {
		commit = commit[:7]
	}
	fmt.Fprintf(&b, "The night of %s ([run](%s), commit %s):\n\n", long(n.day), n.url, commit)
	if len(n.legs) == 0 {
		b.WriteString("- **No tests ran at all.**\n")
	}
	kinds := map[how]bool{}
	for _, l := range n.legs {
		kinds[l.how] = true
		switch l.how {
		case passed:
			fmt.Fprintf(&b, "- %s: passed.\n", l.name)
		case testFailed:
			fmt.Fprintf(&b, "- **%s: failed:** %s ([log](%s))\n", l.name, strings.Join(l.what, ", "), l.url)
		case otherwise:
			fmt.Fprintf(&b, "- **%s: %s**, and no test says why ([job](%s))\n", l.name, l.what[0], l.url)
		case noMachine:
			fmt.Fprintf(&b, "- **%s: GitHub gave no machine.** Nothing was tested there ([job](%s))\n", l.name, l.url)
		}
	}
	b.WriteString("\n")
	switch {
	case !n.red():
		fmt.Fprintf(&b, "Green nights in a row: %d. After %d this issue closes by itself.\n", s.Green, greenToClose)
	default:
		fmt.Fprintf(&b, "Red nights in a row: %d, since %s.\n", s.Red, s.since())
	}
	if kinds[testFailed] {
		b.WriteString("\nA failed test is a fault in the program or in the test: `go test -tags integration ./cmd/jules-setup/` runs the integration tests, `go test -short ./...` the others.\n")
	}
	if kinds[noMachine] {
		b.WriteString("\nA missing machine is no fault of ours, and there is nothing to repair: the next night asks again. When it stays away for several nights, look whether GitHub still has a system of that name. Before a release, that system has to be seen green once.\n")
	}
	fmt.Fprintf(&b, "\n`tools/nightly` keeps this issue. It adds a comment when something new fails, and after every %d red nights in a row.\n", sayAgain)
	kept, _ := json.Marshal(s) // numbers and strings: it cannot fail
	fmt.Fprintf(&b, "\n<!-- nightly %s -->\n", kept)
	return b.String()
}
