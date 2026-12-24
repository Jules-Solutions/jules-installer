package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
)

// runGUI is gui.Run and showBox shows a native message box (messageBox);
// the tests replace both.
var (
	runGUI  = gui.Run
	showBox = messageBox
)

// noWindow is what she gets when the window cannot open (gui.ErrNoWindow: a
// build without it, or WebView2 missing or too old) or ends with any other
// error, which goes to the log as well. The terminal installer
// is English (#7 review, finding 9), so the run does not fall back to it: one
// box in German, in her form of address, says that nothing was installed or
// changed (or, after an earlier run of hers, that what it set up stays) and to
// call Jules, and the run ends with code 1. Nothing else runs.
// The same text goes to logw, for a start from a terminal.
func noWindow(cfg gui.RunConfig, cause error, logw io.Writer) int {
	var addr i18n.Address
	if cfg.State != nil {
		addr = cfg.State.Address
	}
	title, text, err := noWindowTexts(cfg.Catalog, addr, cause, changedBefore())
	if err != nil {
		fmt.Fprintf(logw, "window: %v (%v)\n", cause, err)
		return 1
	}
	if !errors.Is(cause, gui.ErrNoWindow) {
		fmt.Fprintf(logw, "window: %v\n", cause)
	}
	fmt.Fprintln(logw, text)
	_ = showBox(title, text) // its text is on logw already
	return 1
}

// changedBefore: an earlier run got past her consent, so the program may have
// installed or changed something on her PC (setupstate). A record that does not
// read cannot rule it out.
func changedBefore() bool {
	path, err := setupstate.Path()
	if err != nil {
		return false // without the folder no run can have come that far
	}
	rec, err := setupstate.Read(path)
	if err != nil || rec.Consent != nil || rec.Undo != nil {
		return true
	}
	for _, p := range stages.AfterConsent {
		if rec.Stages[string(p)] != "" {
			return true
		}
	}
	return false
}

// noWindowTexts are the box's title and text: WebView2's own when it is the
// cause, the general ones otherwise; changed picks the ones that do not say
// that nothing was changed. An address that is not du is Sie (flow.md page 1:
// no mark, Sie).
func noWindowTexts(cat *i18n.Catalog, addr i18n.Address, cause error, changed bool) (title, text string, err error) {
	if cat == nil {
		return "", "", errors.New("no catalog")
	}
	if addr != i18n.Du {
		addr = i18n.Sie
	}
	titleKey, textKey, changedKey := i18n.Key("fenster.titel"), i18n.Key("fenster.kein_fenster"), i18n.Key("fenster.kein_fenster_nach_beginn")
	if errors.Is(cause, gui.ErrNoWebView2) {
		titleKey, textKey, changedKey = "fenster.webview2.fehlt_titel", "fenster.webview2.fehlt", "fenster.kein_webview2_nach_beginn"
	}
	if changed {
		textKey = changedKey
	}
	v := cat.For(addr)
	if title, err = v.T(titleKey, nil); err != nil {
		return "", "", err
	}
	if text, err = v.T(textKey, nil); err != nil {
		return "", "", err
	}
	return title, text, nil
}
