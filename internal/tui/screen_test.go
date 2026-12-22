package tui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Jules-Solutions/jules-installer/internal/audit"
	"github.com/Jules-Solutions/jules-installer/internal/auth"
	"github.com/Jules-Solutions/jules-installer/internal/config"
	"github.com/Jules-Solutions/jules-installer/internal/setup"
)

// still shows one screen through Bubbletea's own renderer: nothing before the window's size is known, then the screen.
type still struct {
	m     Model
	sized bool
}

func (s still) Init() tea.Cmd { return nil }

func (s still) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.m.width, s.m.height, s.sized = msg.Width, msg.Height, true
		return s, tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tea.Quit() })
	}
	return s, nil
}

func (s still) View() string {
	if !s.sized {
		return ""
	}
	return s.m.View()
}

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// onScreen is what a user sees of m in a window of that size: Bubbletea drops the lines above the window's height from
// the top and cuts each line at its width. Line breaks and indents are one space, as he reads it.
func onScreen(t *testing.T, m Model, width, height int) string {
	t.Helper()
	var out bytes.Buffer
	p := tea.NewProgram(still{m: m}, tea.WithOutput(&out), tea.WithInput(nil), tea.WithoutSignalHandler())
	go p.Send(tea.WindowSizeMsg{Width: width, Height: height})
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(ansiSeq.ReplaceAllString(out.String(), " ")), " ")
}

// uvError is the shape of a failed `uv tool install`: what failed, a long path, the cause, and the advice.
const uvError = "uv tool install: uv.exe: exit status 2: error: Failed to install entrypoint\n" +
	"  Caused by: failed to remove file `C:\\Users\\a-long-user-name\\AppData\\Roaming\\uv\\tools\\jules-local\\Scripts\\jules.exe`: " +
	"Access is denied. (os error 5). Close Claude Code and run the installer again"

// trackedVault is a vault whose repository holds .mcp.json with a key in it, and what the installer says about it: the
// longest of its reasons, and the one with steps to take.
func trackedVault(t *testing.T) (string, error) {
	t.Helper()
	vault := t.TempDir()
	if err := os.WriteFile(filepath.Join(vault, ".mcp.json"), []byte(`{"mcpServers":{"jules":{"headers":{"X-API-Key":"dck_old"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} { // in the index is enough
		if out, err := exec.Command("git", append([]string{"-C", vault}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_, err := setup.WriteMCPConfigForTier(config.TierFull, vault, "dck_new", "")
	if !errors.Is(err, setup.ErrKeyInGit) {
		t.Fatalf("the tracked file: %v", err)
	}
	return vault, err
}

// The re-run menu's own way to write the file: refused too, and read whole in the smallest window. There the heading may
// scroll out: this test's long paths take a line more than a user's.
func TestTheMenuWritesNoKeyIntoATrackedFile(t *testing.T) {
	vault, inGit := trackedVault(t)
	m, _ := tier1Model(t, nil)
	cfg := config.DefaultConfig()
	cfg.Auth.APIKey, cfg.Local.Tier, cfg.Local.VaultPath, cfg.Local.MCPPath = "dck_new", config.TierFull, vault, filepath.Join(vault, ".mcp.json")
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	m.state, m.rerunCursor = stateRerun, rerunRewriteMCP
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	for _, size := range [][2]int{{80, 24}, {120, 30}} {
		got := onScreen(t, m, size[0], size[1])
		for _, w := range []string{"What would you like to do?", "3. Re-write MCP config", inGit.Error(), "to confirm."} {
			if !strings.Contains(got, w) {
				t.Errorf("%dx%d, not on the screen: %q\n%s", size[0], size[1], w, got)
			}
		}
		if size[0] == 120 && !strings.Contains(got, "Setup Already Configured") {
			t.Errorf("no heading:\n%s", got)
		}
	}
	if b, err := os.ReadFile(cfg.Local.MCPPath); err != nil || strings.Contains(string(b), "dck_new") {
		t.Errorf("the file holds the new key (%v)", err)
	}
}

func TestTheLastScreenFitsTheWindow(t *testing.T) {
	_, inGit := trackedVault(t)
	long := "uv tool install: uv.exe: exit status 2:"
	for i := range 48 {
		long += fmt.Sprintf("\n + package-%d==1.%d.0", i, i)
	}
	long += "\nerror: no such host. Close Claude Code and run the installer again"
	for _, size := range [][2]int{{80, 24}, {120, 30}} {
		for _, tc := range []struct {
			name                 string
			vault, local, config error
			want                 []string
		}{
			{"uv's reason", nil, errors.New(uvError), nil,
				[]string{"jules-local not installed: uv tool install", "Access is denied", "Close Claude Code and run the installer again"}},
			{"a reason of 50 lines", nil, errors.New(long), nil,
				[]string{"jules-local not installed: uv tool install", "no such host", "Close Claude Code and run the installer again"}},
			{"all three failed", errors.New("scaffold failed: denied"), errors.New(uvError), errors.New("writing .mcp.json: denied"),
				[]string{"Vault not set up: scaffold failed", "jules-local not installed", "MCP config not written: writing .mcp.json: denied"}},
			{"the key's file is in git", nil, errors.New(uvError), inGit,
				[]string{"jules-local not installed", "MCP config not written: " + inGit.Error()}},
			{"the key's file is in git, nothing else", nil, nil, inGit,
				[]string{"MCP config not written: " + inGit.Error()}},
		} {
			t.Run(fmt.Sprintf("%s, %dx%d", tc.name, size[0], size[1]), func(t *testing.T) {
				m, _ := tier1Model(t, nil)
				m.auditResults = []audit.Check{{}}
				m.vaultDownloadMethod, m.setupConfigMCP, m.mcpPathWritten = "scaffold", true, `C:\Users\sacuser\Sacuser.Life\.mcp.json`
				m.vaultDownloadErr, m.installLocalErr, m.mcpWriteErr = tc.vault, tc.local, tc.config
				m.state = stateDone
				got := onScreen(t, m, size[0], size[1])
				for _, w := range append(tc.want, "Setup incomplete", "Run the installer again to retry", "to exit.") {
					if !strings.Contains(got, w) {
						t.Errorf("not on the screen: %q\n%s", w, got)
					}
				}
			})
		}
	}
}

// A sign-in the user has left ends in the background, the browser's by its timeout. v0.4.0 answered with "Something
// went wrong" wherever he was by then, also in the middle of the setup.
func TestASignInHeHasLeftSaysNothing(t *testing.T) {
	late := authDoneMsg{method: auth.MethodBrowser, try: 1, err: errors.New("not finished")}
	m, _ := tier1Model(t, nil)
	m.state, m.width = stateWelcome, 80
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.apiKey = ""
	next, _ := m.startAuth()
	m = next.(Model)
	if m.state != stateAuth || m.authState != authStateBrowser || m.authTry != 1 {
		t.Fatalf("state %d, sign-in %d, try %d", m.state, m.authState, m.authTry)
	}

	// On its own screen the user reads why, and how to go on.
	on, _ := step(t, m, late)
	if got := onScreen(t, on, 80, 24); on.state != stateAuth || !strings.Contains(got, "not finished") || !strings.Contains(got, "b to open the browser again") {
		t.Errorf("state %d:\n%s", on.state, got)
	}
	again, cmd := step(t, on, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	if cmd == nil || again.authErrMsg != "" || again.authTry != 2 {
		t.Errorf("b: cmd %v, message %q, try %d; want a new sign-in", cmd != nil, again.authErrMsg, again.authTry)
	}
	if again, _ = step(t, again, late); again.authErrMsg != "" {
		t.Errorf("the first try's end shows while the second runs: %q", again.authErrMsg)
	}

	// He pastes a key instead: the browser's end changes no later screen.
	key, _ := step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if key.authState != authStateAPIKey {
		t.Fatalf("k: sign-in %d", key.authState)
	}
	if key, _ = step(t, key, late); key.state != stateAuth || key.authErrMsg != "" {
		t.Errorf("on the key's screen: state %d, message %q", key.state, key.authErrMsg)
	}
	in, _ := step(t, key, authDoneMsg{apiKey: "dck_pasted", method: auth.MethodAPIKey, try: 2})
	if in.authState != authStateSuccess || in.apiKey != "dck_pasted" {
		t.Fatalf("signed in: %d, key %q", in.authState, in.apiKey)
	}
	for _, s := range []state{stateAuth, stateAudit, stateSetup, stateDownload, stateConfig, stateDone} {
		in.state = s
		for _, end := range []authDoneMsg{late, {apiKey: "dck_browser", method: auth.MethodBrowser, try: 1}} {
			if got, _ := step(t, in, end); got.state != s || got.apiKey != "dck_pasted" || got.err != nil {
				t.Errorf("state %d: moved to %d, key %q, error %v", s, got.state, got.apiKey, got.err)
			}
		}
	}

	// A wrong key: the reason, and the field stays.
	bad, _ := step(t, key, authDoneMsg{method: auth.MethodAPIKey, try: key.authTry, err: errors.New("key rejected by server")})
	if got := onScreen(t, bad, 80, 24); bad.state != stateAuth || !strings.Contains(got, "key rejected by server") || !strings.Contains(got, "Press Enter to validate") {
		t.Errorf("a wrong key: state %d\n%s", bad.state, got)
	}
}
