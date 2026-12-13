package window

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// fakeGate answers the window's requests and records them.
type fakeGate struct {
	mu     sync.Mutex
	sent   []gate.Request
	answer func(gate.Request) (gate.Response, error)
}

func (f *fakeGate) call(r gate.Request) (gate.Response, error) {
	f.mu.Lock()
	f.sent = append(f.sent, r)
	answer := f.answer
	f.mu.Unlock()
	return answer(r)
}

func (f *fakeGate) cmds() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var s []string
	for _, r := range f.sent {
		s = append(s, string(r.Cmd))
	}
	return strings.Join(s, ",")
}

func catalog(t *testing.T) *i18n.Catalog {
	t.Helper()
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// session is a Session on the embedded catalog with the fake gate.
func session(t *testing.T, g *fakeGate) *Session {
	t.Helper()
	return &Session{
		Catalog: catalog(t),
		Gate:    g.call,
		Now:     func() time.Time { return now },
		Loc:     utc,
	}
}

func answers(r gate.Response) func(gate.Request) (gate.Response, error) {
	return func(gate.Request) (gate.Response, error) { return r, nil }
}

func view(t *testing.T, s *Session) gui.ViewModel {
	t.Helper()
	vm, err := s.View()
	if err != nil {
		t.Fatal(err)
	}
	return vm
}

func lead(vm gui.ViewModel) string {
	for _, b := range vm.Blocks {
		if b.Kind == gui.BlockLead {
			return text(b.Spans)
		}
	}
	return ""
}

func note(vm gui.ViewModel) string {
	for _, b := range vm.Blocks {
		if b.Kind == gui.BlockNote && b.Tone == gui.ToneFail {
			return text(b.Spans)
		}
	}
	return ""
}

var zu = gate.Response{V: 1, OK: true, State: gate.Zu, Mode: gate.ModeAufAnfrage, Address: "du",
	Offered: []gate.Mode{gate.ModeAufAnfrage}}

// Before the gate answers the window claims no state and offers nothing;
// Start asks the gate once and draws its answer through Notify.
func TestSessionStartDrawsTheGatesState(t *testing.T) {
	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	drawn := make(chan gui.ViewModel, 4)
	s.Notify = func(vm gui.ViewModel) { drawn <- vm }

	before := view(t, s)
	if !before.Busy || len(before.Actions) != 0 || len(before.Blocks) != 0 || before.Title != "Jules Fernwartung" {
		t.Fatalf("before the answer: %+v; want busy, the title, no blocks, no actions", before)
	}
	s.Start()
	var vm gui.ViewModel
	select {
	case vm = <-drawn:
	case <-time.After(5 * time.Second):
		t.Fatal("Start drew nothing within 5 s")
	}
	if vm.Busy || !strings.HasPrefix(lead(vm), "Der Zugang ist zu.") || primary(vm) != ActHereinlassen {
		t.Fatalf("after the answer: busy %t, lead %q, primary %q", vm.Busy, lead(vm), primary(vm))
	}
	if got := g.cmds(); got != "status" {
		t.Errorf("Start sent %q, want one status", got)
	}
}

// A gate that cannot be asked, or that refuses her account, shows its note
// in Sie, the form of address without an answer, and nothing to click.
func TestSessionWithoutAnAnswer(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(gate.Request) (gate.Response, error)
		note   string
	}{
		{"unreachable", func(gate.Request) (gate.Response, error) { return gate.Response{}, errors.New("pipe not found") },
			"Etwas hat nicht geklappt. Bitte rufen Sie Jules an."},
		// The pipe refuses a caller it does not serve with no state at all.
		{"refused", answers(gate.Response{V: 1, ErrKey: gate.ErrKeyNotAllowed}),
			"Mit diesem Konto geht das nicht. Melden Sie sich mit Ihrem eigenen Konto an."},
		{"a key this catalog lacks", answers(gate.Response{V: 1, ErrKey: "fernwartung.fehler.neu_erfunden"}),
			"Etwas hat nicht geklappt. Bitte rufen Sie Jules an."},
	} {
		s := session(t, &fakeGate{answer: c.answer})
		s.status()
		vm := view(t, s)
		if note(vm) != c.note || vm.Busy || len(vm.Actions) != 0 || lead(vm) != "" {
			t.Errorf("%s: note %q busy %t actions %d lead %q; want %q alone", c.name, note(vm), vm.Busy, len(vm.Actions), lead(vm), c.note)
		}
	}
}

// Her click goes to the gate, and its answer is the new page.
func TestSessionClickSendsAndDraws(t *testing.T) {
	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	s.status()
	offen := zu
	offen.State, offen.Granted = gate.Offen, true
	g.answer = answers(offen)
	if err := s.Act(ActHereinlassen, ""); err != nil {
		t.Fatal(err)
	}
	vm := view(t, s)
	if primary(vm) != ActSperren || !strings.Contains(lead(vm), "offen") || note(vm) != "" {
		t.Fatalf("after hereinlassen: primary %q lead %q note %q", primary(vm), lead(vm), note(vm))
	}
	if got := g.cmds(); got != "status,open" {
		t.Errorf("sent %q, want status,open", got)
	}
}

// A click the gate refuses or cannot answer changes nothing but the note:
// the page and the Verlauf's offset stay where they were.
func TestSessionFailedClickKeepsThePage(t *testing.T) {
	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	s.status()
	page := zu
	page.HistoryTotal, page.History = 25, []gate.Visit{{From: now.Add(-time.Hour), To: now.Add(-time.Hour / 2), EndReason: gate.ReasonFertig}}
	g.answer = answers(page)
	if err := s.Act(ActVerlauf, ""); err != nil {
		t.Fatal(err)
	}

	refused := zu
	refused.OK, refused.ErrKey = false, gate.ErrKeyMalformed
	g.answer = answers(refused)
	if err := s.Act(ActAelter, ""); err != nil {
		t.Fatal(err)
	}
	vm := view(t, s)
	if vm.Page != PageVerlauf || s.m.Offset != 0 || s.m.Resp.HistoryTotal != 25 || note(vm) != "Die Anfrage war unlesbar. Versuche es noch einmal." {
		t.Fatalf("after a refused Ältere: page %s offset %d total %d note %q", vm.Page, s.m.Offset, s.m.Resp.HistoryTotal, note(vm))
	}

	g.answer = func(gate.Request) (gate.Response, error) { return gate.Response{}, errors.New("timeout") }
	if err := s.Act(ActZurueck, ""); err != nil {
		t.Fatal(err)
	}
	vm = view(t, s)
	if vm.Page != PageVerlauf || note(vm) != "Etwas hat nicht geklappt. Ruf Jules an." {
		t.Fatalf("after an unanswered Zurück: page %s note %q", vm.Page, note(vm))
	}

	g.answer = answers(zu)
	if err := s.Act(ActZurueck, ""); err != nil {
		t.Fatal(err)
	}
	if vm = view(t, s); vm.Page != PageMain || note(vm) != "" {
		t.Fatalf("after Zurück: page %s note %q; want the main page, the note gone", vm.Page, note(vm))
	}
	if got := g.cmds(); got != "status,history,history,status,status" {
		t.Errorf("sent %q", got)
	}
}

// A click the window does not know goes nowhere and changes nothing.
func TestSessionUnknownClick(t *testing.T) {
	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	s.status()
	if err := s.Act("fertig", ""); err == nil {
		t.Fatal("fertig accepted: the window never sends it")
	}
	if err := s.Act(ActModus, string(gate.ModeStaendig)); err == nil {
		t.Fatal("a mode not offered was accepted")
	}
	if got := g.cmds(); got != "status" {
		t.Errorf("sent %q, want only the status", got)
	}
}

// "Entfernen" after the confirmation is the elevated removal (t32), never a
// gate request from the window. Without it in the build, her click shows
// the note instead of passing.
func TestSessionRemoval(t *testing.T) {
	confirm := func(s *Session) gui.ViewModel {
		t.Helper()
		for _, id := range []string{ActEntfernen, ActEntfernenJa} {
			if err := s.Act(id, ""); err != nil {
				t.Fatal(err)
			}
		}
		return view(t, s)
	}

	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	s.status()
	if vm := confirm(s); note(vm) != "Etwas hat nicht geklappt. Ruf Jules an." || vm.Dialog != nil {
		t.Errorf("no removal in the build: note %q dialog %+v", note(vm), vm.Dialog)
	}

	calls := 0
	s.Remove = func() error { calls++; return nil }
	if vm := confirm(s); note(vm) != "" || vm.Dialog != nil || calls != 1 {
		t.Errorf("removal: note %q dialog %+v calls %d", note(vm), vm.Dialog, calls)
	}
	s.Remove = func() error { return errors.New("she declined the admin prompt") }
	if vm := confirm(s); note(vm) != "Etwas hat nicht geklappt. Ruf Jules an." {
		t.Errorf("failed removal: note %q", note(vm))
	}
	if got := g.cmds(); got != "status" {
		t.Errorf("the window sent %q; the removal sends remove itself", got)
	}
}

// The host draws the session: its own window kind and WebView2 folder, the
// catalog's title, the session's Start and the host's Notify.
func TestNewHostWiring(t *testing.T) {
	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	h, err := NewHost(s)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := DataDir()
	if err != nil {
		t.Fatal(err)
	}
	if h.Title != "Jules Fernwartung" || h.InstanceID != InstanceID || h.DataDir != dir {
		t.Errorf("host %q %q %q", h.Title, h.InstanceID, h.DataDir)
	}
	if !strings.HasSuffix(dir, filepath.Join("JulesSolutions", "gate", "webview")) {
		t.Errorf("data folder %s, want its own beside the installer's", dir)
	}
	if h.Model != gui.Model(s) || s.Notify == nil || h.Start == nil {
		t.Fatalf("model %T notify %t start %t: the session is not the host's", h.Model, s.Notify != nil, h.Start != nil)
	}
	h.Start()
	deadline := time.Now().Add(5 * time.Second)
	for g.cmds() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := g.cmds(); got != "status" {
		t.Errorf("the host's Start sent %q, want the session's status", got)
	}
}

// Without the window build, "gate window" says so and exits unavailable.
func TestMainWithoutTheWindow(t *testing.T) {
	var errb bytes.Buffer
	if code := Main(&errb); code != gate.ExitUnavailable || !strings.Contains(errb.String(), "gate window: "+gui.ErrNoWindow.Error()) {
		t.Fatalf("Main = %d, stderr %q", code, errb.String())
	}
}
