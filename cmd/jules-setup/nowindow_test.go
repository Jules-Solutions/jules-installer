package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
)

type shownBox struct{ title, text string }

// freshPC points the program at an empty %LOCALAPPDATA%: no earlier run, and
// the log goes there. It returns the state record's path.
func freshPC(t *testing.T) string {
	t.Helper()
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv(setupstate.EnvOverride, "")
	return filepath.Join(local, "JulesSolutions", "setup-state.json")
}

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

// TestNoWindowShowsGermanBox (t23): when the window cannot open, the program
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
			freshPC(t)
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
	freshPC(t)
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

// After an earlier run of hers that got past her consent, the box does not say
// that nothing was changed: it says that what is set up stays. That holds for
// a restart, for --resume, for a consent of another version, and for a record
// that does not read. Before her consent, and after a full undo, nothing was.
func TestNoWindowAfterHerConsent(t *testing.T) {
	type box struct{ title, text i18n.Key }
	fresh := map[bool]box{
		true:  {"fenster.webview2.fehlt_titel", "fenster.webview2.fehlt"},
		false: {"fenster.titel", "fenster.kein_fenster"},
	}
	begun := map[bool]box{
		true:  {"fenster.webview2.fehlt_titel", "fenster.kein_webview2_nach_beginn"},
		false: {"fenster.titel", "fenster.kein_fenster_nach_beginn"},
	}
	update := func(t *testing.T, path string, f func(r *setupstate.Record)) {
		t.Helper()
		if _, err := setupstate.Update(path, func(r *setupstate.Record) error { f(r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	consent := func(r *setupstate.Record) {
		r.Installer = "0.9.0+old"
		r.Consent = setupstate.NewConsent(time.Now(), "texts", setupstate.SupportNone, true)
		r.Stages[string(gui.PageEinverstanden)] = setupstate.StageDone
	}
	for _, c := range []struct {
		name string
		set  func(t *testing.T, path string)
		want map[bool]box
	}{
		{"no earlier run", func(*testing.T, string) {}, fresh},
		{"closed before her consent", func(t *testing.T, path string) {
			update(t, path, func(r *setupstate.Record) { r.Stages[string(gui.PageAnmelden)] = setupstate.StageDone })
		}, fresh},
		{"past her consent", func(t *testing.T, path string) { update(t, path, consent) }, begun},
		{"a stage began, the consent does not read", func(t *testing.T, path string) {
			update(t, path, func(r *setupstate.Record) { r.Stages[string(gui.PageProgramme)] = setupstate.StagePartial })
		}, begun},
		{"the record does not read", func(t *testing.T, path string) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, begun},
		{"undone", func(t *testing.T, path string) {
			update(t, path, consent)
			update(t, path, func(r *setupstate.Record) { r.Stages[string(gui.PageProgramme)] = setupstate.StageDone })
			if err := (&stages.Setup{State: func() (string, error) { return path, nil }}).Withdraw(); err != nil {
				t.Fatal(err)
			}
		}, fresh},
	} {
		for webview2, want := range c.want {
			t.Run(fmt.Sprintf("%s/webview2 %v", c.name, webview2), func(t *testing.T) {
				c.set(t, freshPC(t))
				cause := gui.ErrNoWindow
				if webview2 {
					cause = gui.ErrNoWebView2
				}
				_, boxes := stubWindow(t, cause)
				var log bytes.Buffer
				code := windowMain(&log, true)
				shown := shownBox{catalogText(t, i18n.Sie, want.title), catalogText(t, i18n.Sie, want.text)}
				if code != 1 || len(*boxes) != 1 || (*boxes)[0] != shown {
					t.Errorf("code %d, boxes %q, want one: %q", code, *boxes, shown)
				}
			})
		}
	}
}

// --resume reaches the window, and only --resume does.
func TestResumeReachesTheWindow(t *testing.T) {
	freshPC(t)
	for _, resume := range []bool{true, false} {
		stubWindow(t, nil)
		var got []bool
		runGUI = func(cfg gui.RunConfig) error { got = append(got, cfg.Resume); return nil }
		var log bytes.Buffer
		if code := windowMain(&log, resume); code != 0 || len(got) != 1 || got[0] != resume {
			t.Errorf("--resume %v: code %d, the window got %v (%s)", resume, code, got, log.String())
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
		for changed, key := range map[bool]i18n.Key{false: "fenster.kein_fenster", true: "fenster.kein_fenster_nach_beginn"} {
			_, text, err := noWindowTexts(cat, c.addr, gui.ErrNoWindow, changed)
			if err != nil {
				t.Fatal(err)
			}
			if want := catalogText(t, c.want, key); text != want {
				t.Errorf("address %q, changed %v: %q, want the %s text %q", c.addr, changed, text, c.want, want)
			}
		}
	}
	if _, _, err := noWindowTexts(nil, i18n.Sie, gui.ErrNoWindow, false); err == nil {
		t.Error("no catalog: no error")
	}
}

// Any other end of the window: 0 and no box when it closed; 1 when it ended
// with an error, which the log names, and the general box, because she
// double-clicked and would see nothing at all (#21 review r2, finding 11).
func TestWindowOtherEnds(t *testing.T) {
	general := catalogText(t, i18n.Sie, "fenster.kein_fenster")
	for _, c := range []struct {
		err   error
		code  int
		log   string
		boxes int
	}{
		{nil, 0, "", 0},
		{errors.New("wails: boom"), 1, "window: wails: boom\n" + general + "\n", 1},
	} {
		freshPC(t)
		_, boxes := stubWindow(t, c.err)
		var log bytes.Buffer
		if code := windowMain(&log, false); code != c.code || log.String() != c.log || len(*boxes) != c.boxes {
			t.Errorf("gui.Run = %v: code %d, log %q, %d boxes; want %d, %q, %d", c.err, code, log.String(), len(*boxes), c.code, c.log, c.boxes)
		} else if c.boxes == 1 && (*boxes)[0].text != general {
			t.Errorf("gui.Run = %v: the box says %q, want %q", c.err, (*boxes)[0].text, general)
		}
	}
	// An error before the window is no different.
	freshPC(t)
	runs, boxes := stubWindow(t, nil)
	old := executable
	executable = func() (string, error) { return "", errors.New("no such program") }
	t.Cleanup(func() { executable = old })
	var log bytes.Buffer
	if code := windowMain(&log, false); code != 1 || *runs != 0 || len(*boxes) != 1 || (*boxes)[0].text != general || !strings.Contains(log.String(), "no such program") {
		t.Errorf("an error before the window: code %d, %d runs, boxes %q, log %q", code, *runs, *boxes, log.String())
	}
}
