package stages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// ErrNotConnected: page 8 waited its time, and a server is still not connected; «Nochmals versuchen» waits again.
var ErrNotConnected = errors.New("stages: claude mcp list does not show both servers connected")

// The two servers page 8 waits for (step 50 names them in .mcp.json).
var claudeServers = []string{"JS-MCP", "jules-local"}

// Claude is Claude Code on her PC: the terminal it opens in, and `claude mcp list`.
type Claude interface {
	// Open starts Windows Terminal in dir with argv (the launcher's `claude`, or claude itself).
	Open(dir string, argv []string) error
	// Servers runs argv with `mcp list` in dir and returns the state of each server.
	Servers(ctx context.Context, dir string, argv []string) (map[string]MCPServer, error)
}

// MCPServer is one line of `claude mcp list`.
type MCPServer struct {
	Connected bool
	Pending   bool // she has not trusted the folder or not approved the server yet
}

// ClaudeStage is page 8, «Claude» (flow.md page 8): Windows Terminal opens in her vault with Claude Code, through her
// launcher (step 70), which reads her key from 1Password; she signs in to claude.ai and trusts the folder. The
// program then asks the same command for `mcp list`, until JS-MCP and jules-local are both connected: a check under a
// key of its own would call a Claude connected that has none.
//
// Each check through her launcher reads the key in a new process, and on Windows 1Password asks her again for each
// (1Password's authorization model: a sub-shell needs its own). So the program first asks claude itself, which needs
// no key, until she has approved both servers, and goes through the launcher only then; an answer that is not both
// connected is asked for again after Again, then after twice that, and so on. Where claude itself cannot be asked (one
// installed through npm is a claude.cmd, which proc.LookPath leaves out), the launcher is asked at those times.
type ClaudeStage struct {
	Setup  *Setup
	Claude Claude
	Poll   time.Duration // 0: 5 seconds
	Again  time.Duration // from the first check through the launcher to the second; 0: 20 seconds
	Wait   time.Duration // how long the page waits for both servers before it fails; 0: 15 minutes
	Log    Logf

	mu     sync.Mutex
	opened bool // the terminal opens once per run; «Nochmals versuchen» only asks again
}

var _ Stage = (*ClaudeStage)(nil)

// Enter implements Stage.
func (c *ClaudeStage) Enter(ctx context.Context, u PageUpdater) (string, error) {
	servers := make([]gui.Server, 0, len(claudeServers))
	for _, n := range claudeServers {
		servers = append(servers, gui.Server{Name: n})
	}
	u.Update(func(st *gui.State) {
		delete(st.Notes, gui.PageClaude)
		st.Servers = servers
	})
	u.Phase(gui.PhaseRunning)
	d, err := c.Setup.Disk()
	if err != nil {
		return "", err
	}
	vault, argv := d.VaultDir(), c.argv(d)
	c.mu.Lock()
	open := !c.opened
	c.opened = true
	c.mu.Unlock()
	if open {
		if err := c.Claude.Open(vault, argv); err != nil {
			c.mu.Lock()
			c.opened = false
			c.mu.Unlock()
			return "", err
		}
	}
	poll := c.Poll
	if poll <= 0 {
		poll = 5 * time.Second
	}
	wait := c.Wait
	if wait <= 0 {
		wait = 15 * time.Minute
	}
	again := c.Again
	if again <= 0 {
		again = 20 * time.Second
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	u.Phase(gui.PhaseWaiting) // she signs in to Claude in the terminal
	t := time.NewTicker(poll)
	defer t.Stop()
	plain := []string{"claude"}
	var next time.Time // no check through the launcher before
	for {
		got, err := c.Claude.Servers(ctx, vault, plain)
		hers := slices.Equal(argv, plain) // no launcher: this is how her Claude starts
		if err != nil && !hers {
			c.Log.printf("claude: claude mcp list without the launcher: %v", err)
		}
		if !hers && (err != nil || approved(got)) && !time.Now().Before(next) {
			got, err = c.Claude.Servers(ctx, vault, argv)
			hers = true
			next, again = time.Now().Add(again), 2*again
		}
		switch {
		case !hers:
		case err != nil:
			c.Log.printf("claude: claude mcp list: %v", err)
		case approved(got):
			all := true
			now := make([]gui.Server, 0, len(claudeServers))
			for _, n := range claudeServers {
				ok := got[n].Connected
				all = all && ok
				now = append(now, gui.Server{Name: n, Checked: true, Connected: ok})
			}
			u.Update(func(st *gui.State) { st.Servers = now })
			if all {
				u.Phase(gui.PhaseRunning)
				return StageDone, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", ErrNotConnected
		case <-t.C:
		}
	}
}

// approved: she has approved both servers, so claude tries to connect them. A list without one of them says nothing.
func approved(got map[string]MCPServer) bool {
	return !slices.ContainsFunc(claudeServers, func(n string) bool {
		s, ok := got[n]
		return !ok || s.Pending
	})
}

// argv is what the terminal runs: her launcher's claude command when step 70 installed it
// (%LOCALAPPDATA%\JulesSolutions\bin\<LauncherName>.cmd), else claude itself.
func (c *ClaudeStage) argv(d *OnDisk) []string {
	name := d.setting("LauncherName", "")
	if base := os.Getenv("LOCALAPPDATA"); name != "" && clientID.MatchString(name) && base != "" {
		shim := filepath.Join(base, "JulesSolutions", "bin", name+".cmd")
		if fi, err := os.Stat(shim); err == nil && fi.Mode().IsRegular() {
			return []string{shim, "claude"}
		}
		c.Log.printf("claude: the launcher %s is not there; the terminal starts claude itself", shim)
	}
	return []string{"claude"}
}

// Act implements Stage: page 8 has no actions of its own.
func (c *ClaudeStage) Act(context.Context, string, string, PageUpdater) (bool, error) {
	return false, nil
}

// ClaudeCLI is Claude on her PC through wt.exe, claude and op, each found in the PATH as it is now.
type ClaudeCLI struct {
	Log Logf
}

var _ Claude = ClaudeCLI{}

// Open implements Claude: `wt.exe -d <dir> <argv...>`.
func (ClaudeCLI) Open(dir string, argv []string) error {
	wt, err := lookFresh("wt")
	if err != nil {
		return err
	}
	cmd := proc.Command(context.Background(), wt, append([]string{"-d", dir}, argv...)...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Servers implements Claude: `<argv> mcp list` in dir.
func (cl ClaudeCLI) Servers(ctx context.Context, dir string, argv []string) (map[string]MCPServer, error) {
	exe := argv[0]
	if !filepath.IsAbs(exe) {
		p, err := lookFresh(exe)
		if err != nil {
			return nil, err
		}
		exe = p
	}
	cmd := proc.Command(ctx, exe, append(slices.Clone(argv[1:]), "mcp", "list")...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parseMCPList(string(out)), nil
}

// parseMCPList reads `claude mcp list`: one line per server, "<name>: <command or url> - ✓ Connected" when it is, and
// "- ⏸ Pending approval (run `claude` here and approve when asked)" until she has trusted the folder and approved the
// server, whether or not the key is there (measured with Claude Code 2.1.357 on 24 December 2026).
func parseMCPList(out string) map[string]MCPServer {
	got := map[string]MCPServer{}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		name, rest, ok := strings.Cut(line, ": ")
		if !ok || strings.ContainsAny(name, " \t") || name == "" {
			continue
		}
		got[name] = MCPServer{Connected: strings.HasSuffix(strings.TrimSpace(rest), "Connected"),
			Pending: strings.Contains(rest, "Pending approval")}
	}
	return got
}
