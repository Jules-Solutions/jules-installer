package stages

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
)

// GitHub is her GitHub account through the GitHub CLI, which step 30's clone uses (`gh repo clone`, after `gh auth
// setup-git`).
type GitHub interface {
	// SignedIn reports whether the GitHub CLI holds a login for github.com.
	SignedIn(ctx context.Context) (bool, error)
	// SignIn runs the browser sign-in; show gets the one-time code she types on the page it opens.
	SignIn(ctx context.Context, show func(code, url string)) error
	// LastCommit is the time of the newest commit on the default branch of repo ("owner/name").
	LastCommit(ctx context.Context, repo string) (time.Time, error)
}

// Git asks git about her vault: the branch and whether the work tree is clean (flow.md page 7, "done when").
type Git interface {
	Status(ctx context.Context, dir string) (branch string, clean bool, err error)
}

// The vault's branch when page 7 is done (flow.md page 7: clean on main).
const vaultBranch = "main"

// Page 7's notes (drafts for his read at t52).
const (
	noteProfilNichtSauber    = i18n.Key("profil.nicht_sauber")    // the profile's steps ended, but git status is not clean on main
	noteProfilNichtVerbunden = i18n.Key("profil.nicht_verbunden") // they ended, but step 50 did not say that JS-MCP took her key
)

// ProfilStage is page 7, «Dein Profil» (flow.md page 7): her GitHub sign-in when the clone needs it; for a client
// with two machines (vault.two_machines), before the clone, the date of origin's last commit and her «Erledigt,
// weiter» once she has saved and pushed on the other machine; then the profile's steps and engine step 50 in their
// number order (30, 40, 50, 60, 70); done when each exits 0, step 50 says JS-MCP took her key (HTTP 200) and her vault is
// clean on main.
type ProfilStage struct {
	Steps  Runner
	Setup  *Setup
	GitHub GitHub
	Git    Git
	Log    Logf

	mu sync.Mutex
	ok chan struct{} // closed by «Erledigt, weiter» on the two-machine question
}

var _ Stage = (*ProfilStage)(nil)

// Enter implements Stage.
func (p *ProfilStage) Enter(ctx context.Context, u PageUpdater) (string, error) {
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PageProfil)
		delete(st.Notes, gui.PageProfil)
		st.Profil = gui.ProfilStage{}
	})
	u.Phase(gui.PhaseRunning)
	d, err := p.Setup.Disk()
	if err != nil {
		return "", err
	}
	lib, err := p.Steps.Lib()
	if err != nil {
		return "", err
	}
	ref, err := p.Setup.KeyRef(ctx)
	if err != nil {
		return "", err
	}
	profileJSON, err := d.RunProfile(ref)
	if err != nil {
		return "", err
	}
	steps, err := profilSteps(d, lib, profileJSON, false)
	if err != nil {
		return "", err
	}
	v := d.Profile.Vault
	vault := d.VaultDir()
	if v.Mode == profile.VaultClone && emptyOrMissing(vault) {
		if err := p.signIn(ctx, u); err != nil {
			return "", err
		}
		if v.TwoMachines {
			if err := p.twoMachines(ctx, u, v.Repo); err != nil {
				return "", err
			}
		}
	}
	before := func(s Step) {
		step := "einrichtung"
		if s.ID == "30" {
			step = "klon"
			if v.Mode != profile.VaultClone {
				step = "einrichtung"
			}
		}
		u.Update(func(st *gui.State) { st.Profil.Step = step })
	}
	connected := false
	lines := &mcpLines{LineUpdater: u, on: func() {
		connected = true
		u.Update(func(st *gui.State) { st.MCPConnected = true })
	}}
	if err := runSteps(ctx, p.Steps, steps, lines, before, p.Log); err != nil {
		return "", err
	}
	if !connected {
		p.Log.printf("profil: step 50 ended without its HTTP 200 line for js-mcp")
		u.Update(func(st *gui.State) { st.Notes[gui.PageProfil] = gui.T(noteProfilNichtVerbunden) })
		u.Phase(gui.PhaseFailed)
		return StagePartial, nil
	}
	branch, clean, err := p.Git.Status(ctx, vault)
	if err != nil {
		return "", err
	}
	if !clean || branch != vaultBranch {
		p.Log.printf("profil: %s is on %q, clean %v; want clean on %s", vault, branch, clean, vaultBranch)
		u.Update(func(st *gui.State) {
			st.Notes[gui.PageProfil] = gui.Text{Key: noteProfilNichtSauber, Vars: map[string]string{"zweig": vaultBranch}}
		})
		u.Phase(gui.PhaseFailed)
		return StagePartial, nil
	}
	u.Update(func(st *gui.State) { st.Profil.Step = "fertig" })
	return StageDone, nil
}

// signIn is her GitHub sign-in, when the GitHub CLI holds none: the page shows the one-time code, and the browser
// opens on GitHub's page for it.
func (p *ProfilStage) signIn(ctx context.Context, u PageUpdater) error {
	ok, err := p.GitHub.SignedIn(ctx)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	u.Update(func(st *gui.State) { st.Profil.Step = "github" })
	u.Phase(gui.PhaseWaiting)
	err = p.GitHub.SignIn(ctx, func(code, url string) {
		u.Update(func(st *gui.State) { st.Profil.Code, st.Profil.URL = code, url })
	})
	u.Update(func(st *gui.State) { st.Profil.Code, st.Profil.URL = "", "" })
	if err != nil {
		return err
	}
	u.Phase(gui.PhaseRunning)
	return nil
}

// ErrNoRepo: a two-machine client's profile names no repo to read the last commit of.
var ErrNoRepo = errors.New("stages: vault.two_machines without vault.repo")

// twoMachines shows the date of origin's last commit and waits for her «Erledigt, weiter»: she saves and pushes on
// the other machine first, so the clone takes everything (flow.md page 7, the task's definition of done).
func (p *ProfilStage) twoMachines(ctx context.Context, u PageUpdater, repo string) error {
	if strings.TrimSpace(repo) == "" {
		return ErrNoRepo
	}
	at, err := p.GitHub.LastCommit(ctx, repo)
	if err != nil {
		return fmt.Errorf("stages: the last commit of %s: %w", repo, err)
	}
	ok := make(chan struct{})
	p.mu.Lock()
	p.ok = ok
	p.mu.Unlock()
	u.Update(func(st *gui.State) { st.Profil.Step, st.Profil.OriginDate = "zwei_geraete", formatDate(at) })
	u.Phase(gui.PhaseWaiting)
	select {
	case <-ok:
	case <-ctx.Done():
		return ctx.Err()
	}
	u.Phase(gui.PhaseRunning)
	return nil
}

// formatDate is a commit time as the page names it: her local day and time, 13.12.2026, 14:05.
func formatDate(t time.Time) string { return t.Local().Format("02.01.2006, 15:04") }

// Act implements Stage: «Erledigt, weiter» on the two-machine question.
func (p *ProfilStage) Act(_ context.Context, action, _ string, _ PageUpdater) (bool, error) {
	if action != gui.ActZweiGeraeteOK {
		return false, nil
	}
	p.mu.Lock()
	if p.ok != nil {
		close(p.ok)
		p.ok = nil
	}
	p.mu.Unlock()
	return true, nil
}

// emptyOrMissing: the clone has not happened yet (step 30 clones into a missing or empty folder only).
func emptyOrMissing(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err != nil || len(entries) == 0
}

// mcpLines passes every line on and reports step 50's check of her key against JS-MCP (row js-mcp, a check line:
// "MCP-Initialisierung mit dem Schlüssel: HTTP 200").
type mcpLines struct {
	LineUpdater
	on func()
}

func (m *mcpLines) Line(raw string) {
	m.LineUpdater.Line(raw)
	if ev, ok, err := gui.ParseLine(raw); ok && err == nil && ev.Step == "50" && ev.ID == "js-mcp" &&
		ev.Kind == gui.KindCheck && ev.Args["code"] == "200" {
		m.on()
	}
}
