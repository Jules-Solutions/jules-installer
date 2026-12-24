package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/motw"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/signin"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
	"github.com/Jules-Solutions/jules-installer/internal/winclip"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// apiURL is jules-api, where her profile comes from (contracts section 3).
const apiURL = "https://api.jules.solutions"

// opBin is the 1Password CLI, looked up in the PATH as it is when page 5a
// calls it: 5a installs it while the program runs.
const opBin = "op"

// windowFlag asks for the window on any OS; on Windows it is the default (useWindow).
var windowFlag = flag.Bool("window", false, "Open the guided installer's window (Windows build with -tags "+gui.WindowBuildTags+")")

// executable is os.Executable; the tests replace it.
var executable = os.Executable

// windowMain opens the guided installer's window, blocks until it closes and
// returns the exit code: the program's default on Windows (useWindow). Its log
// goes to stderr and to %LOCALAPPDATA%\JulesSolutions\installer\log-<time>.txt.
// Page 1 offers to go on with an earlier run of hers (earlierRun); resume goes
// on at once. Without a window, whatever the reason, she gets one box in German
// and the run ends (noWindow): she double-clicked, and the log alone would tell
// her nothing.
func windowMain(stderr io.Writer, resume bool) int {
	logw := openRunLog(stderr, time.Now())
	defer logw.close()
	var cfg gui.RunConfig
	exe, err := executable()
	if err == nil {
		cfg, err = windowConfig(exe, logw)
	}
	if err != nil {
		cfg.Catalog, _ = i18n.Default()
		return noWindow(cfg, err, logw)
	}
	cfg.Resume = resume
	if err = runGUI(cfg); err != nil {
		return noWindow(cfg, err, logw)
	}
	return 0
}

// herClipboard is her clipboard as page 2 uses it: read through the window,
// and emptied without anything put in its place (winclip), so the program
// adds no entry to Windows' clipboard history. Where that fails, it writes
// an empty text through the window instead.
type herClipboard struct {
	*gui.Clipboard
	empty func() error
	log   func(string, ...any)
}

// SetText implements stages.Clipboard.
func (c herClipboard) SetText(s string) error {
	if s == "" {
		err := c.empty()
		if err == nil {
			return nil
		}
		c.log("clipboard: not emptied without a trace (%v); an empty text instead", err)
	}
	return c.Clipboard.SetText(s)
}

// The texts of her browser's page after the sign-in (signin.Client.Page).
const (
	callbackOK     = i18n.Key("anmelden.browser_fertig")
	callbackFailed = i18n.Key("anmelden.browser_fehler")
)

// callbackPage gives the text her browser shows when the sign-in sends her
// back: that she is signed in and can close it, or that it did not work and
// the program says what comes next. A text the catalog cannot give is
// logged, and the page stays empty rather than showing a key name.
func callbackPage(cat *i18n.Catalog, addr func() i18n.Address, logf func(string, ...any)) func(ok bool) string {
	return func(ok bool) string {
		k := callbackFailed
		if ok {
			k = callbackOK
		}
		text, err := cat.For(addr()).T(k, nil)
		if err != nil {
			logf("signin: callback page: %v", err)
			return ""
		}
		return text
	}
}

// windowConfig assembles the window: her name and form of address from the
// download's mark (flow.md page 1), page 2's sign-in with the key paste
// fallback, page 3's check, page 4's -WhatIf pass and her consent, and page
// 5a's key store.
func windowConfig(exe string, logw io.Writer) (gui.RunConfig, error) {
	cat, err := i18n.Default()
	if err != nil {
		return gui.RunConfig{}, err
	}
	logf := func(format string, args ...any) { fmt.Fprintf(logw, format+"\n", args...) }
	hint, err := motw.Read(exe)
	if err != nil {
		logf("motw: %v (the page uses Sie and no name)", err)
	}
	addr := hint.Address
	if addr == "" {
		addr = i18n.Sie // flow.md page 1: no mark, Sie and no name
	}
	ua := "jules-installer/" + version.Version
	clip := &gui.Clipboard{}
	auth := &signin.Client{AuthURL: authURL, UserAgent: ua}
	si := &stages.SignIn{
		Auth:      stages.AuthClient{C: auth},
		Profiles:  &downloads.Client{APIURL: apiURL, UserAgent: ua},
		Open:      proc.OpenURL,
		Clipboard: herClipboard{Clipboard: clip, empty: winclip.Empty, log: logf},
		Log:       logf,
	}
	// Her browser's page after the sign-in sends her back, in her form of
	// address: her profile's once page 2 has it, the download's mark before.
	auth.Page = callbackPage(cat, func() i18n.Address {
		if b := si.Bundle(); b != nil && b.Profile != nil && b.Profile.Address != "" {
			return b.Profile.Address
		}
		return addr
	}, logf)
	key := &stages.KeyStage{
		Store:  &keystore.OnePassword{Bin: opBin, Run: proc.Fresh{}, Log: logf},
		Key:    si.Key,
		Forget: si.ForgetKey,
		Log:    logf,
	}
	// Pages 3 and 4 run before her consent: the engine's steps keep their temporary files inside
	// %LOCALAPPDATA%\JulesSolutions as well (REQ-GI-003).
	before := &stages.Engine{Version: version.Version, Log: logf}
	if idir, err := stages.InstallerDir(); err == nil {
		before.Temp = filepath.Join(idir, "temp")
	}
	check := &stages.CheckStage{Steps: before, Bundle: si.Bundle, Log: logf} // no report sender: jules-api has no route yet
	installer := version.Version + "+" + version.Commit
	consent := &stages.ConsentStage{Steps: before, Bundle: si.Bundle, Catalog: cat.Version(), Installer: installer, Log: logf}
	drv := &stages.Driver{SignIn: si, Check: check, Consent: consent, Key: key, Next: stages.Unbuilt{}}
	afterConsent(drv, exe, logw, logf) // pages 5 to 10 (after.go)
	st := gui.NewState(addr, hint.Name)
	if st.Earlier = earlierRun(installer, cat.Version(), logf); st.Earlier != nil {
		st.Address, st.Name = st.Earlier.Profile.Address, st.Earlier.Profile.Name // page 1 knows her
	}
	return gui.RunConfig{
		Catalog:   cat,
		State:     st,
		Driver:    drv,
		Log:       logw,
		Clipboard: clip,
	}, nil
}
