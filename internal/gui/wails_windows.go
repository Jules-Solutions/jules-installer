//go:build windows && production

package gui

import (
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// wailsRun is wails.Run. The tests replace it, so that no window opens.
var wailsRun = wails.Run

// runWails is the only way this program starts Wails
// (TestOnlyRunWailsStartsWails). Before Wails' own preflight can show a box
// or install anything, it checks WebView2 as Wails does, and returns
// ErrNoWebView2 where Wails would have asked: nothing is shown and nothing is
// installed before her consent, and the caller shows her a German box. Then
// it gives Wails its texts from the catalog in her form of address (text). The build
// tag wv2runtime.error (wv2strategy_guard.go) is the second wall: should
// Wails' check ever disagree with ours, Wails shows its error box in her
// German and stops, it never downloads.
func runWails(text i18n.View, o *options.App) error {
	path := ""
	if o.Windows != nil {
		path = o.Windows.WebviewBrowserPath
	}
	if err := checkWebView2(path); err != nil {
		return err
	}
	msgs, err := wailsMessages(text)
	if err != nil {
		return err
	}
	if o.Windows == nil {
		o.Windows = &windows.Options{}
	}
	o.Windows.Messages = msgs
	return wailsRun(o)
}
