package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// runGUI is gui.Run and showBox shows a native message box (messageBox);
// the tests replace both.
var (
	runGUI  = gui.Run
	showBox = messageBox
)

// noWindow is what she gets when the window cannot open (gui.ErrNoWindow: a
// build without it, or WebView2 missing or too old). The terminal installer
// is English (#7 review, finding 9), so the run does not fall back to it: one
// box in German, in her form of address, says that nothing was installed or
// changed and to call Jules, and the run ends with code 1. Nothing else runs.
// The same text goes to logw, for a start from a terminal.
func noWindow(cfg gui.RunConfig, cause error, logw io.Writer) int {
	var addr i18n.Address
	if cfg.State != nil {
		addr = cfg.State.Address
	}
	title, text, err := noWindowTexts(cfg.Catalog, addr, cause)
	if err != nil {
		fmt.Fprintf(logw, "window: %v (%v)\n", cause, err)
		return 1
	}
	fmt.Fprintln(logw, text)
	_ = showBox(title, text) // its text is on logw already
	return 1
}

// noWindowTexts are the box's title and text: WebView2's own when it is the
// cause, the general ones otherwise. An address that is not du is Sie
// (flow.md page 1: no mark, Sie).
func noWindowTexts(cat *i18n.Catalog, addr i18n.Address, cause error) (title, text string, err error) {
	if cat == nil {
		return "", "", errors.New("no catalog")
	}
	if addr != i18n.Du {
		addr = i18n.Sie
	}
	titleKey, textKey := i18n.Key("fenster.titel"), i18n.Key("fenster.kein_fenster")
	if errors.Is(cause, gui.ErrNoWebView2) {
		titleKey, textKey = "fenster.webview2.fehlt_titel", "fenster.webview2.fehlt"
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
