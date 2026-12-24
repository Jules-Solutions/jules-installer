package gui

import (
	"errors"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Model is what a window shows: a ViewModel to draw and her clicks to take.
// The installer's Controller is one; the Start-menu window «Jules Fernwartung»
// (internal/gate/window) is another.
type Model interface {
	View() (ViewModel, error)
	// Act takes an action id and its value (a choice's option id, a field's
	// text). ErrNotYet means the action is not open yet and is ignored.
	Act(id, value string) error
}

// Host is one window: it draws its Model's ViewModel with the embedded
// frontend and sends her clicks back. It knows nothing of what it hosts.
// Run opens it (app_windows.go); without the window build Run returns
// ErrNoWindow.
type Host struct {
	Title string // the native window title, from the catalog
	// Text is the catalog in her form of address, for the boxes Wails shows
	// by itself outside the page (wailsMessages). Without it Run refuses to
	// open the window: Wails' own texts are English.
	Text i18n.View
	// InstanceID keeps one window of this kind at a time: a second launch
	// brings the open one to the front.
	InstanceID string
	// DataDir is WebView2's data folder; empty means WebviewDataDir(). Two
	// windows open at once need two folders.
	DataDir string
	// Width and Height are the window's size; 0 means the installer's.
	Width, Height int
	Model         Model
	// Start runs once the window is up, BeforeClose when she closes it
	// (true keeps it open). Either may be nil.
	Start       func()
	BeforeClose func() (prevent bool)
	// Clipboard, when set, is bound to the window once it starts.
	Clipboard *Clipboard

	mu   sync.Mutex
	emit func(ViewModel)
	quit func()
}

// The installer's window size and its smallest size.
const (
	defaultWidth, defaultHeight       = 1000, 700
	defaultMinWidth, defaultMinHeight = 860, 600
)

// size is the window's size and smallest size: the installer's when Width
// or Height is unset, otherwise the given size, shrinkable to 86 %.
func (h *Host) size() (w, ht, minW, minH int) {
	if h.Width <= 0 || h.Height <= 0 {
		return defaultWidth, defaultHeight, defaultMinWidth, defaultMinHeight
	}
	return h.Width, h.Height, h.Width * 86 / 100, h.Height * 86 / 100
}

// Notify draws vm. Before the window is up it does nothing: the page asks for
// the view itself when it loads.
func (h *Host) Notify(vm ViewModel) {
	h.mu.Lock()
	emit := h.emit
	h.mu.Unlock()
	if emit != nil {
		emit(vm)
	}
}

// Quit closes the window; before it is up, nothing.
func (h *Host) Quit() {
	h.mu.Lock()
	quit := h.quit
	h.mu.Unlock()
	if quit != nil {
		quit()
	}
}

// up is called by Run once the window exists.
func (h *Host) up(emit func(ViewModel), quit func()) {
	h.mu.Lock()
	h.emit, h.quit = emit, quit
	h.mu.Unlock()
}

// App is bound to the page as window.go.gui.App: View and Act are all the
// page can call. The name is the binding's name in app.js.
type App struct{ h *Host }

// View returns the current page.
func (a *App) View() (ViewModel, error) { return a.h.Model.View() }

// Act sends her click. An action that is not open yet is ignored.
func (a *App) Act(id, value string) error {
	err := a.h.Model.Act(id, value)
	if errors.Is(err, ErrNotYet) {
		return nil
	}
	return err
}

// installerHost is the guided installer's window: its Controller is the
// Model. The caller runs the Host and calls Finish on the Controller after.
func installerHost(cfg RunConfig) (*Host, *Controller, error) {
	text := cfg.Catalog.For(cfg.State.Address)
	title, err := text.T("fenster.titel", nil)
	if err != nil {
		return nil, nil, err
	}
	h := &Host{Title: title, Text: text, InstanceID: singleInstanceID, Clipboard: cfg.Clipboard}
	ctl := NewController(cfg.Catalog, cfg.State, cfg.Driver, Options{
		Notify: h.Notify,
		Quit:   h.Quit,
		Log:    cfg.Log,
		Resume: cfg.Resume,
	})
	h.Model = ctl
	h.Start = ctl.Start
	h.BeforeClose = ctl.BeforeClose
	return h, ctl, nil
}
