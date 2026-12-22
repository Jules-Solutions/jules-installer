package stages

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Page 5's note when the admin part did not finish (a draft for his read at t52).
const noteAdminFehler = i18n.Key("programme.admin_fehler")

// ProgrammeStage is page 5, «Programme» (flow.md page 5): 1Password first (step 20 for the app and its CLI, then
// page 5a's key store), then her programs (steps 10 and 20 in her scope, no prompt), then the machine part (5c): the
// one admin prompt, with the rows steps 10 and 20 left to the machine scope and, when she chose it on page 4, the
// support setup in the same elevated run (support-gate.md, Machine setup; internal/support).
type ProgrammeStage struct {
	Steps   Runner
	Setup   *Setup
	Key     *KeyStage // 5a
	Machine Elevated  // 5c; nil: this program has no elevated phase, and the page names what waits for one
	// Outcome takes what 5c did for the support setup to page 9.
	Outcome *MachineOutcome
	// SupportAvailable reports whether this build can set up support; nil: support.Available (the support key).
	SupportAvailable func() error
	// PC is the support setup's pc argument (privat or verwaltet); nil: step 00's record says (pcKind).
	PC func() string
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
	// 5b: her programs, as her, no prompt. The rows that wait for the machine scope are what 5c installs.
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
	var mode string
	u.Read(func(st *gui.State) { mode = st.Consent.Support })
	// The support setup goes into 5c's run when she chose it and this build can set it up.
	var sup *elevate.Entry
	if supportChosen(mode) && p.Machine != nil {
		pc := p.PC
		if pc == nil {
			pc = defaultPC(p.Log)
		}
		e, err := supportEntry(mode, pc(), p.SupportAvailable)
		if err != nil {
			p.Log.printf("programme: support is not set up in this run: %v", err)
			p.Outcome.setSupport(supportNotHere)
		} else {
			sup = e
		}
	}
	// Nothing for the admin: no prompt.
	if len(machine) == 0 && installed() && sup == nil {
		u.Update(func(st *gui.State) { st.Programmes.Part = "done" })
		return StageDone, nil
	}
	sort.Strings(machine)
	// 5c: the one admin prompt.
	if p.Machine == nil {
		p.Log.printf("programme: this program has no elevated phase; waiting for one: %s", strings.Join(machine, ", "))
		u.Update(func(st *gui.State) { st.Programmes.Part, st.Programmes.Missing = "ohne_admin", machine })
		return StageWaiting, nil
	}
	plan, rest := machinePlan(machine, sup)
	if len(rest) > 0 {
		p.Log.printf("programme: no machine step does %s; they stay missing", strings.Join(rest, ", "))
	}
	missing := append([]string(nil), machine...)
	if sup != nil {
		missing = append(missing, rowSupport)
	}
	u.Update(func(st *gui.State) { st.Programmes.Part = "admin" })
	res, err := p.Machine.Run(ctx, plan)
	switch {
	case errors.Is(err, elevate.ErrCancelled):
		if sup != nil {
			p.Outcome.setSupport(supportLater)
		}
		return p.waitLater(ctx, u, missing)
	case err != nil:
		// No result of this run, or the plan refused: nothing of the machine part is known to be done.
		if sup != nil {
			p.Outcome.setSupport(supportFailed)
		}
		u.Update(func(st *gui.State) {
			st.Programmes.Missing, st.Notes[gui.PageProgramme] = missing, gui.T(noteAdminFehler)
		})
		return "", err
	}
	showResult(res, u.Line, p.Log)
	if sup != nil {
		if s, ok := stepResult(res, sup.Step); ok && entryDone(s) {
			p.Outcome.setSupport(supportSetUp)
		} else {
			p.Outcome.setSupport(supportFailed) // page 9 says so; the programs of 5c are this page's
		}
	}
	var sstep string
	if sup != nil {
		sstep = sup.Step
	}
	if failed := failedSteps(plan, res, sstep); len(failed) > 0 {
		u.Update(func(st *gui.State) { st.Notes[gui.PageProgramme] = gui.T(noteAdminFehler) })
		return "", fmt.Errorf("%w: the admin part's steps %s", ErrStepFailed, strings.Join(failed, ", "))
	}
	if len(rest) > 0 {
		u.Update(func(st *gui.State) { st.Programmes.Part, st.Programmes.Missing = "ohne_admin", rest })
		return StageWaiting, nil
	}
	u.Update(func(st *gui.State) { st.Programmes.Part = "done" })
	return StageDone, nil
}

// waitLater is 5c after she said no at the prompt (REQ-GI-005): the page names what is missing and waits for
// «Später mit Administrator»; the stage waits, and a start after the rest is done asks again.
func (p *ProgrammeStage) waitLater(ctx context.Context, u PageUpdater, missing []string) (string, error) {
	later := make(chan struct{})
	p.mu.Lock()
	p.later = later
	p.mu.Unlock()
	u.Update(func(st *gui.State) { st.Programmes.AdminCancelled, st.Programmes.Missing = true, missing })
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

// machineLines passes every line on, and names the rows a step leaves to the machine scope: a line with args.scope
// Machine that plans the row (-WhatIf) or says it waits for the admin prompt. A row already in place (a check line,
// "schon installiert") or changed in her scope is not the elevated phase's to do.
type machineLines struct {
	LineUpdater
	on func(id string)
}

func (m *machineLines) Line(raw string) {
	m.LineUpdater.Line(raw)
	ev, ok, err := gui.ParseLine(raw)
	if !ok || err != nil || ev.ID == "" || ev.Args["scope"] != "Machine" {
		return
	}
	if ev.Kind == gui.KindNote || ev.Kind == gui.KindPlan {
		m.on(ev.ID)
	}
}
