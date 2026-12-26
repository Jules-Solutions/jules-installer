package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	self  = "A red night is told"
	repo  = "someone/something"
	first = 1000 // the first night's run
)

// fake is GitHub, as far as this program asks: one repository with its issues, and the runs of its nights.
type fake struct {
	t      *testing.T
	jobs   map[int64][]job // by run
	logs   map[int64]string
	issues []issue
	wrote  []string // what was written since the last night began
	said   []string // the comments, of all nights
	assign []string
	broken string // a request that begins like this is answered with 500
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer a-token" {
		http.Error(w, "no token", http.StatusUnauthorized)
		return
	}
	at := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/repos/"+repo)
	if f.broken != "" && strings.HasPrefix(at, f.broken) {
		http.Error(w, "broken", http.StatusInternalServerError)
		return
	}
	var in struct {
		Title, Body, State string
		Assignees          []string
	}
	if r.Method != http.MethodGet {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.t.Errorf("%s: %v", at, err)
		}
		f.wrote = append(f.wrote, at)
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	part := strings.Split(at, "/")
	id := func(i int) int64 { n, _ := strconv.ParseInt(part[i], 10, 64); return n }
	switch {
	case strings.HasPrefix(at, "GET /actions/runs/") && strings.HasSuffix(at, "/jobs"):
		answer(map[string]any{"jobs": f.jobs[id(3)]})
	case strings.HasPrefix(at, "GET /actions/runs/"):
		day := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC).AddDate(0, 0, int(id(3)-first))
		answer(map[string]any{"html_url": fmt.Sprintf("https://run/%d", id(3)), "head_sha": "0123456789abcdef", "created_at": day, "workflow_id": 5})
	case at == "GET /actions/workflows/5/runs":
		if q := r.URL.Query(); q.Get("branch") != "main" || q.Get("status") != "completed" {
			f.t.Errorf("GitHub was asked for the runs with %v", q)
		}
		runs := []map[string]any{}
		for _, n := range slices.Backward(slices.Sorted(maps.Keys(f.jobs))) { // the newest first
			runs = append(runs, map[string]any{"id": n})
		}
		answer(map[string]any{"workflow_runs": runs})
	case strings.HasPrefix(at, "GET /actions/jobs/"):
		log, ok := f.logs[id(3)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, log)
	case at == "GET /issues":
		list := []issue{}
		if q := r.URL.Query(); q.Get("creator") != bot || q.Get("state") != "all" {
			f.t.Errorf("GitHub was asked for the issues with %v", q)
		}
		for _, i := range slices.Backward(f.issues) { // the newest first; somebody else's too, whatever was asked for
			list = append(list, i)
		}
		answer(list)
	case at == "POST /issues":
		f.assign = in.Assignees
		n := issue{Number: len(f.issues) + 1, State: "open", Title: in.Title, Body: in.Body}
		n.User.Login = bot
		f.issues = append(f.issues, n)
		answer(n)
	case strings.HasPrefix(at, "POST /issues/") && strings.HasSuffix(at, "/comments"):
		f.said = append(f.said, in.Body)
		answer(map[string]any{})
	case strings.HasPrefix(at, "PATCH /issues/"):
		i := &f.issues[id(2)-1]
		i.State, i.Body = in.State, in.Body
		answer(i)
	default:
		f.t.Errorf("GitHub was asked for %s", at)
		http.NotFound(w, r)
	}
}

// ended is a job of the night. Its log names the tests that failed.
func ended(id int64, system, conclusion string) job {
	j := job{ID: id, Name: "Integration Tests / Integration (" + system + ")", Status: "completed", Conclusion: conclusion, URL: fmt.Sprintf("https://job/%d", id)}
	if conclusion == "no machine" {
		j.Conclusion = "cancelled"
		return j
	}
	j.RunnerID = 7
	j.Steps = append(j.Steps, struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	}{"Run integration tests", conclusion})
	return j
}

func (f *fake) night(run int64, jobs ...job) error {
	f.t.Helper()
	f.wrote = nil
	f.jobs[run] = append(jobs, job{ID: 1, Name: self, Status: "in_progress"})
	server := httptest.NewServer(f)
	defer server.Close()
	return tell(github{api: server.URL, repo: repo, token: "a-token"}, run, self, "a-person", io.Discard)
}

func newFake(t *testing.T) *fake {
	return &fake{t: t, jobs: map[int64][]job{}, logs: map[int64]string{}}
}

func failing(tests ...string) string {
	var b strings.Builder
	for _, t := range tests {
		fmt.Fprintf(&b, "2026-12-21T11:31:59.1287141Z --- FAIL: %s (0.45s)\n2026-12-21T11:31:59.1287142Z     --- FAIL: %s/a_case (0.45s)\n", t, t)
	}
	return b.String()
}

func want(t *testing.T, what string, got, want any) {
	t.Helper()
	if g, w := fmt.Sprint(got), fmt.Sprint(want); g != w {
		t.Errorf("%s: %s; want %s", what, g, w)
	}
}

func has(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("%s has no %q:\n%s", what, p, text)
		}
	}
}

// One issue through the nights: what is written each night, and what reaches a person.
func TestTheNights(t *testing.T) {
	f := newFake(t)
	green := func(id int64) job { return ended(id, "ubuntu-latest", "success") }
	f.logs[21], f.logs[22] = failing("TestA", "TestB"), failing("TestB", "TestC")
	for i, n := range []struct {
		name    string
		job     job
		wrote   []string
		comment string
		text    string
	}{
		{"green, and nothing is open", green(20), nil, "", ""},
		{"two tests fail", ended(21, "ubuntu-latest", "failure"), []string{"POST /issues"}, "", "**ubuntu-latest: failed:** TestA, TestB ([log](https://job/21))"},
		{"the same two", ended(21, "ubuntu-latest", "failure"), []string{"PATCH /issues/1"}, "", "Red nights in a row: 2, since 22 December 2026."},
		{"another one", ended(22, "ubuntu-latest", "failure"), []string{"POST /issues/1/comments", "PATCH /issues/1"}, "- ubuntu-latest: TestC\n", "failed:** TestB, TestC"},
		{"no machine", ended(23, "macos-latest", "no machine"), []string{"PATCH /issues/1"}, "", "**macos-latest: GitHub gave no machine.**"},
		{"a green night", green(20), []string{"PATCH /issues/1"}, "", "Green nights in a row: 1."},
		{"no machine again", ended(23, "macos-latest", "no machine"), []string{"PATCH /issues/1"}, "", "Red nights in a row: 1, since 27 December 2026."},
		{"green 1", green(20), []string{"PATCH /issues/1"}, "", "Green nights in a row: 1."},
		{"green 2", green(20), []string{"PATCH /issues/1"}, "", "Green nights in a row: 2."},
		{"green 3", green(20), []string{"PATCH /issues/1"}, "", "Green nights in a row: 3."},
		{"green 4", green(20), nil, "", "Green nights in a row: 3."},
		{"no machine 1, after the issue was closed", ended(23, "macos-latest", "no machine"), nil, "", "Green nights in a row: 3."},
		{"no machine 2", ended(23, "macos-latest", "no machine"), nil, "", "Green nights in a row: 3."},
		{"no machine 3", ended(23, "macos-latest", "no machine"), []string{"POST /issues/1/comments", "PATCH /issues/1"}, "Red again since 1 January 2027 ", "Red nights in a row: 3, since 1 January 2027."},
		{"no machine 4", ended(23, "macos-latest", "no machine"), []string{"PATCH /issues/1"}, "", "Red nights in a row: 4, since 1 January 2027."},
	} {
		said := len(f.said)
		if err := f.night(first+int64(i), n.job); err != nil {
			t.Fatalf("%s: %v", n.name, err)
		}
		want(t, n.name+": written", f.wrote, n.wrote)
		comment := strings.Join(f.said[said:], "")
		if n.comment == "" && comment != "" || !strings.Contains(comment, n.comment) {
			t.Errorf("%s: the comment is %q; want %q", n.name, comment, n.comment)
		}
		if n.name == "another one" && strings.Contains(comment, "TestB") {
			t.Errorf("%s: it says TestB again, which failed the night before", n.name)
		}
		if n.text == "" {
			want(t, n.name+": issues", len(f.issues), 0)
			continue
		}
		has(t, n.name, f.issues[0].Body, n.text)
		open := !slices.Contains([]string{"green 3", "green 4", "no machine 1, after the issue was closed", "no machine 2"}, n.name)
		want(t, n.name+": open", f.issues[0].State == "open", open)
	}
	want(t, "issues after all nights", len(f.issues), 1)
	want(t, "assigned to", f.assign, "[a-person]")
}

// A failed test and a missing machine in GitHub's own words: the nights of 21 and 23 December 2026.
func TestTwoRealNights(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, n := range []struct {
		day        string
		has, hasNo []string
	}{
		{"2026-12-21", []string{"**ubuntu-latest: failed:** TestIntegration_Tier2_Headless, TestIntegration_Tier2ToTier1_Upgrade, TestIntegration_Tier1_WithLocalTools (", "- macos-latest: passed.", "- windows-latest: passed."}, []string{"no machine"}},
		{"2026-12-23", []string{"**macos-latest: GitHub gave no machine.**", "- ubuntu-latest: passed.", "- windows-latest: passed.", "nothing to repair"}, []string{"failed"}},
	} {
		f := newFake(t)
		var js struct{ Jobs []job }
		if err := json.Unmarshal(read("jobs-"+n.day+".json"), &js); err != nil {
			t.Fatal(err)
		}
		for _, j := range js.Jobs {
			if j.Conclusion == "failure" {
				f.logs[j.ID] = string(read("log-" + n.day + ".txt"))
			}
		}
		for i := range int64(noneToOpen) { // a missing machine is told in the third night
			if want := n.day == "2026-12-21" && i > 0; (len(f.issues) == 1) != want {
				t.Fatalf("%s: %d issues before night %d", n.day, len(f.issues), i+1)
			}
			if err := f.night(first+i, js.Jobs...); err != nil {
				t.Fatal(err)
			}
		}
		if len(f.issues) != 1 {
			t.Fatalf("%s: %d issues; want one", n.day, len(f.issues))
		}
		body := strings.Split(f.issues[0].Body, "`tools/nightly` keeps")[0]
		has(t, n.day, body, n.has...)
		for _, p := range n.hasNo {
			if strings.Contains(body, p) {
				t.Errorf("%s says %q:\n%s", n.day, p, body)
			}
		}
	}
}

// Whatever else happens to a job, the night is red and says so.
func TestNoOtherEndIsGreen(t *testing.T) {
	still := ended(30, "ubuntu-latest", "success")
	still.Status, still.Conclusion = "in_progress", ""
	skipped := job{ID: 31, Name: "Integration (ubuntu-latest)", Status: "completed", Conclusion: "skipped"}
	for _, c := range []struct {
		name string
		jobs []job
		text string
	}{
		{"no job at all", nil, "**No tests ran at all.**"},
		{"it failed, and its log is gone", []job{ended(32, "ubuntu-latest", "failure")}, `ended as "failure" in the step "Run integration tests", and its log could not be read**`},
		{"it failed, and no test says why", []job{ended(33, "ubuntu-latest", "failure")}, `ended as "failure" in the step "Run integration tests"**, and no test says why`},
		{"it ran into its time limit", []job{ended(34, "ubuntu-latest", "cancelled")}, `ended as "cancelled" in the step "Run integration tests"**`},
		{"it was left out", []job{skipped}, `ended as "skipped"**`},
		{"it had not ended", []job{still}, "**ubuntu-latest: the job had not ended**"},
	} {
		f := newFake(t)
		f.logs[33] = "2026-12-21T11:31:59.1287141Z FAIL\tsome/package [build failed]\n"
		if err := f.night(first, c.jobs...); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(f.issues) != 1 {
			t.Fatalf("%s: %d issues; want one", c.name, len(f.issues))
		}
		has(t, c.name, f.issues[0].Body, c.text, "Red nights in a row: 1,")
	}
}

// A failure that nobody looks at is said again after a week.
func TestSaidAgainAfterAWeek(t *testing.T) {
	f := newFake(t)
	f.logs[21] = failing("TestA")
	var on []int
	for i := range 15 {
		said := len(f.said)
		if err := f.night(first+int64(i), ended(21, "ubuntu-latest", "failure")); err != nil {
			t.Fatal(err)
		}
		if len(f.said) > said {
			on = append(on, i+1)
		}
	}
	want(t, "nights with a comment", on, []int{7, 14})
	has(t, "the last comment", f.said[len(f.said)-1], "Red for 14 nights in a row")
}

// Somebody runs a night's failed jobs again: that is no other night.
func TestTheSameNightTwice(t *testing.T) {
	f := newFake(t)
	for _, n := range []struct {
		end  string
		text string
	}{
		{"failure", "Red nights in a row: 1,"},
		{"failure", "Red nights in a row: 1,"},
		{"success", "Green nights in a row: 1."},
		{"success", "Green nights in a row: 1."},
	} {
		if err := f.night(first, ended(40, "macos-latest", n.end)); err != nil {
			t.Fatal(err)
		}
		has(t, n.end, f.issues[0].Body, n.text)
	}
	want(t, "comments", len(f.said), 0)
}

// A machine that is missing now and then is told to nobody: only the same system, three nights in a row.
func TestAMissingMachineNowAndThen(t *testing.T) {
	mac, pc := ended(23, "macos-latest", "no machine"), ended(24, "windows-latest", "no machine")
	green := ended(20, "ubuntu-latest", "success")
	for _, c := range []struct {
		name   string
		nights [][]job
		told   bool
	}{
		{"two nights", [][]job{{mac}, {mac}}, false},
		{"three, with a green one between", [][]job{{mac}, {mac}, {green}, {mac}}, false},
		{"three nights, not the same system", [][]job{{mac}, {pc}, {mac}}, false},
		{"three nights, one system in all of them", [][]job{{mac}, {pc, mac}, {mac}}, true},
	} {
		f := newFake(t)
		for i, n := range c.nights {
			if err := f.night(first+int64(i), n...); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
		}
		want(t, c.name+": told", len(f.issues) == 1, c.told)
		if c.told {
			has(t, c.name, f.issues[0].Body, "Red nights in a row: 3, since 21 December 2026.")
		}
	}
	// A night runs again after two later ones without that machine: it is not the third.
	f := newFake(t)
	for i, run := range []int64{first, first + 1, first + 2, first} {
		if err := f.night(run, []job{green, mac, mac, mac}[i]); err != nil {
			t.Fatal(err)
		}
	}
	want(t, "an old night again: issues", len(f.issues), 0)
}

// The issue of somebody else is not ours, whatever its title.
func TestSomebodyElsesIssue(t *testing.T) {
	f := newFake(t)
	other := issue{Number: 1, State: "open", Title: title, Body: "not ours"}
	other.User.Login = "somebody"
	f.logs[40] = failing("TestA")
	for i := range 2 {
		f.issues = append(f.issues, other) // before ours, and after it
		if err := f.night(first+int64(i), ended(40, "macos-latest", "failure")); err != nil {
			t.Fatal(err)
		}
	}
	want(t, "issues", len(f.issues), 3)
	want(t, "the other ones", f.issues[0].Body+", "+f.issues[2].Body, "not ours, not ours")
	has(t, "ours", f.issues[1].Body, "Red nights in a row: 2,")
}

// A person closed the issue, and the same test fails again: that is said, and counted from there.
func TestClosedByAPerson(t *testing.T) {
	f := newFake(t)
	f.logs[21] = failing("TestA")
	for i := range 3 {
		if i == 2 {
			f.issues[0].State = "closed"
		}
		if err := f.night(first+int64(i), ended(21, "ubuntu-latest", "failure")); err != nil {
			t.Fatal(err)
		}
	}
	want(t, "comments", len(f.said), 1)
	has(t, "the comment", f.said[0], "- ubuntu-latest: TestA\n")
	want(t, "the issue", f.issues[0].State, "open")
	has(t, "the text", f.issues[0].Body, "Red nights in a row: 1, since 23 December 2026.")

	// Closed after a missing machine was told: three more nights without it open the issue again, not the next one.
	f = newFake(t)
	for i := range 6 {
		if err := f.night(first+int64(i), ended(23, "macos-latest", "no machine")); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			f.issues[0].State = "closed"
		}
		if i >= 2 {
			want(t, fmt.Sprintf("a missing machine, night %d", i+1), f.issues[0].State, map[bool]string{true: "open", false: "closed"}[i == 5])
		}
	}
	want(t, "issues", len(f.issues), 1)
	has(t, "the text", f.issues[0].Body, "Red nights in a row: 3, since 24 December 2026.")
}

// A text whose memory is gone says everything as new, and goes on from there.
func TestTheMemoryIsGone(t *testing.T) {
	f := newFake(t)
	f.logs[21] = failing("TestA")
	for i := range 2 {
		if err := f.night(first+int64(i), ended(21, "ubuntu-latest", "failure")); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			f.issues[0].Body = "somebody wrote something else here"
		}
	}
	want(t, "comments", len(f.said), 1)
	has(t, "the comment", f.said[0], "- ubuntu-latest: TestA\n")
	has(t, "the text", f.issues[0].Body, "Red nights in a row: 1, since 22 December 2026.")
}

// When GitHub does not answer, the job fails; and a comment that was not said is said the next night.
func TestGitHubDoesNotAnswer(t *testing.T) {
	f := newFake(t)
	f.logs[21], f.logs[22] = failing("TestA"), failing("TestC")
	if err := f.night(first, ended(21, "ubuntu-latest", "failure")); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"GET /actions/runs/1001/jobs", "GET /actions/runs/1001", "GET /issues", "POST /issues/1/comments"} {
		f.broken = at
		if err := f.night(first+1, ended(22, "ubuntu-latest", "failure")); err == nil {
			t.Errorf("%s does not answer, and the program ends well", at)
		}
		want(t, at+": written", f.wrote, []string{})
	}
	f.broken = ""
	if err := f.night(first+2, ended(22, "ubuntu-latest", "failure")); err != nil {
		t.Fatal(err)
	}
	has(t, "the comments", strings.Join(f.said, ""), "- ubuntu-latest: TestC\n")
}
