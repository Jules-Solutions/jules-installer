// Command nightly tells people about a red night of the integration tests (.github/workflows/nightly.yml): one issue of
// this repository, brought up to date every night, that tells a failed test from a machine GitHub never gave.
//
//	go run ./tools/nightly -self <the name of the job that runs it> -assign <a GitHub login>
//
// It takes the rest from the variables GitHub sets for a job, and the job's token as GITHUB_TOKEN. A green night writes
// nothing while no issue is open.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"time"
)

func main() {
	self := flag.String("self", "", "name of the job this runs in; it is not judged")
	assign := flag.String("assign", "", "login that the issue is assigned to; GitHub tells its owner")
	flag.Parse()
	run, err := strconv.ParseInt(os.Getenv("GITHUB_RUN_ID"), 10, 64)
	if err == nil {
		g := github{api: os.Getenv("GITHUB_API_URL"), repo: os.Getenv("GITHUB_REPOSITORY"), token: os.Getenv("GITHUB_TOKEN")}
		err = tell(g, run, *self, *assign, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nightly:", err)
		os.Exit(1)
	}
}

// tell judges the run and brings the issue up to date.
func tell(g github, run int64, self, assign string, out io.Writer) error {
	n, err := g.night(run, self)
	if err != nil {
		return err
	}
	for _, l := range n.legs {
		fmt.Fprintln(out, l.name, map[how]string{passed: "passed", testFailed: "failed:", otherwise: "did not pass:", noMachine: "got no machine"}[l.how], l.what)
	}
	is, err := g.issue()
	if err != nil {
		return err
	}
	open := is != nil && is.State == "open"
	var before, fresh state // what the issue remembers, and what is known of the nights before when none is open
	if is != nil {
		before = recall(is.Body)
	}
	// A green night, or no more than a missing machine. GitHub gives no arm64 Mac in many a night: told every time, nobody
	// would read the one that counts.
	if !open && len(n.failures()) == 0 {
		since, err := g.goneSince(n, self, before.Run)
		if err != nil {
			return err
		}
		if since.IsZero() {
			fmt.Fprintf(out, "no issue is open, nothing failed, and no system is without a machine for %d nights in a row: nothing to say\n", noneToOpen)
			return nil
		}
		fresh = state{Red: noneToOpen - 1, Since: since.Format(time.DateOnly)}
	}
	if is == nil {
		after := fresh.next(n)
		fmt.Fprintln(out, "a new issue")
		return g.send(http.MethodPost, "/issues", map[string]any{"title": title, "body": text(n, after), "assignees": names(assign)}, nil)
	}
	if !open { // closed after green nights, or by a person: what was red before is over
		fresh.Run = before.Run
		before = fresh
	}
	after := before.next(n)
	change := map[string]any{"body": text(n, after), "state": "open"}
	say := news(before, after, n)
	switch {
	case !n.red() && after.Green >= greenToClose:
		change["state"], change["state_reason"] = "closed", "completed"
	case !open && say == "": // opened again: that has to reach a person too
		say = fmt.Sprintf("Red again since %s ([run](%s)). The text above says what it is.\n", after.since(), n.url)
	}
	at := fmt.Sprintf("/issues/%d", is.Number)
	// The comment first: if the change after it fails, the next night says it once more, and nothing is lost.
	if say != "" {
		if err := g.send(http.MethodPost, at+"/comments", map[string]any{"body": say}, nil); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "issue %d: %s, with a comment: %v\n", is.Number, change["state"], say != "")
	return g.send(http.MethodPatch, at, change, nil)
}

func names(login string) []string {
	if login == "" {
		return []string{}
	}
	return []string{login}
}

// github is this repository in GitHub's API.
type github struct{ api, repo, token string }

var client = &http.Client{Timeout: time.Minute}

// do sends a request and returns the answer's body, which the caller closes.
func (g github) do(method, path string, body io.Reader) (io.ReadCloser, error) {
	req, err := http.NewRequest(method, g.api+"/repos/"+g.repo+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	return resp.Body, nil
}

// send sends in as JSON, or nothing when it is nil, and reads the answer into out unless that is nil.
func (g github) send(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	answer, err := g.do(method, path, body)
	if err != nil {
		return err
	}
	defer answer.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(answer).Decode(out)
}

// goneSince is the first of noneToOpen nights in a row in which one and the same system had no machine, or no time when
// there are not that many. n is the last of them, and nights up to the run told do not count: an issue has told them, and
// somebody closed it since.
func (g github) goneSince(n night, self string, told int64) (time.Time, error) {
	gone, nights := n.without(), 1
	if len(gone) == 0 {
		return time.Time{}, nil
	}
	var rs struct {
		Runs []struct {
			ID int64 `json:"id"`
		} `json:"workflow_runs"`
	}
	if err := g.send(http.MethodGet, fmt.Sprintf("/actions/workflows/%d/runs?branch=main&status=completed&per_page=20", n.workflow), nil, &rs); err != nil {
		return time.Time{}, err
	}
	for _, r := range rs.Runs { // the newest first
		if r.ID >= n.run {
			continue // this night's own run, or a later one when somebody ran an old one again
		}
		if r.ID <= told {
			break
		}
		b, err := g.night(r.ID, self)
		if err != nil {
			return time.Time{}, err
		}
		if gone = slices.DeleteFunc(gone, func(s string) bool { return !slices.Contains(b.without(), s) }); len(gone) == 0 {
			break
		}
		if nights++; nights == noneToOpen {
			return b.day, nil
		}
	}
	return time.Time{}, nil
}

// night reads a run and how each of its jobs but self ended.
func (g github) night(run int64, self string) (night, error) {
	var r struct {
		URL      string    `json:"html_url"`
		Commit   string    `json:"head_sha"`
		Created  time.Time `json:"created_at"`
		Workflow int64     `json:"workflow_id"`
	}
	at := fmt.Sprintf("/actions/runs/%d", run)
	if err := g.send(http.MethodGet, at, nil, &r); err != nil {
		return night{}, err
	}
	var js struct {
		Jobs []job `json:"jobs"`
	}
	if err := g.send(http.MethodGet, at+"/jobs?per_page=100", nil, &js); err != nil {
		return night{}, err
	}
	n := night{run: run, workflow: r.Workflow, url: r.URL, commit: r.Commit, day: r.Created.UTC()}
	for _, j := range js.Jobs {
		if j.Name != self {
			n.legs = append(n.legs, judge(j, g.failedTests))
		}
	}
	return n, nil
}

func (g github) failedTests(job int64) ([]string, error) {
	log, err := g.do(http.MethodGet, fmt.Sprintf("/actions/jobs/%d/logs", job), nil)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	return failedTests(io.LimitReader(log, 64<<20))
}

type issue struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
}

const bot = "github-actions[bot]"

// issue is the one this program keeps, open or closed, or nil.
func (g github) issue() (*issue, error) {
	var all []issue
	if err := g.send(http.MethodGet, "/issues?state=all&per_page=100&creator="+url.QueryEscape(bot), nil, &all); err != nil {
		return nil, err
	}
	for _, i := range all { // the newest first
		if i.Title == title && i.User.Login == bot {
			return &i, nil
		}
	}
	return nil, nil
}
