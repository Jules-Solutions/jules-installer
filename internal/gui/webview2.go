package gui

import (
	"errors"

	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// minWebView2 is the oldest WebView2 runtime Wails accepts: Wails v2.17.1's
// internal/wv2installer.MinimumRuntimeVersion, which no other package may
// import. TestMinimumIsWails reads it from the Wails in go.mod.
const minWebView2 = "94.0.992.31"

// ErrNoWebView2 is returned by Run when Microsoft WebView2 is missing, older
// than minWebView2, or its version cannot be read: the window cannot open.
// Run then has shown nothing and installed nothing. It is an ErrNoWindow, so
// the caller shows her a box, as it does for a build without the window.
var ErrNoWebView2 error = noWebView2{errors.New("gui: Microsoft WebView2 is missing or older than " + minWebView2 + ", so there is no window")}

type noWebView2 struct{ error }

// Is makes errors.Is(ErrNoWebView2, ErrNoWindow) true.
func (noWebView2) Is(target error) bool { return target == ErrNoWindow }

// wailsMessages are the texts Wails shows by itself, outside the page, in a
// Windows message box: before the first page when WebView2 is missing or too
// old, and when WebView2 crashes. Wails' own are English
// (windows.DefaultMessages), so every one comes from the catalog, in her form
// of address. One word stays English: Wails titles the box after a WebView2
// crash "Error" itself and takes no text for it (winc.Errorf). TestWailsMessagesFromCatalog walks the struct by reflection, so
// a field a new Wails adds cannot stay English unnoticed.
func wailsMessages(text i18n.View) (*windows.Messages, error) {
	if text.Catalog() == nil {
		return nil, errors.New("gui: Wails' texts need the catalog, the window got none")
	}
	m := &windows.Messages{}
	for _, f := range []struct {
		dst *string
		key i18n.Key
	}{
		{&m.InstallationRequired, "fenster.webview2.installieren_noetig"},
		{&m.UpdateRequired, "fenster.webview2.aktualisieren_noetig"},
		{&m.MissingRequirements, "fenster.webview2.fehlt_titel"},
		{&m.Webview2NotInstalled, "fenster.webview2.nicht_installiert"},
		{&m.Error, "fenster.webview2.fehler_titel"},
		{&m.FailedToInstall, "fenster.webview2.installation_misslungen"},
		{&m.DownloadPage, "fenster.webview2.downloadseite"},
		{&m.PressOKToInstall, "fenster.webview2.ok_installiert"},
		{&m.ContactAdmin, "fenster.webview2.fehlt"},
		{&m.InvalidFixedWebview2, "fenster.webview2.fester_pfad_ungueltig"},
		{&m.WebView2ProcessCrash, "fenster.webview2.abgestuerzt"},
	} {
		s, err := text.T(f.key, nil)
		if err != nil {
			return nil, err
		}
		*f.dst = s
	}
	return m, nil
}
