package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Jules-Solutions/jules-installer/internal/audit"
	"github.com/Jules-Solutions/jules-installer/internal/auth"
	"github.com/Jules-Solutions/jules-installer/internal/config"
	"github.com/Jules-Solutions/jules-installer/internal/setup"
	"github.com/Jules-Solutions/jules-installer/internal/signin"
)

// These tests walk the screens as a user does: the real program in Bubbletea's own loop, its input the bytes a terminal
// sends, its output what a window of 80x24 shows. In v0.4.0 the key field and the vault path took no input at all, and
// every test of single functions was green.

const (
	goodKey = "dck_kdqb0123456789abcdefkdqbkdqb0123456789abcdefkdqb0123456789abcdef" // the letters are commands on other screens
	badKey  = "dck_refused"
)

// authServer stands for jules-auth: it knows goodKey, its sign-in page sends the browser back with a one-time code, and
// the code with its verifier buys goodKey.
func authServer(t *testing.T) *httptest.Server {
	return authServerTo(t, func(w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"api_key":"`+goodKey+`","user_id":"u"}`)
	})
}

// authServerTo is authServer whose exchange of a right code and verifier answers with token.
func authServerTo(t *testing.T, token func(http.ResponseWriter)) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	challenges := map[string]string{} // one-time code -> code_challenge
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/api-key/verify", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key string `json:"key"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		// Word for word what the live service answers.
		if in.Key != goodKey {
			_, _ = io.WriteString(w, `{"valid":false,"error":{"message":"Invalid API key","code":"KEY_NOT_FOUND"},"key":null}`)
			return
		}
		_, _ = io.WriteString(w, `{"valid":true,"error":null,"key":{"id":"k","userId":"u"}}`)
	})
	mux.HandleFunc("/installer/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			http.Error(w, "no PKCE", http.StatusBadRequest)
			return
		}
		code := fmt.Sprintf("code-%d", time.Now().UnixNano())
		mu.Lock()
		challenges[code] = q.Get("code_challenge")
		mu.Unlock()
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"state": {q.Get("state")}, "code": {code}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("/api/auth/installer/token", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Code, Verifier string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		challenge, ok := challenges[in.Code]
		delete(challenges, in.Code)
		mu.Unlock()
		if !ok || signin.Challenge(in.Verifier) != challenge {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		token(w)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// walk is a running installer.
type walk struct {
	t    *testing.T
	home string
	auth string
	p    *tea.Program
	in   *io.PipeWriter
	done chan Model

	mu   sync.Mutex
	view string
}

// watched is the installer's model; it tells the walk every screen it draws.
type watched struct {
	Model
	w *walk
}

func (m watched) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.Model.Update(msg)
	return watched{next.(Model), m.w}, cmd
}

func (m watched) View() string {
	v := m.Model.View()
	m.w.mu.Lock()
	m.w.view = v
	m.w.mu.Unlock()
	return v
}

// newHome is a user's empty home, and a PC on which nothing of the installer's work leaves the test.
func newHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, k := range []string{"USERPROFILE", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, home)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PATH", "") // no git: the vault is scaffolded, and nothing goes to the network
	swap(t, &runAudit, func() []audit.Check {
		return []audit.Check{{Name: "Platform", Status: audit.StatusPass, Version: "test"}, {Name: "Claude Code", Status: audit.StatusFail, Detail: "not found"}}
	})
	swap(t, &installMissing, func([]audit.Check, string) []audit.InstallResult {
		return []audit.InstallResult{{Name: "Claude Code", Detail: "no such host " + strings.Repeat("long ", 80)}}
	})
	swap(t, &launchClaude, func(string) error { return errors.New("Claude Code is not installed") })
	swap(t, &installJulesLocal, func(string) (setup.LocalInstall, error) {
		return setup.LocalInstall{Version: "9.9.9", MCPCommand: filepath.Join(home, "jules-local-mcp")}, nil
	})
	swap(t, &auth.OpenURL, func(string) error { return nil }) // a browser nobody signs in with
	return home
}

func swap[T any](t *testing.T, at *T, with T) {
	t.Helper()
	old := *at
	*at = with
	t.Cleanup(func() { *at = old })
}

func start(t *testing.T, home, authURL string) *walk {
	t.Helper()
	r, in := io.Pipe()
	w := &walk{t: t, home: home, auth: authURL, in: in, done: make(chan Model, 1)}
	m := watched{NewModelWithOptions(ModelOptions{AuthURL: authURL, Version: "test"}), w}
	p := tea.NewProgram(m, tea.WithInput(r), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	w.p = p
	go func() {
		end, err := p.Run()
		if err != nil {
			if !errors.Is(err, tea.ErrProgramKilled) { // the test is over
				t.Errorf("the program ended with %v", err)
			}
			return
		}
		w.done <- end.(watched).Model
	}()
	t.Cleanup(func() { p.Kill(); in.Close() })
	p.Send(tea.WindowSizeMsg{Width: 80, Height: 24})
	w.see("Press Enter to begin")
	return w
}

// screen is what a window of 80x24 shows, its line breaks and indents as one space: Bubbletea drops the lines above
// the window's height from the top and cuts each at its width.
func (w *walk) screen() string {
	w.mu.Lock()
	lines := strings.Split(w.view, "\n")
	w.mu.Unlock()
	lines = lines[max(0, len(lines)-24):]
	for i, l := range lines {
		lines[i] = lipgloss.NewStyle().MaxWidth(80).Render(l)
	}
	return strings.Join(strings.Fields(ansiSeq.ReplaceAllString(strings.Join(lines, "\n"), " ")), " ")
}

// see waits until the screen shows every one of texts.
func (w *walk) see(texts ...string) {
	w.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		got, missing := w.screen(), ""
		if strings.Contains(got, goodKey) || strings.Contains(got, goodKey[:12]) {
			w.t.Fatalf("the key is on the screen:\n%s", got)
		}
		for _, x := range texts {
			if !strings.Contains(got, x) {
				missing = x
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("never on the screen: %q. It shows:\n%s", missing, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// send gives the terminal's bytes to the program: letters one by one as typed, or a paste as one piece.
func (w *walk) send(s string) {
	w.t.Helper()
	if _, err := io.WriteString(w.in, s); err != nil {
		w.t.Fatal(err)
	}
}

func (w *walk) typed(s string) {
	w.t.Helper()
	for _, r := range s {
		if runtime.GOOS == "windows" {
			// A Windows console sends key events with the letter itself. Only a pipe is read in the PC's code page,
			// where the bytes of an umlaut are two other letters.
			key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
			if r == '\r' {
				key = tea.KeyMsg{Type: tea.KeyEnter}
			}
			w.p.Send(key)
			continue
		}
		w.send(string(r))
	}
}

const enter, clearLine = "\r", "\x15" // Ctrl+U

func pasted(s string) string { return "\x1b[200~" + s + "\x1b[201~" }

func (w *walk) end() Model {
	w.t.Helper()
	select {
	case m := <-w.done:
		return m
	case <-time.After(20 * time.Second):
		w.t.Fatalf("the program does not end. It shows:\n%s", w.screen())
		return Model{}
	}
}

func (w *walk) config() config.Config {
	w.t.Helper()
	cfg, err := config.LoadConfig()
	if err != nil {
		w.t.Fatal(err)
	}
	return cfg
}

func has(t *testing.T, path, text string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), text) {
		t.Errorf("%s: %v; want it to hold %q", path, err, text)
	}
}

// toKeyField goes from the start to the key field.
func (w *walk) toKeyField(tier string) {
	w.t.Helper()
	w.send(enter)
	w.see("Choose Your Install", "No vault, no jules-", "to confirm") // the line is wider than the window
	w.send(tier + enter)
	w.see("Waiting for you to log in at: "+w.auth, "k to paste a key")
	w.send("k")
	w.see("Paste your Jules.Solutions API key", "Press Enter to validate")
}

// toVaultPath goes on from a good key to the question for the vault's folder.
func (w *walk) toVaultPath() {
	w.t.Helper()
	w.see("Authenticated successfully", "Press Enter to continue")
	w.send(enter)
	w.see("Environment Audit", "1 tools can be auto-installed")
	w.send("n")
	w.see("Press Enter to continue")
	w.send(enter)
	w.see("Where should we put your vault?")
}

// A key typed letter by letter, then a vault in a folder with a space, an umlaut and the letters that are commands
// elsewhere, both servers, and the last screen.
func TestWalkATypedKeyAndANewVault(t *testing.T) {
	home := newHome(t)
	release := make(chan struct{})
	swap(t, &installJulesLocal, func(key string) (setup.LocalInstall, error) {
		if key != goodKey {
			t.Errorf("jules-local is fetched with %d characters, not with the key", len(key))
		}
		<-release
		return setup.LocalInstall{Version: "9.9.9", MCPCommand: filepath.Join(home, "jules-local-mcp")}, nil
	})
	w := start(t, home, authServer(t).URL)
	w.toKeyField("1")
	w.typed(goodKey)
	w.see(strings.Repeat("•", 20))
	w.send(enter)
	w.toVaultPath()
	vault := filepath.Join(home, "Jörg kdqb Müller.Life")
	w.send(clearLine)
	w.see("/{Name}.Life") // the empty field
	w.typed(vault)
	w.see("Müller.Life")
	w.send(enter)
	w.see("Configure Claude Code MCP connection?")
	w.send("y" + enter)
	w.see("local-only tools?", "covers the common case.", "Enter to confirm")
	w.send("y" + enter)
	w.see("Installing jules-local")
	w.send(enter + " " + enter) // no key skips the work
	time.Sleep(50 * time.Millisecond)
	w.see("Installing jules-local")
	close(release)
	w.see("Setup Complete", "Fresh vault scaffolded", "MCP config written", "jules-local installed (9.9.9)", `cd "`, `Müller.Life"`, "to exit")
	w.send("q")
	w.end()
	has(t, filepath.Join(vault, "CLAUDE.md"), "Jörg kdqb Müller")
	has(t, filepath.Join(vault, ".mcp.json"), goodKey)
	has(t, filepath.Join(vault, ".mcp.json"), "jules-local-mcp")
	has(t, filepath.Join(vault, ".gitignore"), "/.mcp.json")
	if cfg := w.config(); cfg.Local.VaultPath != vault || cfg.Auth.APIKey != goodKey || cfg.Local.Tier != config.TierFull {
		t.Errorf("config: vault %q, key taken %v, tier %q", cfg.Local.VaultPath, cfg.Auth.APIKey == goodKey, cfg.Local.Tier)
	}
}

// The ways a pasted key arrives: as one piece or as letters, with and without a line break at its end.
func TestWalkAPastedKey(t *testing.T) {
	for name, bytes := range map[string]string{
		"one piece":                         pasted(goodKey) + enter,
		"one piece with a line break":       pasted(goodKey+"\r\n") + enter,
		"letters":                           goodKey + enter,
		"letters, its line break confirms":  goodKey + "\r",
		"one piece, spaces around the text": pasted("  "+goodKey+" ") + enter,
	} {
		t.Run(name, func(t *testing.T) {
			home := newHome(t)
			w := start(t, home, authServer(t).URL)
			w.toKeyField("2")
			w.send(bytes)
			w.see("Authenticated successfully")
			w.send(enter)
			w.see("Environment Audit", "1 tools can be auto-installed")
			w.send("y") // the install fails: the reason is short, and the way on is there
			w.see("Claude Code no such host", "Install them now? y/n")
			w.send("n")
			w.see("Press Enter to continue")
			w.send(enter)
			w.see("Setup Complete", "Remote MCP only (Tier 2)", "to exit")
			w.send(enter)
			w.end()
			has(t, filepath.Join(home, ".claude.json"), goodKey)
			if w.config().Auth.APIKey != goodKey {
				t.Error("the key in config.toml is not the pasted one")
			}
		})
	}
}

func TestWalkTheBrowser(t *testing.T) {
	home := newHome(t)
	opened := make(chan string, 1)
	swap(t, &auth.OpenURL, func(u string) error {
		opened <- u
		go func() {
			if resp, err := http.Get(u); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	w := start(t, home, authServer(t).URL)
	w.send(enter)
	w.see("Choose Your Install")
	w.send("2" + enter)
	w.see("Authenticated successfully", "browser")
	if u, err := url.Parse(<-opened); err != nil || u.Path != "/installer/authorize" ||
		!strings.HasPrefix(u.Query().Get("redirect_uri"), "http://127.0.0.1:") || u.Query().Get("code_challenge_method") != "S256" {
		t.Errorf("the browser opened %v, %v", u, err)
	}
	w.send(enter)
	w.see("Environment Audit", "auto-installed") // the question: a key during the scan is dropped
	w.send("n")
	w.see("Press Enter to continue")
	w.send(enter)
	w.see("Setup Complete")
	w.send("q")
	w.end()
	has(t, filepath.Join(home, ".claude.json"), goodKey)
}

// An account that waits for approval: the screen says so and offers to stop and come back later, at once.
func TestWalkNotApprovedYet(t *testing.T) {
	home := newHome(t)
	swap(t, &auth.OpenURL, func(u string) error {
		go func() {
			if resp, err := http.Get(u); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	w := start(t, home, authServerTo(t, func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":"access_denied","error_description":"not approved"}`)
	}).URL)
	w.send(enter)
	w.see("Choose Your Install")
	w.send("2" + enter)
	w.see("Your account is not approved yet", "run the installer again later")
	w.send("q")
	w.end()
	if cfg := w.config(); cfg.Auth.APIKey != "" {
		t.Error("a key was saved")
	}
}

// A refused key and a PC without a network: the reason, and the field for another try. Each try starts empty.
func TestWalkAWrongKey(t *testing.T) {
	home := newHome(t)
	w := start(t, home, authServer(t).URL)
	w.toKeyField("2")
	w.typed(badKey + enter)
	w.see("refused this key", "Invalid API key", "Press Enter to validate")
	w.typed("my password" + enter)
	w.see("API keys start with dck_")
	if got := w.screen(); strings.Contains(got, "my pass") {
		t.Errorf("what he typed is on the screen:\n%s", got)
	}
	w.typed(goodKey + enter)
	w.see("Authenticated successfully")
}

func TestWalkWithoutANetwork(t *testing.T) {
	home := newHome(t)
	gone := authServer(t)
	gone.Close()
	w := start(t, home, gone.URL)
	w.toKeyField("1")
	w.typed(goodKey + enter)
	w.see("Jules.Solutions cannot be reached. Check your internet connection", "Press Enter to validate")
}

// The vault the user has stays as it is.
func TestWalkAnExistingVault(t *testing.T) {
	home := newHome(t)
	vault := filepath.Join(home, "Mine")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "note.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := start(t, home, authServer(t).URL)
	w.toKeyField("1")
	w.send(pasted(goodKey) + enter)
	w.toVaultPath()
	w.send(clearLine + enter)
	w.see("type a folder for your vault")
	w.send(pasted(`"~/Mine"`) + enter)
	w.see("Configure Claude Code MCP connection?")
	w.send(enter)
	w.see("local-only tools?")
	w.send(enter)
	w.see("Setup Complete", "Vault already set up")
	w.send(enter) // Claude Code is not there
	w.see("Claude Code did not start: Claude Code is not installed", "q to exit")
	w.send("q")
	w.end()
	has(t, filepath.Join(vault, "note.md"), "mine")
	has(t, filepath.Join(vault, ".mcp.json"), goodKey)
	if _, err := os.Stat(filepath.Join(vault, "CLAUDE.md")); err == nil {
		t.Error("the installer wrote its own CLAUDE.md into the user's vault")
	}
}

// Everything that can fail does. The user reads what and why, and the second run finishes the vault: in v0.4.0 it took
// the folder with the MCP config for a finished one.
func TestWalkAFailureAndTheSecondRun(t *testing.T) {
	home := newHome(t)
	server := authServer(t)
	installs := 0
	swap(t, &installJulesLocal, func(string) (setup.LocalInstall, error) {
		if installs++; installs == 1 {
			return setup.LocalInstall{}, errors.New(uvError)
		}
		return setup.LocalInstall{Version: "9.9.9", MCPCommand: filepath.Join(home, "jules-local-mcp")}, nil
	})
	blocked := filepath.Join(home, "blocked") // a file where a folder must go
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(blocked, "V.Life")

	w := start(t, home, server.URL)
	w.toKeyField("1")
	w.send(goodKey + enter)
	w.toVaultPath()
	w.send(clearLine + pasted(vault) + enter)
	w.see("Configure Claude Code MCP connection?")
	w.send(enter)
	w.see("local-only tools?")
	w.send(enter)
	w.see("Setup incomplete", "Vault not set up: scaffold failed", "jules-local not installed", "Close Claude Code and run the installer again",
		"Run the installer again to retry", "to exit")
	w.send("q")
	w.end()

	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	w = start(t, home, server.URL)
	w.send(enter)
	w.see("Setup Already Configured", "1-6 to choose")
	w.send("2" + enter)
	w.see("Environment Audit", "auto-installed")
	w.send("n")
	w.see("Press Enter to continue")
	w.send(enter)
	w.see("Where should we put your vault?")
	w.send(enter)
	w.see("Configure Claude Code MCP connection?")
	w.send(enter)
	w.see("local-only tools?")
	w.send(enter)
	w.see("Setup Complete", "Fresh vault scaffolded", "MCP config written")
	w.send("q")
	w.end()
	has(t, filepath.Join(vault, "CLAUDE.md"), "V.Life")
	has(t, filepath.Join(vault, ".mcp.json"), goodKey)
}

// Who runs the installer again keeps the local tools he chose, unless he or a flag says otherwise. v0.4.0 asked with
// "No" preselected, and --resume took them out without a word. The stored vault path can be edited: Ctrl+U clears it.
func TestWalkTheSecondRun(t *testing.T) {
	home := newHome(t)
	vault := filepath.Join(home, "A folder with a longer name than the default one has, by far")
	if err := os.MkdirAll(filepath.Join(vault, "Notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Auth.APIKey, cfg.Local.Tier, cfg.Local.VaultPath, cfg.Local.LocalToolsMCP = goodKey, config.TierFull, vault, true
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	off := false
	if m := NewModelWithOptions(ModelOptions{Resume: true}); !m.setupLocalToolsMCP {
		t.Error("--resume forgets the stored answer")
	}
	if m := NewModelWithOptions(ModelOptions{LocalToolsMCP: &off}); m.setupLocalToolsMCP {
		t.Error("--local-tools-mcp=false does not count")
	}

	w := start(t, home, authServer(t).URL)
	w.send(enter)
	w.see("Setup Already Configured", "1-6 to choose")
	w.send("2" + enter)
	w.see("Environment Audit", "auto-installed")
	w.send("n")
	w.see("Press Enter to continue")
	w.send(enter)
	w.see("Where should we put your vault?", "by far")
	w.send(clearLine)
	w.see("/{Name}.Life") // the empty field
	w.typed(vault)
	w.see("by far")
	w.send(enter)
	w.see("Configure Claude Code MCP connection?")
	w.send(enter)
	w.see("local-only tools?", "> Yes")
	w.send(enter)
	w.see("Setup Complete", "Vault already set up")
	w.send("q")
	w.end()
	has(t, filepath.Join(vault, ".mcp.json"), "jules-local-mcp")
	if !w.config().Local.LocalToolsMCP {
		t.Error("config.toml says the local tools are off")
	}
}

// The stored key is refused by now: the menu leads to a new one. v0.4.0 took any stored key and never asked again.
func TestWalkSignInAgain(t *testing.T) {
	home := newHome(t)
	cfg := config.DefaultConfig()
	cfg.Auth.APIKey, cfg.Local.Tier = badKey, config.TierRemote
	server := authServer(t)
	cfg.Auth.AuthURL = server.URL
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	w := start(t, home, "https://auth.example.test")
	w.send(enter)
	w.see("Sign in again", "1-5 to choose")
	w.send("4" + enter)
	w.see("Waiting for you to log in at: "+server.URL, "k to paste a key") // the stored address is the one in use
	w.send("k")
	w.see("Press Enter to validate")
	w.send(goodKey + enter)
	w.see("Authenticated successfully")
	w.send(enter)
	w.see("Environment Audit", "auto-installed") // the question: a key during the scan is dropped
	w.send("n")
	w.see("Press Enter to continue")
	w.send(enter)
	w.see("Setup Complete")
	w.send("q")
	w.end()
	if w.config().Auth.APIKey != goodKey {
		t.Error("config.toml still holds the refused key")
	}
	has(t, filepath.Join(home, ".claude.json"), goodKey)
}
