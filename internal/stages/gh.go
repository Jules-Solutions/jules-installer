package stages

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/runlog"
)

// GitHubDevice is GitHub's page for the one-time code of the browser sign-in.
const GitHubDevice = "https://github.com/login/device"

// GH is GitHub through the GitHub CLI, found in the PATH as it is now (page 5 installs gh while the program runs).
type GH struct {
	Bin  string             // "gh"
	Open func(string) error // opens the code's page in her browser; nil: proc.OpenURL
	Log  Logf
}

var _ GitHub = (*GH)(nil)

func (g *GH) bin() (string, error) {
	name := g.Bin
	if name == "" {
		name = "gh"
	}
	return lookFresh(name)
}

// SignedIn implements GitHub: `gh auth status --hostname github.com` exits 0 with a login, 1 without.
func (g *GH) SignedIn(ctx context.Context) (bool, error) {
	bin, err := g.bin()
	if err != nil {
		return false, err
	}
	cmd := proc.Command(ctx, bin, "auth", "status", "--hostname", "github.com")
	err = cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("stages: gh auth status: %w", err)
}

// oneTimeCode is the code the GitHub CLI prints for the browser sign-in ("First copy your one-time code: A1F4-3B3C").
var oneTimeCode = regexp.MustCompile(`one-time code:\s*([A-Z0-9]{4}-[A-Z0-9]{4})`)

// SignIn implements GitHub: `gh auth login --hostname github.com --git-protocol https --web`. Its stdin is not a
// terminal, so the program reads the code from its output, shows it, opens GitHub's page for it, and answers the
// CLI's "Press Enter" with a newline in case it asks. The token stays in the CLI's own store; nothing of it passes
// through this program.
func (g *GH) SignIn(ctx context.Context, show func(code, url string)) error {
	bin, err := g.bin()
	if err != nil {
		return err
	}
	cmd := proc.Command(ctx, bin, "auth", "login", "--hostname", "github.com", "--git-protocol", "https", "--web")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = cmd.Stderr // one stream: the code comes on either, depending on the CLI's version
	if err := cmd.Start(); err != nil {
		return err
	}
	open := g.Open
	if open == nil {
		open = proc.OpenURL
	}
	var tail []string
	shown := false
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := sc.Text()
		// The code goes to the page; the log, and the error that ends there too, never hold it.
		logged := oneTimeCode.ReplaceAllString(line, "one-time code: "+runlog.Masked)
		g.Log.printf("gh: %s", logged)
		tail = append(tail, logged)
		if len(tail) > 5 {
			tail = tail[1:]
		}
		if m := oneTimeCode.FindStringSubmatch(line); m != nil && !shown {
			shown = true
			show(m[1], GitHubDevice)
			if err := open(GitHubDevice); err != nil {
				g.Log.printf("gh: the browser did not open: %v", err)
			}
			_, _ = io.WriteString(stdin, "\n")
		}
	}
	_, _ = io.Copy(io.Discard, out)
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("stages: the GitHub sign-in ended: %w (%s)", err, strings.Join(tail, " / "))
	}
	return nil
}

// LastCommit implements GitHub: the newest commit on the default branch, through the API with her login.
func (g *GH) LastCommit(ctx context.Context, repo string) (time.Time, error) {
	if !repoName.MatchString(repo) {
		return time.Time{}, fmt.Errorf("stages: %q is not owner/name", repo)
	}
	bin, err := g.bin()
	if err != nil {
		return time.Time{}, err
	}
	out, err := proc.Exec{}.Run(ctx, bin, []string{"api", "repos/" + repo + "/commits?per_page=1"}, nil)
	if err != nil {
		return time.Time{}, err
	}
	return lastCommitTime(out)
}

// repoName is a GitHub owner/name.
var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

// lastCommitTime reads the committer date of the first commit of GET /repos/{repo}/commits.
func lastCommitTime(body []byte) (time.Time, error) {
	var commits []struct {
		Commit struct {
			Committer struct {
				Date string `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &commits); err != nil {
		return time.Time{}, fmt.Errorf("stages: the commit list does not read: %w", err)
	}
	if len(commits) == 0 {
		return time.Time{}, errors.New("stages: the repository has no commit")
	}
	return time.Parse(time.RFC3339, commits[0].Commit.Committer.Date)
}

// GitCLI is Git through git, found in the PATH as it is now.
type GitCLI struct{}

var _ Git = GitCLI{}

// Status implements Git: `git -C <dir> status --porcelain=v1 --branch`; its first line names the branch, any other
// line is a change.
func (GitCLI) Status(ctx context.Context, dir string) (string, bool, error) {
	bin, err := lookFresh("git")
	if err != nil {
		return "", false, err
	}
	out, err := proc.Exec{}.Run(ctx, bin, []string{"-C", dir, "status", "--porcelain=v1", "--branch"}, nil)
	if err != nil {
		return "", false, err
	}
	return parseStatus(out)
}

// parseStatus reads git's porcelain status with --branch.
func parseStatus(out []byte) (string, bool, error) {
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "## ") {
		return "", false, errors.New("stages: git status names no branch")
	}
	head := strings.TrimPrefix(lines[0], "## ")
	branch, _, _ := strings.Cut(head, "...")
	branch = strings.TrimPrefix(branch, "No commits yet on ")
	if i := strings.IndexByte(branch, ' '); i >= 0 {
		branch = branch[:i]
	}
	return branch, len(lines) == 1, nil
}
