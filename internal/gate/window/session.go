package window

import (
	"errors"
	"fmt"
	"io"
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
// the gate and draws the answer. A click the gate refuses or cannot answer
// changes nothing but the note it shows.
type Session struct {
	Catalog *i18n.Catalog
	// Gate sends one request to the gate (gate.Call in the program).
	Gate func(gate.Request) (gate.Response, error)
	// Remove runs the elevated removal, her one admin prompt, which sends
	// the gate "remove" itself (t32). Nil: this build has no removal, and
	// her click shows fernwartung.fehler.intern.
	Remove func() error
	// Notify draws a new view (the host's Notify). Nil draws nothing.
	Notify func(gui.ViewModel)
	Now    func() time.Time // nil: time.Now
	Loc    *time.Location   // nil: time.Local
	Log    func(string)     // nil: no log

	clicks sync.Mutex // one request at a time, in the order she clicked
	mu     sync.Mutex // guards m
	m      Model
}

var _ gui.Model = (*Session)(nil)

// Start asks the gate for its state once the window is up. Until the answer
// the page is busy; the call runs aside, so the window draws at once.
func (s *Session) Start() { go s.status() }

// status asks the gate for its state and draws the answer.
func (s *Session) status() {
	s.clicks.Lock()
	defer s.clicks.Unlock()
	s.mu.Lock()
	before := s.m
	s.mu.Unlock()
	after := before
	after.LastErr = ""
	s.store(s.send(after, Intent{Request: &gate.Request{Cmd: gate.CmdStatus}}, before))
}

// View draws the current page.
func (s *Session) View() (gui.ViewModel, error) {
	s.mu.Lock()
	m := s.m
	s.mu.Unlock()
	m.Now, m.Loc = time.Now(), time.Local
	if s.Now != nil {
		m.Now = s.Now()
	}
	if s.Loc != nil {
		m.Loc = s.Loc
	}
	return Build(s.Catalog, m)
}

// Act takes her click: it applies it to the model, sends what it asks for and
// draws the answer. Errors are the click's own (an unknown action, a mode not
// offered); what the gate says is shown on the page instead.
func (s *Session) Act(id, value string) error {
	s.clicks.Lock()
	defer s.clicks.Unlock()
	s.mu.Lock()
	before := s.m
	s.mu.Unlock()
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
// the model before the click comes back with the failure's note.
func (s *Session) send(after Model, in Intent, before Model) Model {
	if in.Request != nil {
		resp, err := s.Gate(*in.Request)
		switch {
		case err != nil:
			s.log(fmt.Sprintf("%s: %v", in.Request.Cmd, err))
			before.LastErr = gate.ErrKeyInternal
			return before
		case !resp.OK:
			s.log(fmt.Sprintf("%s: refused, %s", in.Request.Cmd, resp.ErrKey))
			before.LastErr = s.errKey(resp.ErrKey)
			return before
		}
		after.Resp = resp
	}
	if in.Removal {
		err := ErrNoRemoval
		if s.Remove != nil {
			err = s.Remove()
		}
		if err != nil {
			s.log("removal: " + err.Error())
			after.LastErr = gate.ErrKeyInternal
		}
	}
	return after
}

// ErrNoRemoval: this build has no elevated removal (t32).
var ErrNoRemoval = errors.New("window: the elevated removal is not in this build (t32)")

// errKey is the catalog key for the gate's refusal; a key this catalog does
// not have (a newer gate) reads as fernwartung.fehler.intern, so the page
// still draws.
func (s *Session) errKey(k string) string {
	if k == "" || !s.Catalog.Has(i18n.Key(k)) {
		return gate.ErrKeyInternal
	}
	return k
}

func (s *Session) store(m Model) {
	s.mu.Lock()
	s.m = m
	s.mu.Unlock()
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
	title, err := s.Catalog.For(i18n.Sie).T(keyTitel, nil)
	if err != nil {
		return nil, err
	}
	dir, err := DataDir()
	if err != nil {
		return nil, err
	}
	h := &gui.Host{Title: title, InstanceID: InstanceID, DataDir: dir, Model: s, Start: s.Start}
	s.Notify = h.Notify
	return h, nil
}

// Main runs "jules-installer gate window", the Start-menu entry «Jules
// Fernwartung»: it opens her window and blocks until she closes it. It
// returns the gate's exit codes; a build without the window exits with
// gate.ExitUnavailable.
func Main(stderr io.Writer) int {
	cat, err := i18n.Default()
	if err != nil {
		fmt.Fprintln(stderr, "gate window:", err)
		return gate.ExitUnavailable
	}
	var logMu sync.Mutex
	s := &Session{
		Catalog: cat,
		Gate:    func(r gate.Request) (gate.Response, error) { return gate.Call(r, gate.CallTimeout) },
		Log: func(line string) {
			logMu.Lock()
			defer logMu.Unlock()
			fmt.Fprintln(stderr, "gate window:", line)
		},
	}
	h, err := NewHost(s)
	if err != nil {
		fmt.Fprintln(stderr, "gate window:", err)
		return gate.ExitUnavailable
	}
	if err := h.Run(); err != nil {
		fmt.Fprintln(stderr, "gate window:", err)
		return gate.ExitUnavailable
	}
	return gate.ExitOK
}
