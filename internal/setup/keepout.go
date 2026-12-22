package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// mcpIgnore is the .gitignore line for the vault's .mcp.json, which holds the API key.
const mcpIgnore = "/.mcp.json"

// keepOutOfGit adds the vault's .mcp.json to its .gitignore, unless git ignores it already. It runs before the key is
// written, and every other line of the file stays. A vault that is no git repository gets the line too: it may become one.
func keepOutOfGit(vault string) error {
	if checkIgnore(filepath.Join(vault, ".mcp.json")) == 0 {
		return nil
	}
	path := filepath.Join(vault, ".gitignore")
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	last := "" // the last line about the file decides, as it does for git
	for _, l := range strings.Split(string(old), "\n") {
		switch l = strings.TrimSpace(l); strings.TrimPrefix(l, "!") {
		case ".mcp.json", mcpIgnore:
			last = l
		}
	}
	if last != "" && !strings.HasPrefix(last, "!") {
		return nil
	}
	eol := "\n"
	if bytes.Contains(old, []byte("\r\n")) {
		eol = "\r\n"
	}
	add := "# It holds your Jules.Solutions API key" + eol + mcpIgnore + eol
	if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
		add = eol + add
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	_, err = f.WriteString(add)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// ErrKeyInGit: git would take the vault's .mcp.json into a commit, so the API key is not written into it.
var ErrKeyInGit = errors.New("your API key must not go into the vault's git repository")

// refuseTracked is an ErrKeyInGit that says what to do when git would commit the vault's .mcp.json although .gitignore
// names it: the file is in the repository already, on purpose or from v0.4.0. A vault with an automatic backup would
// have the key in its history before anybody read a warning. A git that cannot answer inside a repository counts as a
// yes, also when the file is not on the disk: git may hold it all the same. The history is the user's: nothing is
// changed there.
func refuseTracked(vault string) error {
	path := filepath.Join(vault, ".mcp.json")
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p // the file mergeServers writes
	}
	switch code := checkIgnore(path); {
	case code == 0, code != 1 && !inRepository(filepath.Dir(path)):
		return nil
	case code != 1:
		return fmt.Errorf("%w, and git cannot say whether it holds .mcp.json. Check that \"git status\" works in the vault's "+
			"folder, and run the installer again", ErrKeyInGit)
	}
	msg := "it holds .mcp.json. If the file is shared on purpose, leave it. If not, run \"git rm --cached .mcp.json\" in the " +
		"vault's folder, commit, and run the installer again"
	if old, _ := os.ReadFile(path); bytes.Contains(old, []byte("dck_")) {
		msg += ". There is an API key in the file already: create a new one and revoke the old one"
	}
	return fmt.Errorf("%w: %s", ErrKeyInGit, msg)
}

// inRepository looks for a .git in dir and above it, for the case that git itself does not answer.
func inRepository(dir string) bool {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

// checkIgnore is the exit code of `git check-ignore` for the file at path: 0 when git ignores it, 1 when it does not (a
// file in the repository counts as not ignored), anything else when git cannot say: no git, no repository.
func checkIgnore(path string) int {
	cmd := proc.Command(context.Background(), "git", "-C", filepath.Dir(path), "check-ignore", "-q", "--", filepath.Base(path))
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	return -1
}
