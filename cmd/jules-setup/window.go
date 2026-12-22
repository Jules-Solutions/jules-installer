package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/motw"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/signin"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// apiURL is jules-api, where her profile comes from (contracts section 3).
const apiURL = "https://api.jules.solutions"

// opBin is the 1Password CLI, looked up in the PATH as it is when page 5a
// calls it: 5a installs it while the program runs.
const opBin = "op"

// windowFlag opens the window instead of the terminal installer.
var windowFlag = flag.Bool("window", false, "Open the guided installer's window (Windows build with -tags "+gui.WindowBuildTags+")")

// windowMain is --window: it opens the guided installer's window, blocks
// until it closes and returns the exit code. It is opt-in until t27 makes it
// the default and retires the terminal installer: pages 3 and 4 come with
// t21's engine, 5b onward with t26, and until then those pages say so
// instead of passing. Without a window (noWindow) she gets one box in German
// and the run ends.
func windowMain(logw io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(logw, "window: %v\n", err)
		return 1
	}
	cfg, err := windowConfig(exe, logw)
	if err != nil {
		fmt.Fprintf(logw, "window: %v\n", err)
		return 1
	}
	err = runGUI(cfg)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, gui.ErrNoWindow):
		return noWindow(cfg, err, logw)
	default:
		fmt.Fprintf(logw, "window: %v\n", err)
		return 1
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
	si := &stages.SignIn{
		Auth:      stages.AuthClient{C: &signin.Client{AuthURL: authURL, UserAgent: ua}},
		Profiles:  &downloads.Client{APIURL: apiURL, UserAgent: ua},
		Open:      proc.OpenURL,
		Clipboard: clip,
		Log:       logf,
	}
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
	consent := &stages.ConsentStage{Steps: before, Bundle: si.Bundle, Catalog: cat.Version(),
		Installer: version.Version + "+" + version.Commit, Log: logf}
	return gui.RunConfig{
		Catalog:   cat,
		State:     gui.NewState(addr, hint.Name),
		Driver:    &stages.Driver{SignIn: si, Check: check, Consent: consent, Key: key, Next: stages.Unbuilt{}},
		Log:       logw,
		Clipboard: clip,
	}, nil
}
