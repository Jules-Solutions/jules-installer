package window

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// InstanceID keeps one window «Jules Fernwartung» at a time: opening it
// again from the Start menu brings the open one to the front. It differs
// from the installer's, so both can be open at once.
const InstanceID = "3f0c2a71-9d84-4b6e-a5c2-jules-fernwartung"

// Session is her window's gui.Model: it keeps the Model, sends her clicks to
// the gate and draws the answer. While a request is in flight the page is
// busy and its buttons take no click. A click the gate refuses or cannot
// answer changes nothing but the note it shows, except «Zurück», which
// always brings her back to the main page.
type Session struct {
	Catalog *i18n.Catalog
	// Gate sends one request to the gate (gate.Call in the program).
	Gate func(gate.Request) (gate.Response, error)
	// Remove runs the elevated removal, her one admin prompt, which sends
	// the gate "remove" itself (t32). Nil: this build has no removal, and
	// her click shows fernwartung.fehler.intern.
	Remove RemoveFunc
	// Notify draws a new view (the host's Notify). Nil draws nothing.
	Notify func(gui.ViewModel)
	Now    func() time.Time // nil: time.Now
	Loc    *time.Location   // nil: time.Local
	Log    func(string)     // nil: no log

	clicks sync.Mutex // one request at a time, in the order she clicked
	mu     sync.Mutex // guards m and busy
	m      Model
	busy   bool
}

var _ gui.Model = (*Session)(nil)

// RemoveFunc runs the removal and reports whether a rest of it goes at the
// next boot. It returns ErrRemovalDeclined when she cancelled the
// administrator prompt: nothing was removed.
type RemoveFunc func() (atBoot bool, err error)

// ErrRemovalDeclined: she cancelled the administrator prompt.
var ErrRemovalDeclined = errors.New("window: the administrator prompt was cancelled, nothing was removed")

// ErrRemovalBusy: another elevated run of this program is still at work, so
// the removal did not start.
var ErrRemovalBusy = errors.New("window: another administrator part is still at work, nothing was removed")

// keyBusy says that, and to try again in a few minutes.
const keyBusy = "common.admin_belegt"

// Start asks the gate for its state once the window is up. Until the answer
// the page is busy; the call runs aside, so the window draws at once.
func (s *Session) Start() { go s.status() }

// status asks the gate for its state and draws the answer.
func (s *Session) status() {
	s.clicks.Lock()
	defer s.clicks.Unlock()
	before := s.model()
	after := before
	after.LastErr = ""
	s.store(s.send(after, Intent{Request: &gate.Request{Cmd: gate.CmdStatus}}, before))
}

// View draws the current page. If the page cannot be drawn (a text the
// catalog lacks), it draws the general error instead, so the window is never
// left busy or blank.
func (s *Session) View() (gui.ViewModel, error) {
	s.mu.Lock()
	m := s.m
	m.Busy = s.busy
	s.mu.Unlock()
	m.Now, m.Loc = time.Now(), time.Local
	if s.Now != nil {
		m.Now = s.Now()
	}
	if s.Loc != nil {
		m.Loc = s.Loc
	}
	vm, err := Build(s.Catalog, m)
	if err == nil {
		return vm, nil
	}
	s.log("draw: " + err.Error())
	return Build(s.Catalog, Model{Resp: gate.Response{Address: m.Resp.Address}, LastErr: gate.ErrKeyInternal, Now: m.Now, Loc: m.Loc})
}

// Act takes her click: it applies it to the model, sends what it asks for and
// draws the answer. Errors are the click's own (an unknown action, a mode not
// offered); what the gate says is shown on the page instead.
func (s *Session) Act(id, value string) error {
	s.clicks.Lock()
	defer s.clicks.Unlock()
	before := s.model()
	after := before
	in, err := Act(&after, id, value)
	if err != nil {
		s.log(err.Error())
		return err
	}
	s.store(s.send(after, in, before))
	return nil
}

// send carries out the intent from the model after her click. On a failure
// the model before the click comes back with the failure's note; a click that
// navigates keeps its page. While it waits, the page is busy.
func (s *Session) send(after Model, in Intent, before Model) Model {
	if in.Request == nil && !in.Removal {
		return after
	}
	s.setBusy(true)
	defer s.setBusy(false)
	failed := func(key string) Model {
		if in.Navigates {
			after.LastErr = key
			return after
		}
		before.LastErr = key
		return before
	}
	if in.Request != nil {
		resp, err := s.Gate(*in.Request)
		switch {
		case err != nil:
			s.log(fmt.Sprintf("%s: %v", in.Request.Cmd, err))
			return failed(gate.ErrKeyInternal)
		case !resp.OK:
			s.log(fmt.Sprintf("%s: refused, %s", in.Request.Cmd, resp.ErrKey))
			return failed(s.errKey(resp.ErrKey))
		}
		after.Resp = resp
	}
	if in.Removal {
		atBoot, err := false, ErrNoRemoval
		if s.Remove != nil {
			atBoot, err = s.Remove()
		}
		if err != nil {
			s.log("removal: " + err.Error())
		}
		switch {
		case err == nil:
			after.Removed, after.AtBoot = true, atBoot
		case errors.Is(err, ErrRemovalDeclined):
			after.Declined = true
		case errors.Is(err, ErrRemovalBusy):
			after.LastErr = keyBusy
		default:
			after.LastErr = gate.ErrKeyInternal
		}
	}
	return after
}

// ErrNoRemoval: this build has no elevated removal (t32).
var ErrNoRemoval = errors.New("window: the elevated removal is not in this build (t32)")

// errKey is the catalog key for the gate's refusal; a refusal without one
// reads as fernwartung.fehler.intern. A key this catalog does not have (a
// newer gate) falls back when the page is drawn (Build).
func (s *Session) errKey(k string) string {
	if k == "" {
		return gate.ErrKeyInternal
	}
	return k
}

func (s *Session) model() Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m
}

// setBusy marks a request in flight and draws the page with it.
func (s *Session) setBusy(b bool) {
	s.mu.Lock()
	s.busy = b
	s.mu.Unlock()
	if b {
		s.redraw()
	}
}

func (s *Session) store(m Model) {
	s.mu.Lock()
	s.m = m
	s.mu.Unlock()
	s.redraw()
}

func (s *Session) redraw() {
	if s.Notify == nil {
		return
	}
	vm, err := s.View()
	if err != nil {
		s.log(err.Error())
		return
	}
	s.Notify(vm)
}

func (s *Session) log(line string) {
	if s.Log != nil {
		s.Log(line)
	}
}

// DataDir is WebView2's folder for this window,
// %LOCALAPPDATA%\JulesSolutions\gate\webview: its own, beside the
// installer's, since two windows open at once need two folders.
func DataDir() (string, error) {
	base, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "JulesSolutions", "gate", "webview"), nil
}

// NewHost puts the session in a window: its title from the catalog (the same
// in du and Sie), one window at a time, its own WebView2 folder, the
// installer's size. The session draws through the host.
func NewHost(s *Session) (*gui.Host, error) {
	text := s.Catalog.For(i18n.Sie) // the gate has not answered yet, so her form of address is not known
	title, err := text.T(keyTitel, nil)
	if err != nil {
		return nil, err
	}
	dir, err := DataDir()
	if err != nil {
		return nil, err
	}
	h := &gui.Host{Title: title, Text: text, InstanceID: InstanceID, DataDir: dir, Model: s, Start: s.Start}
	s.Notify = h.Notify
	return h, nil
}

// cleanTries and cleanEvery bound the wait for WebView2's own processes, which
// end a moment after the window and hold files in its folder until then.
const (
	cleanTries = 20
	cleanEvery = 500 * time.Millisecond
)

// cleanUp removes what the gate's parts wrote below base (%LOCALAPPDATA%):
// this window's folder and her helper's log, once the gate is gone from this
// PC. The elevated removal cannot take the files this window still holds, and
// leaves them to it. It runs with her rights, and never leaves base.
func cleanUp(base string, installed func() (bool, error), sleep func(time.Duration)) error {
	if on, err := installed(); err != nil || on {
		return err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join("JulesSolutions", "gate")
	for i := 1; ; i++ {
		if err = root.RemoveAll(dir); err == nil {
			return nil
		}
		if i == cleanTries {
			return fmt.Errorf("remove %s: %w", dir, err)
		}
		sleep(cleanEvery)
	}
}

// Main runs "jules-installer gate window", the Start-menu entry «Jules
// Fernwartung»: it opens her window and blocks until she closes it. After a
// removal it then takes its own files along (cleanUp). It
// returns the gate's exit codes; a build without the window exits with
// gate.ExitUnavailable. Its log lines go to stderr. remove is the elevated
// removal behind «Fernwartung entfernen».
func Main(stderr io.Writer, remove RemoveFunc) int {
	lg := log.New(stderr, "gate window: ", 0)
	cat, err := i18n.Default()
	if err != nil {
		lg.Println(err)
		return gate.ExitUnavailable
	}
	s := &Session{
		Catalog: cat,
		Gate:    func(r gate.Request) (gate.Response, error) { return gate.Call(r, gate.CallTimeout) },
		Remove:  remove,
		Log:     func(line string) { lg.Println(line) },
	}
	h, err := NewHost(s)
	if err != nil {
		lg.Println(err)
		return gate.ExitUnavailable
	}
	if err := h.Run(); err != nil {
		lg.Println(err)
		return gate.ExitUnavailable
	}
	if base, err := os.UserCacheDir(); err != nil {
		lg.Println(err)
	} else if err := cleanUp(base, gate.ServiceInstalled, time.Sleep); err != nil {
		lg.Println(err)
	}
	return gate.ExitOK
}
