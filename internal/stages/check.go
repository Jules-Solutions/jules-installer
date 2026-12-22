package stages

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// LineUpdater is what pages 3 and 4 report through: the page's state, and the engine's lines (*gui.Updater: each
// ##JS line becomes a row of the page's list, and every line goes to the log).
type LineUpdater interface {
	Updater
	Line(raw string)
}

// ReportSender uploads the check's report to her platform account, where Jules sees it («Bericht an Jules senden»,
// flow.md page 3; her click only). jules-api has no route for it yet, so the program wires none, and the page does
// not offer the button until one is wired (gui.State.NoReport).
type ReportSender interface {
	Send(ctx context.Context, r Report) error
}

// Report is what «Bericht an Jules senden» uploads: the check's record and the lines of its run.
type Report struct {
	Record []byte   // preflight-<time>.json as step 00 wrote it
	Log    []string // every line step 00 printed
}

// preflightScript is engine step 00, the read-only check.
const preflightScript = "00-Preflight.ps1"

// CheckStage is page 3, «Prüfen» (flow.md page 3): engine step 00, read-only, with the Smart App Control reading
// and the remote access already on. It writes only its record, preflight-<time>.json, beside the state record; the
// window lists one row per line of the step, with a tick or a note.
//
// Outcomes: all clear or notes (done, «Weiter»); an obstacle she can fix (a FEHLT line: disk space, the network,
// winget; failed, «Nochmals versuchen»); a stop (a script policy or Smart App Control blocks us, or Windows did not
// let the step run at all): it names what blocks and installs nothing.
type CheckStage struct {
	Steps  Steps
	Bundle func() *downloads.Bundle          // her profile, in memory since page 2 (SignIn.Bundle)
	Dir    func() (string, error)            // where her client file goes; nil: %LOCALAPPDATA%\JulesSolutions\installer\profile
	Report ReportSender                      // nil: the button is not offered
	Read   func(path string) ([]byte, error) // reads the record for the report; nil: os.ReadFile
	Log    Logf

	mu   sync.Mutex
	last Report
	rec  string // the record's path, from the step's own line
}

// The check's notes (drafts for his read at t52).
const (
	notePruefenHindernis   = i18n.Key("pruefen.hindernis")     // a FEHLT line she can fix, then «Nochmals versuchen»
	notePruefenStopp       = i18n.Key("pruefen.stopp")         // a policy or Smart App Control blocks: nothing is installed
	notePruefenStart       = i18n.Key("pruefen.stopp_start")   // Windows did not let the check run at all
	notePruefenAbbruch     = i18n.Key("pruefen.stopp_abbruch") // the check began, then ended without naming why
	notePruefenKeinBericht = i18n.Key("pruefen.kein_bericht")  // the check ran but its record is not there
)

// Enter runs page 3.
func (c *CheckStage) Enter(ctx context.Context, u LineUpdater) error {
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PagePruefen) // «Nochmals versuchen» starts a fresh list
		delete(st.Notes, gui.PagePruefen)
		st.Remote = nil
		st.NoReport = c.Report == nil
	})
	u.Phase(gui.PhaseRunning)
	var b *downloads.Bundle
	if c.Bundle != nil {
		b = c.Bundle()
	}
	dir, err := profileDir(c.Dir)
	if err != nil {
		return err
	}
	client, err := clientFile(dir, b)
	if err != nil {
		return err
	}
	var evs []gui.EngineEvent
	var lines []string
	exit, stderr, err := c.Steps.Run(ctx, preflightScript, []string{"-Client", client}, func(raw string) {
		lines = append(lines, raw)
		u.Line(raw)
		if ev, ok, perr := gui.ParseLine(raw); ok && perr == nil {
			evs = append(evs, ev)
		}
	})
	if err != nil {
		return err
	}
	rec, recErr := ourRecord(recordPath(evs))
	c.mu.Lock()
	c.last, c.rec = Report{Log: lines}, rec
	c.mu.Unlock()

	phase, note := checkOutcome(evs, exit)
	if phase == gui.PhaseDone && recErr != nil {
		// flow.md page 3, done when the record is written: without it the page is not done, and never says
		// «Alles bereit». «Nochmals versuchen» runs the check again.
		c.Log.printf("pruefen: step 00 ended without its record: %v", recErr)
		phase, note = gui.PhaseFailed, notePruefenKeinBericht
	}
	if stderr != "" && phase != gui.PhaseDone {
		c.Log.printf("pruefen: step 00 ended with %d; stderr: %s", exit, stderr)
	}
	remote := remoteAccess(evs)
	u.Update(func(st *gui.State) {
		st.Remote = remote
		if note != "" {
			st.Notes[gui.PagePruefen] = gui.T(note)
		}
	})
	u.Phase(phase)
	return nil
}

// checkOutcome reads the step's lines and exit code as the page's outcome (flow.md page 3):
//   - a FEHLT row she cannot fix here (a script policy, Smart App Control) stops the page;
//   - any other FEHLT row fails it, and «Nochmals versuchen» checks again once she fixed it;
//   - a step that ended with an error and named no FEHLT row stops the page: nothing of it reached us (Windows did
//     not let it run), or it began and was ended (Constrained Language Mode or AppLocker end it at the first blocked
//     call). No row above names something she could fix.
func checkOutcome(evs []gui.EngineEvent, exit int) (gui.Phase, i18n.Key) {
	missed := false
	for _, ev := range evs {
		if ev.Kind != gui.KindMiss {
			continue
		}
		if blocksForGood(ev) {
			return gui.PhaseStopped, notePruefenStopp
		}
		missed = true
	}
	switch {
	case missed:
		return gui.PhaseFailed, notePruefenHindernis
	case exit != 0 && len(evs) == 0:
		return gui.PhaseStopped, notePruefenStart
	case exit != 0:
		return gui.PhaseStopped, notePruefenAbbruch
	}
	return gui.PhaseDone, ""
}

// ourRecord takes the record step 00 named only inside %LOCALAPPDATA%\JulesSolutions, where step 00 writes it, and
// only when it is there: the page is done with it, and the report reads nothing else.
func ourRecord(p string) (string, error) {
	if p == "" {
		return "", errors.New("step 00 named no record")
	}
	base, err := InstallerDir()
	if err != nil {
		return "", err
	}
	ours := filepath.Dir(base)
	clean := filepath.Clean(p)
	rel, err := filepath.Rel(ours, clean)
	if err != nil || !filepath.IsAbs(clean) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("the record %s is not inside %s", p, ours)
	}
	fi, err := os.Stat(clean)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("the record %s is not a file", p)
	}
	return clean, nil
}

// blocksForGood is a FEHLT line she cannot fix here: a script policy (the skripte rows, lib/Signing.ps1) or Smart
// App Control switched on (the sac row).
func blocksForGood(ev gui.EngineEvent) bool {
	return ev.ID == "sac" || ev.ID == "skripte" || strings.HasPrefix(ev.ID, "skripte-")
}

// remoteAccess names the other remote access step 00 found (lib/Preflight.ps1): each program by its name, Remote
// Desktop, and firewall rules for port 22. Page 4 names them beside the support consent.
func remoteAccess(evs []gui.EngineEvent) []gui.Text {
	var out []gui.Text
	for _, ev := range evs {
		if ev.Kind != gui.KindNote || !strings.HasPrefix(ev.ID, "fernzugriff-") {
			continue
		}
		switch {
		case ev.ID == "fernzugriff-rdp":
			out = append(out, gui.T("einverstanden.fernwartung.zugang_rdp"))
		case ev.ID == "fernzugriff-port22":
			out = append(out, gui.T("einverstanden.fernwartung.zugang_port22"))
		case ev.TextKey == "engine.00.fernzugriff_programm" && ev.Args["name"] != "":
			out = append(out, gui.Text{Key: "einverstanden.fernwartung.zugang_programm", Vars: map[string]string{"name": ev.Args["name"]}})
		}
	}
	return out
}

// recordPath is the record step 00 wrote, from its own line (row bestandesaufnahme, args.path): a change line, because
// the file is written; under -WhatIf the row is a plan and names no file that exists.
func recordPath(evs []gui.EngineEvent) string {
	for _, ev := range evs {
		if ev.ID == "bestandesaufnahme" && ev.Kind == gui.KindChange {
			return ev.Args["path"]
		}
	}
	return ""
}

// ErrNoRecord: «Bericht an Jules senden» before the check wrote its record.
var ErrNoRecord = errors.New("stages: the check has written no record yet")

// Act handles page 3's own action, «Bericht an Jules senden». handled is false for anything else.
func (c *CheckStage) Act(ctx context.Context, action string) (handled bool, err error) {
	if action != gui.ActBericht {
		return false, nil
	}
	if c.Report == nil {
		return true, nil // not offered: no sender is wired
	}
	c.mu.Lock()
	r, rec := c.last, c.rec
	c.mu.Unlock()
	if rec == "" {
		return true, ErrNoRecord
	}
	read := c.Read
	if read == nil {
		read = os.ReadFile
	}
	data, err := read(rec)
	if err != nil {
		return true, err
	}
	r.Record = data
	if err := c.Report.Send(ctx, r); err != nil {
		return true, err
	}
	c.Log.printf("pruefen: the report went to her account")
	return true, nil
}
