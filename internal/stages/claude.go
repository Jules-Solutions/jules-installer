package stages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	// Servers runs `claude mcp list` in dir, under op run with refs, and returns its servers and whether each is
	// connected.
	Servers(ctx context.Context, dir string, refs map[string]string) (map[string]bool, error)
}

// ClaudeStage is page 8, «Claude» (flow.md page 8): Windows Terminal opens in her vault with Claude Code, through her
// launcher (step 70), which reads her key from 1Password; she signs in to claude.ai and trusts the folder. The
// program then asks `claude mcp list` until JS-MCP and jules-local are both connected.
type ClaudeStage struct {
	Setup  *Setup
	Claude Claude
	Poll   time.Duration // 0: 5 seconds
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
	ref, err := c.Setup.KeyRef(ctx)
	if err != nil {
		return "", err
	}
	vault := d.VaultDir()
	c.mu.Lock()
	open := !c.opened
	c.opened = true
	c.mu.Unlock()
	if open {
		if err := c.Claude.Open(vault, c.argv(d)); err != nil {
			c.mu.Lock()
			c.opened = false
			c.mu.Unlock()
			return "", err
		}
	}
	keyVar := d.setting("PlatformKeyEnv", "JULES_API_KEY")
	if !envName.MatchString(keyVar) {
		return "", errors.New("stages: the profile's PlatformKeyEnv is not a variable name")
	}
	poll := c.Poll
	if poll <= 0 {
		poll = 5 * time.Second
	}
	wait := c.Wait
	if wait <= 0 {
		wait = 15 * time.Minute
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	u.Phase(gui.PhaseWaiting) // she signs in to Claude in the terminal
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		got, err := c.Claude.Servers(ctx, vault, map[string]string{keyVar: string(ref)})
		if err != nil {
			c.Log.printf("claude: claude mcp list: %v", err)
		} else {
			all := true
			now := make([]gui.Server, 0, len(claudeServers))
			for _, n := range claudeServers {
				ok := got[n]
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

// Servers implements Claude: `op run -- claude mcp list` in dir.
func (cl ClaudeCLI) Servers(ctx context.Context, dir string, refs map[string]string) (map[string]bool, error) {
	claude, err := lookFresh("claude")
	if err != nil {
		return nil, err
	}
	op, err := lookOp()
	if err != nil {
		return nil, err
	}
	cmd := proc.Command(ctx, op, "run", "--", claude, "mcp", "list")
	cmd.Dir = dir
	env := os.Environ()
	for k, v := range refs {
		if !strings.HasPrefix(v, "op://") {
			return nil, errors.New("stages: a reference for op run is not op://")
		}
		env = withEnv(env, k, v)
	}
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parseMCPList(string(out)), nil
}

// parseMCPList reads `claude mcp list`: one line per server, "<name>: <command or url> - ✓ Connected" when it is.
func parseMCPList(out string) map[string]bool {
	got := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		name, rest, ok := strings.Cut(line, ": ")
		if !ok || strings.ContainsAny(name, " \t") || name == "" {
			continue
		}
		got[name] = strings.HasSuffix(strings.TrimSpace(rest), "Connected")
	}
	return got
}
