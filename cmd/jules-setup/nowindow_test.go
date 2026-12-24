package main

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

type shownBox struct{ title, text string }

// stubWindow makes gui.Run answer err and records the boxes shown.
func stubWindow(t *testing.T, err error) (runs *int, boxes *[]shownBox) {
	t.Helper()
	runs, boxes = new(int), new([]shownBox)
	oldRun, oldBox := runGUI, showBox
	runGUI = func(gui.RunConfig) error {
		*runs++
		return err
	}
	showBox = func(title, text string) error {
		*boxes = append(*boxes, shownBox{title, text})
		return nil
	}
	t.Cleanup(func() { runGUI, showBox = oldRun, oldBox })
	return runs, boxes
}

func catalogText(t *testing.T, a i18n.Address, k i18n.Key) string {
	t.Helper()
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	s, err := cat.For(a).T(k, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestNoWindowShowsGermanBox (t23): when the window cannot open, --window
// shows one box with the catalog's text in her form of address (the test
// binary carries no mark, so Sie), writes that text and nothing else to the
// log, and ends with 1: no English line, no terminal installer.
func TestNoWindowShowsGermanBox(t *testing.T) {
	for _, c := range []struct {
		name        string
		err         error
		title, text i18n.Key
	}{
		{"WebView2 missing", fmt.Errorf("%w (none is installed)", gui.ErrNoWebView2), "fenster.webview2.fehlt_titel", "fenster.webview2.fehlt"},
		{"a build without the window", gui.ErrNoWindow, "fenster.titel", "fenster.kein_fenster"},
	} {
		t.Run(c.name, func(t *testing.T) {
			runs, boxes := stubWindow(t, c.err)
			var log bytes.Buffer
			code := windowMain(&log, false)
			want := shownBox{catalogText(t, i18n.Sie, c.title), catalogText(t, i18n.Sie, c.text)}
			if code != 1 {
				t.Errorf("exit code %d, want 1", code)
			}
			if *runs != 1 {
				t.Errorf("the window was tried %d times, want once", *runs)
			}
			if len(*boxes) != 1 || (*boxes)[0] != want {
				t.Errorf("boxes %q, want one: %q", *boxes, want)
			}
			if log.String() != want.text+"\n" {
				t.Errorf("the log got %q, want her text alone", log.String())
			}
		})
	}
}

// Her form of address reaches the box, and the box is the native one (#15 review r2, finding 5: a box that always
// said Sie, and a box that never opened, passed every test).
func TestNoWindowBoxInHerAddress(t *testing.T) {
	if reflect.ValueOf(showBox).Pointer() != reflect.ValueOf(messageBox).Pointer() {
		t.Error("showBox is not the native message box")
	}
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range i18n.Addresses {
		_, boxes := stubWindow(t, nil)
		var log bytes.Buffer
		code := noWindow(gui.RunConfig{Catalog: cat, State: &gui.State{Address: a}}, gui.ErrNoWebView2, &log)
		want := shownBox{catalogText(t, a, "fenster.webview2.fehlt_titel"), catalogText(t, a, "fenster.webview2.fehlt")}
		if code != 1 || len(*boxes) != 1 || (*boxes)[0] != want {
			t.Errorf("%s: code %d, boxes %q, want one: %q", a, code, *boxes, want)
		}
	}
}

// The box speaks du only to du; any other address, an empty one included,
// gets Sie (flow.md page 1).
func TestNoWindowTextsAddress(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		addr i18n.Address
		want i18n.Address
	}{
		{i18n.Du, i18n.Du}, {i18n.Sie, i18n.Sie}, {"", i18n.Sie}, {"ihr", i18n.Sie},
	} {
		_, text, err := noWindowTexts(cat, c.addr, gui.ErrNoWindow)
		if err != nil {
			t.Fatal(err)
		}
		if want := catalogText(t, c.want, "fenster.kein_fenster"); text != want {
			t.Errorf("address %q: %q, want the %s text %q", c.addr, text, c.want, want)
		}
	}
	if _, _, err := noWindowTexts(nil, i18n.Sie, gui.ErrNoWindow); err == nil {
		t.Error("no catalog: no error")
	}
}

// Any other end of the window keeps its exit: 0 when it closed, 1 with the
// error in the log otherwise, and no box.
func TestWindowOtherEnds(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
		log  string
	}{
		{nil, 0, ""},
		{errors.New("wails: boom"), 1, "window: wails: boom\n"},
	} {
		_, boxes := stubWindow(t, c.err)
		var log bytes.Buffer
		if code := windowMain(&log, false); code != c.code || log.String() != c.log || len(*boxes) != 0 {
			t.Errorf("gui.Run = %v: code %d, log %q, %d boxes; want %d, %q, none", c.err, code, log.String(), len(*boxes), c.code, c.log)
		}
	}
}
