package main

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/runlog"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
	"github.com/Jules-Solutions/jules-installer/internal/support"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// useWindow: the window is the program's default on Windows (t26, decided from the #12 review's F13); --headless
// keeps the terminal installer, and so do the terminal's own flags (--yes, --tier), which the window has no use
// for. --window asks for the window on any OS (a build without it says so).
func useWindow(goos string, window, headless, yes bool, tier string) bool {
	switch {
	case window:
		return true
	case headless || yes || tier != "":
		return false
	}
	return goos == "windows"
}

// pather is a log that knows its file.
type pather interface{ Path() string }

// runLog is the window's log: stderr and the log file under %LOCALAPPDATA%\JulesSolutions\installer, both masked
// line by line (runlog.Mask). Without a log file it is stderr alone, and the reason goes there.
type runLog struct {
	io.Writer
	path  string
	close func() error
}

func (l *runLog) Path() string { return l.path }

func openRunLog(stderr io.Writer, now time.Time) *runLog {
	out := runlog.NewWriter(stderr)
	dir, err := runlog.Dir()
	if err == nil {
		var f *runlog.File
		if f, err = runlog.Open(dir, now); err == nil {
			return &runLog{Writer: io.MultiWriter(out, f), path: f.Path(), close: func() error {
				_ = out.Flush()
				return f.Close()
			}}
		}
	}
	fmt.Fprintf(out, "log: no log file: %v\n", err)
	return &runLog{Writer: out, close: out.Flush}
}

// afterConsent wires the stages after her consent into d: pages 5 to 10 at her scope, each marked in the state
// record between stages, and page 4's -WhatIf pass of steps 45, 50 and the profile's steps. One elevated runner
// (internal/elevate, t25) serves the machine part: page 5's one admin prompt (5c, with the support setup of t32 when
// she chose it), page 9's own run on a resumed run or «Nochmals versuchen», «Fernwartung entfernen», and the machine
// part of «Rückgängig machen» on page 10. Page 5 hands its support outcome to page 9.
func afterConsent(d *stages.Driver, exe string, logw io.Writer, logf stages.Logf) {
	setup := &stages.Setup{Log: logf}
	if d.SignIn != nil {
		setup.Memory = d.SignIn.Bundle
	}
	// After her consent the steps use her own TEMP; page 4's -WhatIf pass runs before it, from the same engine as
	// page 3, with its temporary files inside %LOCALAPPDATA%\JulesSolutions (REQ-GI-003).
	after := &stages.Engine{Version: version.Version, Log: logf}
	if d.Key != nil {
		if op, ok := d.Key.Store.(*keystore.OnePassword); ok {
			setup.FindKey = op.Find
			d.Key.Find = op.Find
		}
		d.Key.Stored, d.Key.Lost = setup.KeyStored, setup.KeyLost
	}
	if d.Consent != nil {
		if before, ok := d.Consent.Steps.(*stages.Engine); ok {
			d.Consent.After = before
		}
		d.Consent.Setup = setup
		d.Consent.Channel = apiURL + stages.JulesLocalPath
	}
	logPath := ""
	if p, ok := logw.(pather); ok {
		logPath = p.Path()
	}
	d.Setup = setup
	machine := &stages.Relaunch{Log: logf}
	outcome := &stages.MachineOutcome{}
	d.Programmes = &stages.ProgrammeStage{Steps: after, Setup: setup, Key: d.Key, Machine: machine, Outcome: outcome, Log: logf}
	d.JulesLocal = &stages.JulesLocalStage{Steps: after, Setup: setup, APIURL: apiURL, Log: logf}
	d.Profil = &stages.ProfilStage{Steps: after, Setup: setup, GitHub: &stages.GH{Log: logf}, Git: stages.GitCLI{}, Log: logf}
	d.Claude = &stages.ClaudeStage{Setup: setup, Claude: stages.ClaudeCLI{Log: logf}, Log: logf}
	d.Support = &stages.SupportStage{Machine: machine, Outcome: outcome, Setup: setup, Log: logf}
	d.Fertig = &stages.FertigStage{Steps: after, Setup: setup, LogPath: logPath, Installer: exe, Machine: machine, Log: logf}
}

// earlierRun looks for a run of hers to go on with (contracts.md section 5): what a start can do with it, her support
// choice and her profile, from the state record and her bundle on disk. Without one the run starts at page 1; the reason
// goes to the log, except for the plainest, that there was no run before. installer and catalog are the running
// program's, as page 4 records them.
func earlierRun(installer, catalog string, logf stages.Logf) *gui.Earlier {
	e, at, err := readEarlier(installer, catalog, logf)
	if errors.Is(err, stages.ErrNothingToResume) {
		return nil
	}
	if err != nil {
		logf("resume: %v; the run starts at page 1", err)
		return nil
	}
	logf("resume: her consent of %s; to go on at %q, last page %v, an undo to finish %v", at, e.Page, e.Last, e.Undo)
	return e
}

// supportInstalled looks whether support access is on her PC; the tests replace it, so none looks at its own machine.
var supportInstalled = support.Installed

func readEarlier(installer, catalog string, logf stages.Logf) (*gui.Earlier, string, error) {
	path, err := setupstate.Path()
	if err != nil {
		return nil, "", err
	}
	rec, err := setupstate.Read(path)
	if err != nil {
		return nil, "", err
	}
	there, lookErr := supportInstalled()
	if lookErr != nil { // her choice stands in, as on the pages
		there = rec.Consent != nil && rec.Consent.Support != setupstate.SupportNone
	}
	// Here the record and the PC are read together, before anything is planned.
	(&stages.Setup{Log: logf}).RememberRemoval(&rec, there || lookErr != nil)
	w, err := stages.Resume(rec, installer, catalog, there)
	if err != nil {
		return nil, "", err
	}
	dir, err := stages.ProfileDir()
	if err != nil {
		return nil, "", err
	}
	disk, err := stages.LoadOnDisk(dir)
	if err != nil {
		return nil, "", fmt.Errorf("her profile bundle: %w", err)
	}
	e, at := &gui.Earlier{Page: w.Page, Last: w.Last, Undo: w.Undo != nil, Support: setupstate.SupportNone, SupportThere: there, Profile: disk.Profile}, "?"
	if rec.Consent != nil {
		e.Support, at = rec.Consent.Support, rec.Consent.At
	}
	return e, at, nil
}
