// Package guidemo feeds the window recorded engine output instead of running
// the engine: for the preview, the screenshots of every page in both forms of
// address, and the local proof that the real window renders. It is never part
// of the shipped program (cmd/jules-setup does not import it).
package guidemo

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
)

// ProfileJSON is contracts.md section 2's example with a size hint.
const ProfileJSON = `{
  "v": 1, "client": "anna", "name": "Anna", "address": "du",
  "vault": { "mode": "clone", "repo": "Jules-Solutions/Beispiel.Life", "dir": "%USERPROFILE%\\Beispiel.Life",
             "size_hint": "4 GB", "rebuild": [ { "kind": "uv-venv", "python": "3.13", "path": ".venv" } ] },
  "steps": [ { "id": "30", "script": "setup/steps/30-New-Vault.ps1", "args": { "Mode": "clone" } } ],
  "extras": ["obsidian"],
  "texts": "i18n/profile.de.toml",
  "support": { "offer": true, "modes": ["auf-anfrage"], "tailnet": "tail000000" }
}`

// Profile returns the fixture profile in the given form of address.
func Profile(addr i18n.Address) *profile.Profile {
	p, err := profile.Parse([]byte(ProfileJSON))
	if err != nil {
		panic(err) // the fixture is a constant; its test keeps it valid
	}
	p.Address = addr
	if addr == i18n.Sie {
		p.Name = "Peter"
		p.Client = "muster"
	}
	return p
}

// js formats one ##JS line.
func js(step, kind, id, key string) string {
	return fmt.Sprintf(`##JS {"v":1,"step":%q,"kind":%q,"id":%q,"text_key":%q}`, step, kind, id, key)
}

var (
	userPrograms  = []string{"op", "git", "gh", "uv", "claude", "pwsh", "terminal", "oh-my-posh", "fastfetch", "glow"}
	adminPrograms = []string{"programmordner", "langpfade", "node", "tailscale", "openssh"}
	localSteps    = []string{"jules-local"}
	profileSteps  = []string{"obsidian"}
)

func checkRows(addr i18n.Address) []gui.CheckRow {
	return []gui.CheckRow{
		{Label: gui.T("pruefen.zeile.windows"), Value: gui.Text{Key: "pruefen.windows_ok", Vars: map[string]string{"edition": "Windows 11 Home", "version": "24H2"}}, Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.konto"), Value: gui.T("pruefen.konto_microsoft"), Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.admin"), Value: gui.T("pruefen.admin_ja"), Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.sac"), Value: gui.T("pruefen.sac_auswertung"), Tone: gui.ToneNote},
		{Label: gui.T("pruefen.zeile.skripte"), Value: gui.T("pruefen.skripte_ok"), Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.speicher"), Value: gui.Text{Key: "pruefen.speicher_ok", Vars: map[string]string{"frei": "212 GB"}}, Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.internet"), Value: gui.T("pruefen.internet_ok"), Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.vorhanden"), Value: gui.Text{Key: "pruefen.vorhanden_liste", Vars: map[string]string{"programme": "Git, Windows Terminal"}}, Tone: gui.ToneOK},
		{Label: gui.T("pruefen.zeile.fernzugriff"), Value: gui.T("pruefen.fernzugriff_keiner"), Tone: gui.ToneOK},
	}
}

// Scene is a page at its most telling moment, for one screenshot.
func Scene(page gui.PageID, addr i18n.Address) *gui.State {
	s := gui.NewState(addr, "")
	p := Profile(addr)
	s.Name = p.Name
	done := func(pages ...gui.PageID) {
		for _, q := range pages {
			s.Phases[q] = gui.PhaseDone
		}
	}
	if page != gui.PageWillkommen {
		s.ApplyProfile(p)
		done(gui.PageWillkommen, gui.PageAnmelden)
		s.SignIn.Step = "done"
	}
	switch page {
	case gui.PageAnmelden:
		s.SignIn.Step = ""
		s.Phases[gui.PageAnmelden] = gui.PhaseWaiting
	case gui.PagePruefen:
		s.Check = checkRows(addr)
		done(gui.PagePruefen)
	case gui.PageEinverstanden:
		s.Check = checkRows(addr)
		done(gui.PagePruefen, gui.PageEinverstanden)
		s.PlanIDs = append(append([]string{"1password"}, userPrograms...), "node", "tailscale")
		s.NeedAdmin = true
		s.VaultAlias = `C:\Users\anna\Beispiel_Alt`
	case gui.PageProgramme:
		s.Consent.Given = true
		s.Programmes.Part = "user"
		pr := &gui.Progress{}
		for i, id := range userPrograms {
			key, kind := "engine.20.installiert", "change"
			switch {
			case id == "git":
				key, kind = "engine.20.vorhanden", "check"
			case i >= 5:
				key, kind = "engine.20.installieren", "plan"
			}
			ev, _, _ := gui.ParseLine(js("20", kind, id, key))
			pr.Apply(ev)
		}
		s.Progress[gui.PageProgramme] = pr
	case gui.PageJulesLocal:
		s.Consent.Given = true
		pr := &gui.Progress{}
		ev, _, _ := gui.ParseLine(js("45", "change", "jules-local", "engine.20.installiert"))
		pr.Apply(ev)
		ev, _, _ = gui.ParseLine(js("45", "check", "pruefsumme", "jules_local.geprueft"))
		pr.Apply(ev)
		s.Progress[gui.PageJulesLocal] = pr
		s.MCPConnected = true // the preview shows the page as its replay ends, after step 50's check on page 7
		done(gui.PageJulesLocal)
	case gui.PageProfil:
		s.Consent.Given = true
		s.Profil.Step = "klon"
	case gui.PageClaude:
		s.Consent.Given = true
		s.Servers = []gui.Server{{Name: "JS-MCP", Connected: true, Checked: true}, {Name: "jules-local", Checked: false}}
	case gui.PageFernwartung:
		s.Consent.Given = true
		s.Support.Step = "test"
		s.Support.Tailnet = p.Support.Tailnet
		s.Support.Since = "21:42"
	case gui.PageFertig:
		s.Consent.Given = true
		done(gui.Pages...)
		s.Fertig = gui.FertigInfo{Folder: `C:\Users\` + p.Name + `\Beispiel.Life`, Shortcut: "Beispiel.Life", LogPath: `%LOCALAPPDATA%\JulesSolutions\installer\log-20261130-2142.txt`, CanDelete: true, Help: s.SupportChosen()}
	}
	return s
}

// Driver replays a run with short pauses: the window's stages without the engine.
type Driver struct {
	Addr  i18n.Address
	Pause time.Duration // between two lines; 0 means 400 ms
}

func (d *Driver) wait(ctx context.Context, n int) error {
	p := d.Pause
	if p == 0 {
		p = 400 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(n) * p):
		return nil
	}
}

// Enter replays the stage of a page.
func (d *Driver) Enter(ctx context.Context, page gui.PageID, u *gui.Updater) error {
	lines := func(step string, ids []string) error {
		for _, id := range ids {
			u.Line(js(step, "plan", id, "engine.20.installieren"))
			if err := d.wait(ctx, 1); err != nil {
				return err
			}
			u.Line(js(step, "change", id, "engine.20.installiert"))
		}
		return nil
	}
	switch page {
	case gui.PageAnmelden:
		u.Update(func(s *gui.State) { s.SignIn.Step = "" })
		if err := d.wait(ctx, 4); err != nil {
			return err
		}
		u.Update(func(s *gui.State) { s.SignIn.Step = "profile" })
		if err := d.wait(ctx, 2); err != nil {
			return err
		}
		u.Update(func(s *gui.State) { s.ApplyProfile(Profile(d.Addr)); s.SignIn.Step = "done" })
	case gui.PagePruefen:
		rows := checkRows(d.Addr)
		for i := range rows {
			if err := d.wait(ctx, 1); err != nil {
				return err
			}
			u.Update(func(s *gui.State) { s.Check = rows[:i+1] })
		}
	case gui.PageEinverstanden:
		if err := d.wait(ctx, 2); err != nil {
			return err
		}
		u.Update(func(s *gui.State) {
			s.PlanIDs = append(append([]string{"1password"}, userPrograms...), "node", "tailscale")
			s.NeedAdmin = true
		})
	case gui.PageProgramme:
		for _, step := range []string{"installieren", "anleitung", "hello", "fertig"} {
			st := step
			u.Update(func(s *gui.State) { s.Programmes.Part = "1p"; s.Programmes.OnePassword = st })
			if err := d.wait(ctx, 4); err != nil {
				return err
			}
		}
		u.Update(func(s *gui.State) { s.Programmes.Part = "user" })
		if err := lines("20", userPrograms); err != nil {
			return err
		}
		u.Update(func(s *gui.State) { s.Programmes.Part = "admin" })
		if err := d.wait(ctx, 4); err != nil {
			return err
		}
		if err := lines("20", adminPrograms); err != nil {
			return err
		}
		u.Update(func(s *gui.State) { s.Programmes.Part = "done" })
	case gui.PageJulesLocal:
		if err := lines("45", localSteps); err != nil {
			return err
		}
	case gui.PageProfil:
		for _, step := range []string{"github", "klon", "umgebung", "einrichtung"} {
			st := step
			u.Update(func(s *gui.State) { s.Profil.Step = st })
			if err := d.wait(ctx, 4); err != nil {
				return err
			}
		}
		if err := lines("70", profileSteps); err != nil {
			return err
		}
		u.Update(func(s *gui.State) { s.Profil.Step = "fertig"; s.MCPConnected = true })
	case gui.PageClaude:
		u.Update(func(s *gui.State) {
			s.Servers = []gui.Server{{Name: "JS-MCP"}, {Name: "jules-local"}}
		})
		if err := d.wait(ctx, 6); err != nil {
			return err
		}
		u.Update(func(s *gui.State) {
			for i := range s.Servers {
				s.Servers[i].Checked, s.Servers[i].Connected = true, true
			}
		})
	case gui.PageFernwartung:
		for _, step := range []string{"tailscale", "teilen", "test", "ok"} {
			st := step
			u.Update(func(s *gui.State) {
				s.Support.Step = st
				s.Support.Tailnet = s.Profile.Support.Tailnet
				s.Support.Since = time.Now().Format("15:04")
			})
			if err := d.wait(ctx, 5); err != nil {
				return err
			}
		}
	case gui.PageFertig:
		u.Update(func(s *gui.State) {
			name := strings.TrimSpace(s.Name)
			s.Fertig = gui.FertigInfo{Folder: `C:\Users\` + name + `\Beispiel.Life`, Shortcut: "Beispiel.Life", CanDelete: true, Help: s.SupportChosen()}
		})
	}
	return nil
}

// Act accepts every action; her consent and the rest change nothing here.
func (d *Driver) Act(ctx context.Context, page gui.PageID, action, value string, u *gui.Updater) error {
	if page == gui.PageEinverstanden && action == gui.ActAbbrechen {
		u.Phase(gui.PhaseStopped)
	}
	return nil
}
