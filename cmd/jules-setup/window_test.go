package main

import (
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
)

func exeFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "Jules-Solutions-Installer.exe")
	if err := os.WriteFile(p, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// The window gets page 2's sign-in, page 5a's key store fed from it, the
// clipboard the paste clears, and the honest Next for pages not built yet.
// Without a mark on the download it starts in Sie with no name.
func TestWindowConfigWiring(t *testing.T) {
	cfg, err := windowConfig(exeFile(t), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.State.Address != i18n.Sie || cfg.State.Name != "" {
		t.Errorf("no mark: address %q, name %q; want sie and no name", cfg.State.Address, cfg.State.Name)
	}
	d, ok := cfg.Driver.(*stages.Driver)
	if !ok || d.SignIn == nil || d.Key == nil {
		t.Fatalf("driver %T: want *stages.Driver with the sign-in and the key stage", cfg.Driver)
	}
	if _, ok := d.Next.(stages.Unbuilt); !ok {
		t.Errorf("Next %T, want stages.Unbuilt", d.Next)
	}
	if hc, ok := d.SignIn.Clipboard.(herClipboard); cfg.Clipboard == nil || !ok || hc.Clipboard != cfg.Clipboard || hc.empty == nil {
		t.Error("the sign-in does not clear the window's clipboard, emptied natively")
	}
	if p, ok := d.SignIn.Profiles.(*downloads.Client); !ok || p.APIURL != apiURL {
		t.Errorf("profiles %#v, want jules-api at %s", d.SignIn.Profiles, apiURL)
	}
	op, ok := d.Key.Store.(*keystore.OnePassword)
	if !ok || op.Bin != opBin {
		t.Fatalf("store %T, want 1Password's op", d.Key.Store)
	}
	if _, ok := op.Run.(proc.Fresh); !ok {
		t.Errorf("op runs through %T, want proc.Fresh (5a installs op while the program runs)", op.Run)
	}
	if d.Key.Key == nil || d.Key.Forget == nil {
		t.Error("the key stage does not get the key from the sign-in")
	}
}

// Her browser's page after the sign-in (#12 review, finding 12) is the
// catalog's text in her form of address, through the real callback handler:
// signed in or not, never an empty page.
func TestWindowConfigCallbackPage(t *testing.T) {
	cfg, err := windowConfig(exeFile(t), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Driver.(*stages.Driver)
	ac, ok := d.SignIn.Auth.(stages.AuthClient)
	if !ok || ac.C == nil || ac.C.Page == nil {
		t.Fatalf("auth %T: want stages.AuthClient whose client has a callback page", d.SignIn.Auth)
	}
	view := cfg.Catalog.For(cfg.State.Address)
	wantOK, err1 := view.T(callbackOK, nil)
	wantFailed, err2 := view.T(callbackFailed, nil)
	if err1 != nil || err2 != nil || wantOK == "" || wantOK == wantFailed {
		t.Fatalf("catalog texts %q, %q (%v, %v)", wantOK, wantFailed, err1, err2)
	}
	if got := ac.C.Page(true); got != wantOK {
		t.Errorf("signed in: page %q, want %q", got, wantOK)
	}
	if got := ac.C.Page(false); got != wantFailed {
		t.Errorf("failed: page %q, want %q", got, wantFailed)
	}
	// Through the loopback listener her browser reaches: a request without the
	// right state is answered with the failed text.
	f, err := ac.C.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u, err := url.Parse(f.Redirect)
	if err != nil {
		t.Fatal(err)
	}
	u.RawQuery = url.Values{"state": {"not-hers"}}.Encode()
	resp, err := http.Get(u.String())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), html.EscapeString(wantFailed)) {
		t.Errorf("callback answered %d %q; want 400 with %q", resp.StatusCode, body, wantFailed)
	}
}

// callbackPage gives her form of address as it is when her browser comes
// back: du and Sie each get their own text.
func TestCallbackPageFollowsHerAddress(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	addr := i18n.Du
	page := callbackPage(cat, func() i18n.Address { return addr }, func(string, ...any) {})
	du := page(true)
	addr = i18n.Sie
	sie := page(true)
	wantDu, _ := cat.For(i18n.Du).T(callbackOK, nil)
	wantSie, _ := cat.For(i18n.Sie).T(callbackOK, nil)
	if du != wantDu || sie != wantSie || du == sie {
		t.Errorf("du %q, sie %q; want %q and %q", du, sie, wantDu, wantSie)
	}
}

// Pages 3 and 4 run the engine's steps from her copy, with their temporary
// files inside %LOCALAPPDATA%\JulesSolutions (REQ-GI-003); page 4 records the
// catalog she read; no report sender is wired, because jules-api has no
// route for the report yet.
func TestWindowConfigPages3And4(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	cfg, err := windowConfig(exeFile(t), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Driver.(*stages.Driver)
	if d.Check == nil || d.Consent == nil {
		t.Fatalf("check %v, consent %v; want both pages wired", d.Check, d.Consent)
	}
	e, ok := d.Check.Steps.(*stages.Engine)
	if !ok || d.Consent.Steps != d.Check.Steps {
		t.Fatalf("steps %T and %T; want one *stages.Engine for both pages", d.Check.Steps, d.Consent.Steps)
	}
	dir, err := stages.InstallerDir()
	if err != nil {
		t.Fatal(err)
	}
	if e.Temp != filepath.Join(dir, "temp") {
		t.Errorf("the steps' TEMP is %q; want %s", e.Temp, filepath.Join(dir, "temp"))
	}
	if d.Check.Bundle == nil || d.Consent.Bundle == nil || d.Check.Report != nil {
		t.Error("pages 3 and 4 do not read her profile from the sign-in, or a report sender is wired")
	}
	if d.Consent.Catalog == "" || d.Consent.Catalog != cfg.Catalog.Version() || d.Consent.Installer == "" {
		t.Errorf("consent records catalog %q, installer %q; want the window's catalog %q", d.Consent.Catalog, d.Consent.Installer, cfg.Catalog.Version())
	}
}

// Her name and form of address come from the download's mark (flow.md
// page 1). Windows only: the mark is an NTFS stream.
func TestWindowConfigReadsTheMark(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Mark of the Web is an NTFS alternate data stream")
	}
	exe := exeFile(t)
	zone := "[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://auth.jules.solutions/installer/download?c=beispiel&a=du&n=Anna\r\n"
	if err := os.WriteFile(exe+":Zone.Identifier", []byte(zone), 0o644); err != nil {
		t.Skipf("no alternate data streams here: %v", err)
	}
	cfg, err := windowConfig(exe, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.State.Address != i18n.Du || cfg.State.Name != "Anna" {
		t.Errorf("address %q, name %q; want du and Anna from the mark", cfg.State.Address, cfg.State.Name)
	}
}

// The paste's clipboard is emptied without an empty text put in its place,
// so the program adds no entry to the clipboard history (#12 review, finding
// 15); only where that fails does the window write an empty text. Any other
// text goes through the window.
func TestHerClipboard(t *testing.T) {
	var wrote []string
	clip := &gui.Clipboard{}
	clip.Bind(func() (string, error) { return "dck_x", nil }, func(s string) error { wrote = append(wrote, s); return nil })
	var emptied int
	ok := herClipboard{Clipboard: clip, empty: func() error { emptied++; return nil }, log: func(string, ...any) {}}
	if err := ok.SetText(""); err != nil || emptied != 1 || len(wrote) != 0 {
		t.Errorf("emptied %d, window wrote %q (err %v); want emptied once, nothing written", emptied, wrote, err)
	}
	failing := herClipboard{Clipboard: clip, empty: func() error { return errors.New("busy") }, log: func(string, ...any) {}}
	if err := failing.SetText(""); err != nil || len(wrote) != 1 || wrote[0] != "" {
		t.Errorf("a failed empty: window wrote %q (err %v); want an empty text", wrote, err)
	}
	if err := ok.SetText("other"); err != nil || len(wrote) != 2 || wrote[1] != "other" || emptied != 1 {
		t.Errorf("a text: window wrote %q, emptied %d", wrote, emptied)
	}
}
