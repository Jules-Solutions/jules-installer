package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestQuietGitEnv(t *testing.T) {
	got := quietGitEnv([]string{"PATH=/bin", "git_askpass=/x/ask", "SSH_ASKPASS=/x/ask", "GCM_INTERACTIVE=always", "GIT_TERMINAL_PROMPT=1", "GIT_SSH_COMMAND=old", "SSH_AUTH_SOCK=/agent"}, "C:/x/ssh.exe")
	want := []string{"PATH=/bin", "SSH_AUTH_SOCK=/agent", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never",
		"GIT_SSH_COMMAND=C:/x/ssh.exe -o BatchMode=yes -o ConnectTimeout=10"}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q\nwant  %q", got, want)
	}
}

// The real git against a stand-in for ssh: it gets the options that make it fail instead of ask, and a clone that
// works (a local repository) still works.
func TestGitCloneAsksNothing(t *testing.T) {
	if !hasGit() {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	ssh := filepath.Join(dir, "fakessh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\necho \"$@\" >> '"+filepath.ToSlash(seen)+"'\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", "sh '"+filepath.ToSlash(ssh)+"'")
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	start := time.Now()
	if err := gitClone("git@github.com:Jules-Solutions/nobody-vault.git", filepath.Join(dir, "a")); err == nil {
		t.Error("the clone worked without ssh")
	}
	args, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("git did not start the user's own ssh command: %v", err)
	}
	if !strings.Contains(string(args), "-o BatchMode=yes") || time.Since(start) > time.Minute {
		t.Errorf("ssh got %q after %v", args, time.Since(start))
	}

	src := filepath.Join(dir, "src")
	for _, a := range [][]string{{"init", "-q", src}, {"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	url := "file://" + filepath.ToSlash(src)
	if runtime.GOOS == "windows" {
		url = "file:///" + filepath.ToSlash(src)
	}
	if err := gitClone(url, filepath.Join(dir, "b")); err != nil {
		t.Errorf("a clone that needs no answer: %v", err)
	}
}
