//go:build windows && production

package gui

import (
	"errors"
	"reflect"
	"testing"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// stubWails replaces wails.Run, so that no window opens, and records the
// options it is started with.
func stubWails(t *testing.T) *[]*options.App {
	t.Helper()
	calls := new([]*options.App)
	old := wailsRun
	wailsRun = func(o *options.App) error {
		*calls = append(*calls, o)
		return nil
	}
	t.Cleanup(func() { wailsRun = old })
	return calls
}

// TestRunWailsRefusesWithoutWebView2 (t23, #7 review finding 2): without a
// usable WebView2, Wails is never started, so its preflight cannot ask in
// English or install anything before her consent; the caller gets an
// ErrNoWindow and shows her its own box.
func TestRunWailsRefusesWithoutWebView2(t *testing.T) {
	cat := catalog(t)
	for _, ver := range []string{"", "90.0.818.66"} {
		calls := stubWails(t)
		stubWebView2(t, ver, nil)
		err := runWails(cat.For(i18n.Sie), &options.App{Windows: &windows.Options{WebviewUserDataPath: `C:\data`}})
		if !errors.Is(err, ErrNoWebView2) || !errors.Is(err, ErrNoWindow) {
			t.Errorf("WebView2 %q: runWails = %v, want ErrNoWebView2", ver, err)
		}
		if len(*calls) != 0 {
			t.Errorf("WebView2 %q: Wails was started %d times; its preflight would have offered to install WebView2", ver, len(*calls))
		}
	}
}

// TestRunWailsChecksTheRuntimeWailsWouldUse (#15 review, finding 8): a window
// with a fixed runtime folder is checked against that folder, not against the
// installed runtime.
func TestRunWailsChecksTheRuntimeWailsWouldUse(t *testing.T) {
	cat := catalog(t)
	for _, win := range []*windows.Options{nil, {}, {WebviewBrowserPath: `C:\fixed`}} {
		stubWails(t)
		asked := stubWebView2(t, "131.0.2903.70", nil)
		*asked = "not asked"
		if err := runWails(cat.For(i18n.Sie), &options.App{Windows: win}); err != nil {
			t.Fatal(err)
		}
		want := ""
		if win != nil {
			want = win.WebviewBrowserPath
		}
		if *asked != want {
			t.Errorf("runtime folder %q: runWails checked %q", want, *asked)
		}
	}
}

// TestRunWailsGivesWailsHerTexts (t23): with a usable WebView2, Wails starts
// once, with every one of its texts from the catalog in her form of address,
// and the window's other Windows options kept.
func TestRunWailsGivesWailsHerTexts(t *testing.T) {
	cat := catalog(t)
	stubWebView2(t, "131.0.2903.70", nil)
	for _, a := range i18n.Addresses {
		want, err := wailsMessages(cat.For(a))
		if err != nil {
			t.Fatal(err)
		}
		for _, win := range []*windows.Options{nil, {WebviewUserDataPath: `C:\data`, Theme: windows.Dark}} {
			calls := stubWails(t)
			if err := runWails(cat.For(a), &options.App{Windows: win}); err != nil {
				t.Fatalf("%s: runWails = %v", a, err)
			}
			if len(*calls) != 1 {
				t.Fatalf("%s: Wails started %d times, want once", a, len(*calls))
			}
			got := (*calls)[0].Windows
			if got == nil || !reflect.DeepEqual(got.Messages, want) {
				t.Errorf("%s: Wails got Messages %+v, want the catalog's %+v", a, got, want)
				continue
			}
			if reflect.DeepEqual(got.Messages, windows.DefaultMessages()) {
				t.Errorf("%s: Wails got its English defaults", a)
			}
			if win != nil && (got.WebviewUserDataPath != `C:\data` || got.Theme != windows.Dark) {
				t.Errorf("%s: runWails lost the window's options: %+v", a, got)
			}
		}
	}
}

// TestRunWailsGetsItsTextsFromTheHost (#15 review r2, finding 5): the window's own start, Host.Run, hands the host's
// texts and its WebView2 folder to Wails.
func TestRunWailsGetsItsTextsFromTheHost(t *testing.T) {
	cat := catalog(t)
	stubWebView2(t, "131.0.2903.70", nil)
	for _, a := range i18n.Addresses {
		want, err := wailsMessages(cat.For(a))
		if err != nil {
			t.Fatal(err)
		}
		calls := stubWails(t)
		if err := (&Host{Title: "x", InstanceID: "test", DataDir: `C:\data`, Text: cat.For(a)}).Run(); err != nil {
			t.Fatalf("%s: Run = %v", a, err)
		}
		if len(*calls) != 1 {
			t.Fatalf("%s: Wails started %d times, want once", a, len(*calls))
		}
		if got := (*calls)[0].Windows; !reflect.DeepEqual(got.Messages, want) || got.WebviewUserDataPath != `C:\data` {
			t.Errorf("%s: Wails got %+v, want the host's texts and folder", a, got)
		}
	}
}
