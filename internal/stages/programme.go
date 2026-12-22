package stages

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

// Elevated is page 5's machine part (flow.md 5c): the one admin prompt and the elevated phase,
// `jules-installer.exe --elevated <plan>`, behind t25's trust boundary (internal/elevate). Part 2 of t26 wires it;
// until then the program has none, and page 5 names the parts that wait for it.
type Elevated interface {
	// Run writes the plan for need, starts the elevated phase, waits for it and reads its result. cancelled: she
	// said no at the admin prompt (REQ-GI-005).
	Run(ctx context.Context, need MachineNeeds, line func(string)) (cancelled bool, err error)
}

// MachineNeeds is what the user phase found for the elevated phase.
type MachineNeeds struct {
	Packages []string // the machine-wide programs, by row id (step 20's lines with args.scope Machine)
	Support  string   // her support choice on page 4
}

// ProgrammeStage is page 5, «Programme» (flow.md page 5): 1Password first (step 20 for the app and its CLI, then
// page 5a's key store), then her programs (steps 10 and 20 in her scope, no prompt), then the machine part (5c).
type ProgrammeStage struct {
	Steps   Runner
	Setup   *Setup
	Key     *KeyStage // 5a
	Machine Elevated  // 5c; nil: not built in this version
	// ProgramInstalled reports whether the program already sits in %ProgramFiles%\Jules Solutions; nil checks the
	// file. Without it, the elevated phase has the program to install.
	ProgramInstalled func() bool
	Log              Logf

	mu    sync.Mutex
	later chan struct{} // closed by «Später mit Administrator»
}

var _ Stage = (*ProgrammeStage)(nil)

// onePassword are step 20's packages page 5a needs: the 1Password app and its CLI.
const onePassword = "1password,op"

// Enter implements Stage.
func (p *ProgrammeStage) Enter(ctx context.Context, u PageUpdater) (string, error) {
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PageProgramme)
		delete(st.Notes, gui.PageProgramme)
		st.Programmes = gui.Programmes{Part: "1p", OnePassword: "installieren"}
	})
	u.Phase(gui.PhaseRunning)
	d, err := p.Setup.Disk()
	if err != nil {
		return "", err
	}
	// 5a: the 1Password app and its CLI, in her scope, then her key into it.
	only := Step{ID: "20", Script: step20, Args: []string{"-Client", d.Client, "-Only", onePassword}}
	if err := runSteps(ctx, p.Steps, []Step{only}, u, nil, p.Log); err != nil {
		return "", err
	}
	if p.Key != nil {
		if err := p.Key.Enter(ctx, u); err != nil {
			return "", err
		}
		u.Phase(gui.PhaseRunning)
	}
	// 5b: her programs, as her, no prompt. The lines that name the machine scope are what 5c installs.
	u.Update(func(st *gui.State) { st.Programmes.Part = "user" })
	var machine []string
	seen := map[string]bool{}
	collect := &machineLines{LineUpdater: u, on: func(id string) {
		if !seen[id] {
			seen[id] = true
			machine = append(machine, id)
		}
	}}
	user := []Step{
		{ID: "10", Script: step10, Args: []string{"-Client", d.Client}},
		{ID: "20", Script: step20, Args: []string{"-Client", d.Client}},
	}
	if err := runSteps(ctx, p.Steps, user, collect, nil, p.Log); err != nil {
		return "", err
	}
	installed := p.ProgramInstalled
	if installed == nil {
		installed = programInstalled
	}
	var support string
	u.Read(func(st *gui.State) { support = st.Consent.Support })
	if len(machine) == 0 && installed() && !supportChosen(support) {
		u.Update(func(st *gui.State) { st.Programmes.Part = "done" })
		return StageDone, nil
	}
	sort.Strings(machine)
	// 5c: the one admin prompt.
	if p.Machine == nil {
		p.Log.printf("programme: the elevated phase is not built in this version; waiting for it: %s", strings.Join(machine, ", "))
		u.Update(func(st *gui.State) { st.Programmes.Part, st.Programmes.Missing = "ohne_admin", machine })
		return StageWaiting, nil
	}
	u.Update(func(st *gui.State) { st.Programmes.Part = "admin" })
	cancelled, err := p.Machine.Run(ctx, MachineNeeds{Packages: machine, Support: support}, u.Line)
	if err != nil {
		return "", err
	}
	if !cancelled {
		u.Update(func(st *gui.State) { st.Programmes.Part = "done" })
		return StageDone, nil
	}
	// She said no: the page names what is missing and waits for «Später mit Administrator» (or «Nochmals»).
	later := make(chan struct{})
	p.mu.Lock()
	p.later = later
	p.mu.Unlock()
	u.Update(func(st *gui.State) { st.Programmes.AdminCancelled, st.Programmes.Missing = true, machine })
	u.Phase(gui.PhaseWaiting)
	select {
	case <-later:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	u.Phase(gui.PhaseRunning)
	return StageWaiting, nil
}

// Act implements Stage: «Später mit Administrator» goes on without the machine part.
func (p *ProgrammeStage) Act(_ context.Context, action, _ string, _ PageUpdater) (bool, error) {
	if action != gui.ActSpaeter {
		return false, nil
	}
	p.mu.Lock()
	if p.later != nil {
		close(p.later)
		p.later = nil
	}
	p.mu.Unlock()
	return true, nil
}

func supportChosen(s string) bool { return s == gui.SupportOnRequest || s == gui.SupportStanding }

// machineLines passes every line on, and names the rows a step marks for the machine scope (args.scope Machine).
type machineLines struct {
	LineUpdater
	on func(id string)
}

func (m *machineLines) Line(raw string) {
	m.LineUpdater.Line(raw)
	if ev, ok, err := gui.ParseLine(raw); ok && err == nil && ev.ID != "" && ev.Args["scope"] == "Machine" {
		m.on(ev.ID)
	}
}
