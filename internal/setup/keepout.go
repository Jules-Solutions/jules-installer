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
	if checkIgnore(vault) == 0 {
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

// MCPFileInGit reports whether git would take the vault's .mcp.json into a commit although .gitignore names it: it is
// in the repository already, from before. Its history is the user's: the installer says so and changes nothing.
func MCPFileInGit(vault string) bool { return checkIgnore(vault) == 1 }

// MCPInGitHint is what the user reads when MCPFileInGit.
const MCPInGitHint = "This vault's git repository already holds .mcp.json, and the file now has your API key in it. " +
	"Before your next commit, run: git rm --cached .mcp.json"

// checkIgnore is the exit code of `git check-ignore` for the vault's .mcp.json: 0 when git ignores it, 1 when it does
// not (a file in the repository counts as not ignored), anything else when git cannot say: no git, no repository.
func checkIgnore(vault string) int {
	cmd := proc.Command(context.Background(), "git", "-C", vault, "check-ignore", "-q", "--", ".mcp.json")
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
