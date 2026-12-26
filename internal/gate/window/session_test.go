package window

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// blockText is the text of the page's first block of a kind.
func blockText(vm gui.ViewModel, kind gui.BlockKind) string {
	for _, b := range vm.Blocks {
		if b.Kind == kind {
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
	// The first view drawn is the busy one while the gate is asked; the
	// answer follows.
	var vm gui.ViewModel
	for i := 0; i < 2; i++ {
		select {
		case vm = <-drawn:
		case <-time.After(5 * time.Second):
			t.Fatal("Start drew no answer within 5 s")
		}
		if i == 0 && !vm.Busy {
			t.Fatalf("the first view drawn is not busy: %+v", vm)
		}
	}
	if vm.Busy || !strings.HasPrefix(lead(vm), "Der Zugang ist zu.") || primary(vm) != ActHereinlassen {
		t.Fatalf("after the answer: busy %t, lead %q, primary %q", vm.Busy, lead(vm), primary(vm))
	}
	if got := g.cmds(); got != "status" {
		t.Errorf("Start sent %q, want one status", got)
	}
}

// A gate that cannot be asked, or that refuses her account, shows its note
// in Sie, the form of address without an answer, and only «Nochmals
// versuchen» to click.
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
		if note(vm) != c.note || vm.Busy || len(vm.Actions) != 1 || primary(vm) != ActNochmals || lead(vm) != "" {
			t.Errorf("%s: note %q busy %t actions %d lead %q; want %q and Nochmals versuchen alone", c.name, note(vm), vm.Busy, len(vm.Actions), lead(vm), c.note)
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
// the page and the Verlauf's offset stay where they were. «Zurück» is the
// exception: it always brings her back to the main page, with the note.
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
	if vm.Page != PageMain || note(vm) != "Etwas hat nicht geklappt. Ruf Jules an." || primary(vm) != ActHereinlassen {
		t.Fatalf("after an unanswered Zurück: page %s note %q primary %q; want the main page with the state it knew and the note", vm.Page, note(vm), primary(vm))
	}

	g.answer = answers(zu)
	if err := s.Act(ActVerlauf, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Act(ActZurueck, ""); err != nil {
		t.Fatal(err)
	}
	if vm = view(t, s); vm.Page != PageMain || note(vm) != "" {
		t.Fatalf("after Zurück: page %s note %q; want the main page, the note gone", vm.Page, note(vm))
	}
	if got := g.cmds(); got != "status,history,history,status,history,status" {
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

	s.Remove = func() (bool, error) { return false, errors.New("steps 7: x") }
	if vm := confirm(s); note(vm) != "Etwas hat nicht geklappt. Ruf Jules an." || primary(vm) != ActHereinlassen {
		t.Errorf("failed removal: note %q primary %q", note(vm), primary(vm))
	}

	// She cancelled the administrator prompt: nothing was removed, which is
	// no failure and no reason to call Jules. The next click clears it.
	s.Remove = func() (bool, error) { return false, fmt.Errorf("%w (1223)", ErrRemovalDeclined) }
	declined := "Windows hat keine Erlaubnis bekommen. Darum ist nichts entfernt, und alles ist wie vorher."
	vm := confirm(s)
	if note(vm) != "" || blockText(vm, gui.BlockNote) != declined || primary(vm) != ActHereinlassen {
		t.Errorf("declined: fail note %q, note %q, primary %q", note(vm), blockText(vm, gui.BlockNote), primary(vm))
	}
	if err := s.Act(ActEntfernen, ""); err != nil {
		t.Fatal(err)
	}
	if vm := view(t, s); blockText(vm, gui.BlockNote) != "" {
		t.Errorf("the note stays after her next click: %q", blockText(vm, gui.BlockNote))
	}

	// Another elevated run of the program is still at work: nothing was removed, and the window says when to try again.
	s.Remove = func() (bool, error) { return false, fmt.Errorf("%w (running)", ErrRemovalBusy) }
	if vm := confirm(s); !strings.Contains(note(vm), "arbeitet noch") || !strings.Contains(note(vm), "in ein paar Minuten") || primary(vm) != ActHereinlassen {
		t.Errorf("busy: note %q primary %q", note(vm), primary(vm))
	}

	// Removed: the page says so and offers nothing, «Jules hereinlassen» least of all.
	for _, atBoot := range []bool{false, true} {
		s := session(t, g)
		s.m = Model{Resp: zu}
		calls := 0
		s.Remove = func() (bool, error) { calls++; return atBoot, nil }
		vm := confirm(s)
		if calls != 1 || vm.Dialog != nil || len(vm.Actions) != 0 || vm.Busy || note(vm) != "" || vm.Page != PageMain {
			t.Errorf("removed (at boot %t): calls %d dialog %+v actions %+v busy %t note %q", atBoot, calls, vm.Dialog, vm.Actions, vm.Busy, note(vm))
		}
		if want := "Die Fernwartung ist entfernt. Jules kann sich nicht mehr verbinden. Du kannst dieses Fenster schliessen."; lead(vm) != want {
			t.Errorf("removed: lead %q, want %q", lead(vm), want)
		}
		var texts []string
		for _, b := range vm.Blocks {
			if b.Kind == gui.BlockText {
				texts = append(texts, blockText(gui.ViewModel{Blocks: []gui.Block{b}}, gui.BlockText))
			}
		}
		want := []string{"Auf dem PC bleiben nur das Installationsprogramm mit dem Ergebnis dieser Entfernung, PowerShell 7 und ein SSH-Dienst, der schon vorher da war."}
		if atBoot {
			want = append(want, "Ein kleiner Rest wird beim nächsten Neustart gelöscht. Du musst dafür nichts tun.")
		}
		if !slices.Equal(texts, want) {
			t.Errorf("removed (at boot %t): texts %q, want %q", atBoot, texts, want)
		}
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
	if h.Text != s.Catalog.For(i18n.Sie) {
		t.Errorf("the host's texts are %+v, want the catalog's Sie: the gate has not answered yet", h.Text)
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

// At open with the gate unreachable she can ask again; its answer replaces
// the note.
func TestSessionRetry(t *testing.T) {
	g := &fakeGate{answer: func(gate.Request) (gate.Response, error) { return gate.Response{}, errors.New("pipe not found") }}
	s := session(t, g)
	s.status()
	if vm := view(t, s); primary(vm) != ActNochmals || lead(vm) != "" {
		t.Fatalf("unreachable at open: primary %q lead %q; want Nochmals versuchen and no state", primary(vm), lead(vm))
	}
	g.answer = answers(zu)
	if err := s.Act(ActNochmals, ""); err != nil {
		t.Fatal(err)
	}
	if vm := view(t, s); note(vm) != "" || primary(vm) != ActHereinlassen {
		t.Fatalf("after Nochmals: note %q primary %q; want the state", note(vm), primary(vm))
	}
	if got := g.cmds(); got != "status,status" {
		t.Errorf("sent %q", got)
	}
}

// While her click waits for the gate the page is busy and takes no click;
// the answer ends it.
func TestSessionBusyWhileInFlight(t *testing.T) {
	release := make(chan struct{})
	g := &fakeGate{answer: answers(zu)}
	s := session(t, g)
	s.status()
	var mu sync.Mutex
	var drawn []gui.ViewModel
	s.Notify = func(vm gui.ViewModel) { mu.Lock(); drawn = append(drawn, vm); mu.Unlock() }
	offen := zu
	offen.State, offen.Granted = gate.Offen, true
	g.answer = func(gate.Request) (gate.Response, error) { <-release; return offen, nil }
	done := make(chan error, 1)
	go func() { done <- s.Act(ActHereinlassen, "") }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(drawn)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mid := view(t, s)
	if !mid.Busy || len(mid.Actions) == 0 {
		t.Fatalf("in flight: busy %t actions %d", mid.Busy, len(mid.Actions))
	}
	for _, a := range mid.Actions {
		if !a.Disabled {
			t.Errorf("in flight: %s takes a click", a.ID)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	end := view(t, s)
	if end.Busy || primary(end) != ActSperren {
		t.Fatalf("answered: busy %t primary %q", end.Busy, primary(end))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(drawn) != 2 || !drawn[0].Busy || drawn[1].Busy {
		t.Errorf("drawn %d views; want the busy one, then the answer", len(drawn))
	}
}

// A page that cannot be drawn (a text missing from the catalog) shows the
// general error and «Nochmals versuchen», never a busy or blank window.
func TestSessionViewFallsBack(t *testing.T) {
	c, err := i18n.Parse([]byte(strings.Join([]string{
		"[gate.fenster.titel]", `du = "Jules Fernwartung"`, `sie = "Jules Fernwartung"`,
		"[fernwartung.fehler.intern]", `du = "Etwas hat nicht geklappt. Ruf Jules an."`, `sie = "Etwas hat nicht geklappt. Bitte rufen Sie Jules an."`,
		"[common.nochmals]", `du = "Nochmals versuchen"`, `sie = "Nochmals versuchen"`, ""}, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{Catalog: c, Gate: (&fakeGate{answer: answers(zu)}).call, Now: func() time.Time { return now }, Loc: utc}
	s.status()
	vm, err := s.View()
	if err != nil {
		t.Fatalf("View failed: %v", err)
	}
	if vm.Busy || note(vm) != "Etwas hat nicht geklappt. Ruf Jules an." || primary(vm) != ActNochmals {
		t.Fatalf("without gate.fenster.zu: busy %t note %q primary %q", vm.Busy, note(vm), primary(vm))
	}
}

// When the window closes after a removal, it takes its own folder and her helper's log along; WebView2 lets go of its
// files a moment later. With the gate still on this PC, or when that cannot be read, nothing is touched.
func TestCleanUpAfterARemoval(t *testing.T) {
	folder := func() (base, dir, other string) {
		base = t.TempDir()
		dir = filepath.Join(base, "JulesSolutions", "gate")
		other = filepath.Join(base, "JulesSolutions", "installer", "keep")
		for _, p := range []string{filepath.Join(dir, "webview", "x"), filepath.Join(dir, "helper.log"), other} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return base, dir, other
	}
	there := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	noWait := func(time.Duration) {}
	is := func(on bool, err error) func() (bool, error) { return func() (bool, error) { return on, err } }

	base, dir, other := folder()
	if err := cleanUp(base, is(true, nil), noWait); err != nil || !there(dir) {
		t.Errorf("the gate is installed: %v, folder there %v", err, there(dir))
	}
	if err := cleanUp(base, is(false, errors.New("no answer")), noWait); err == nil || !there(dir) {
		t.Errorf("whether the gate is installed cannot be read: %v, folder there %v", err, there(dir))
	}
	if err := cleanUp(base, is(false, nil), noWait); err != nil || there(dir) || !there(other) {
		t.Errorf("after the removal: %v, folder there %v, the installer's there %v", err, there(dir), there(other))
	}
	if err := cleanUp(base, is(false, nil), noWait); err != nil {
		t.Errorf("a second time: %v", err)
	}
}
