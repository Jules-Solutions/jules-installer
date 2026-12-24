package stages

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
	"github.com/Jules-Solutions/jules-installer/internal/signin"
)

// fakeUpdater keeps a state and the phases a stage set, in order.
type fakeUpdater struct {
	mu     sync.Mutex
	st     *gui.State
	phases []gui.Phase
	steps  []string // SignIn.Step after every update
}

func newUpdater() *fakeUpdater { return &fakeUpdater{st: gui.NewState(i18n.Sie, "")} }

func (u *fakeUpdater) Update(f func(s *gui.State)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f(u.st)
	u.steps = append(u.steps, u.st.SignIn.Step)
}

func (u *fakeUpdater) Phase(p gui.Phase) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.phases = append(u.phases, p)
}

func (u *fakeUpdater) last() gui.Phase {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.phases[len(u.phases)-1]
}

func (u *fakeUpdater) saw(step string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, s := range u.steps {
		if s == step {
			return true
		}
	}
	return false
}

type fakeFlow struct {
	code    string
	err     error
	started chan struct{} // closed when Wait begins, if set
	release chan struct{} // if set, Wait blocks until it closes or the run ends
	deaf    bool          // Wait ignores the run's end: a code that arrives late
}

func (f *fakeFlow) AuthorizeURL() string { return "https://auth.example/installer/authorize?state=s" }
func (f *fakeFlow) Close()               {}

func (f *fakeFlow) Wait(ctx context.Context) (string, error) {
	if f.started != nil {
		close(f.started)
	}
	if f.release != nil {
		if f.deaf {
			<-f.release
		} else {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-f.release:
			}
		}
	}
	return f.code, f.err
}

// fakeAuth answers the exchange with the next scripted answer.
type fakeAuth struct {
	mu        sync.Mutex
	flowErr   error
	flows     []*fakeFlow // used in order before plain flows
	exchanges []error     // nil: success
	revoked   []string    // the keys a revoke succeeded for
	revokeErr []error     // the answers of the revoke attempts in order; then success
	attempts  int         // revoke attempts, failed ones too
	begun     int
}

func (a *fakeAuth) Begin() (Flow, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.begun++
	if len(a.flows) > 0 {
		f := a.flows[0]
		a.flows = a.flows[1:]
		f.code = "c0de"
		return f, nil
	}
	err := a.flowErr // the browser's answer applies to the first sign-in only
	a.flowErr = nil
	return &fakeFlow{code: "c0de", err: err}, nil
}

func (a *fakeAuth) revokedKeys() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.revoked...)
}

func (a *fakeAuth) Exchange(_ context.Context, _ Flow, _ string) (*secret.Secret, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var err error
	if len(a.exchanges) > 0 {
		err, a.exchanges = a.exchanges[0], a.exchanges[1:]
	}
	if err != nil {
		return nil, "", err
	}
	return secret.New([]byte("dck_stage_test_key")), "user-anna", nil
}

func (a *fakeAuth) Revoke(_ context.Context, key *secret.Secret) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts++
	if len(a.revokeErr) > 0 {
		err := a.revokeErr[0]
		a.revokeErr = a.revokeErr[1:]
		if err != nil {
			return err
		}
	}
	a.revoked = append(a.revoked, string(key.Bytes()))
	return nil
}

// settle waits for the sign-in's revokes, which run in the background, so a
// test reads what they did, and fails when they do not end.
func settle(t *testing.T, s *SignIn) {
	t.Helper()
	if !s.WaitRevokes(10 * time.Second) {
		t.Fatal("the revokes did not end")
	}
}

// fakeProfiles answers with the scripted errors, then the profile.
type fakeProfiles struct {
	mu      sync.Mutex
	answers []error
	calls   int
	keys    []string // the keys it was asked with
	// With release set, the first call is held: it closes asked, waits for
	// release whatever happens to its run meanwhile, and answers heldErr
	// (nil: her profile). That is jules-api's answer arriving late.
	asked, release chan struct{}
	heldErr        error
}

func (p *fakeProfiles) Profile(_ context.Context, key *secret.Secret) (*downloads.Bundle, error) {
	p.mu.Lock()
	p.calls++
	p.keys = append(p.keys, string(key.Bytes()))
	held := p.release != nil && p.calls == 1
	p.mu.Unlock()
	if held {
		close(p.asked)
		<-p.release
		if p.heldErr != nil {
			return nil, p.heldErr
		}
		return herProfile()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if key.Empty() {
		return nil, downloads.ErrKeyRejected
	}
	if len(p.answers) > 0 {
		err := p.answers[0]
		p.answers = p.answers[1:]
		return nil, err
	}
	return herProfile()
}

func (p *fakeProfiles) keysAsked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.keys...)
}

func herProfile() (*downloads.Bundle, error) {
	pr, err := profile.Parse([]byte(`{"v":1,"client":"beispiel","name":"Anna","address":"du","vault":{"mode":"clone"},"support":{"offer":true,"modes":["auf-anfrage"]}}`))
	if err != nil {
		return nil, err
	}
	return &downloads.Bundle{Profile: pr, Sha256: "00", Version: "1"}, nil
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), time.Minute) // a busy PC needs ten seconds to start a program
	t.Cleanup(cancel)
	return c
}

// His MVZSA2 in one sitting: signed in, then 403 not approved and 404 no
// profile linked while Jules works, then her profile. The page waits through
// both without failing and goes on by itself.
func TestSignInWaitsForApprovalAndProfile(t *testing.T) {
	a := &fakeAuth{}
	p := &fakeProfiles{answers: []error{downloads.ErrNotApproved, downloads.ErrNoProfileLinked, errors.New("connection reset"), downloads.ErrNoProfileLinked}}
	var opened []string
	s := &SignIn{Auth: a, Profiles: p, Poll: time.Millisecond, Open: func(u string) error { opened = append(opened, u); return nil }}
	u := newUpdater()
	if err := s.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 {
		t.Errorf("browser opened %d times, want 1", len(opened))
	}
	if !u.saw("profil_warten") {
		t.Errorf("the page never showed the profile wait; steps %v", u.steps)
	}
	if p.calls != 5 {
		t.Errorf("profile asked %d times, want 5 (4 waits, then the profile)", p.calls)
	}
	if u.last() != gui.PhaseDone || u.st.SignIn.Step != "done" || u.st.Name != "Anna" || u.st.Address != i18n.Du {
		t.Errorf("end: phase %v, step %q, name %q, address %q", u.last(), u.st.SignIn.Step, u.st.Name, u.st.Address)
	}
	if s.Bundle() == nil || s.Key() == nil {
		t.Error("the bundle or the key is not held after page 2")
	}
}

// Each refusal of the handoff is a wait with a text, not a failure, so
// "Nochmals versuchen" starts a new sign-in; anything else fails.
func TestSignInRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flowErr error
		exch    error
		want    i18n.Key
	}{
		{"not approved", nil, signin.ErrAccessDenied, "anmelden.freigabe_warten"},
		{"denied in the browser", signin.ErrAccessDenied, nil, "anmelden.freigabe_warten"},
		{"code expired", nil, signin.ErrInvalidGrant, "anmelden.abgelaufen"},
		{"key creation off", nil, signin.ErrUnavailable, "anmelden.gesperrt"},
	} {
		a := &fakeAuth{flowErr: tc.flowErr, exchanges: []error{tc.exch}}
		s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
		u := newUpdater()
		if err := s.Enter(ctx(t), u); err != nil {
			t.Errorf("%s: Enter = %v, want a wait", tc.name, err)
			continue
		}
		if u.last() != gui.PhaseWaiting || u.st.SignIn.Error != tc.want || s.Key() != nil {
			t.Errorf("%s: phase %v, error %q, key held %v; want waiting, %q, no key", tc.name, u.last(), u.st.SignIn.Error, s.Key() != nil, tc.want)
		}
		// "Nochmals versuchen": the page is entered again and signs in anew.
		if err := s.Enter(ctx(t), u); err != nil || u.last() != gui.PhaseDone || a.begun != 2 {
			t.Errorf("%s: retry: err %v, phase %v, sign-ins %d; want done after a second sign-in", tc.name, err, u.last(), a.begun)
		}
	}
	other := errors.New("network down")
	s := &SignIn{Auth: &fakeAuth{exchanges: []error{other}}, Profiles: &fakeProfiles{}}
	if err := s.Enter(ctx(t), newUpdater()); !errors.Is(err, other) {
		t.Errorf("other error: Enter = %v, want it returned (the page fails, Nochmals)", err)
	}
}

// A key the platform rejects is forgotten, so the next try signs in again.
// A minted one is revoked as it is dropped: jules-api's 401 does not disable
// it at jules-auth.
func TestSignInKeyRejected(t *testing.T) {
	a := &fakeAuth{}
	p := &fakeProfiles{answers: []error{downloads.ErrKeyRejected}}
	s := &SignIn{Auth: a, Profiles: p, Poll: time.Millisecond}
	u := newUpdater()
	if err := s.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if u.st.SignIn.Error != "anmelden.schluessel_fehler" || s.Key() != nil || u.last() != gui.PhaseWaiting {
		t.Fatalf("error %q, key held %v, phase %v", u.st.SignIn.Error, s.Key() != nil, u.last())
	}
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("revoked %q, want the rejected minted key once", got)
	}
}

// Before her consent a stop revokes the key (flow.md page 2) and wipes it.
func TestCloseRevokesBeforeConsent(t *testing.T) {
	a := &fakeAuth{}
	s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if err := s.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	k := s.Key()
	s.Close(false)
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("revoked %d keys, want 1", len(got))
	}
	if s.Key() != nil || !k.Empty() {
		t.Error("the key is not wiped")
	}
	// Nothing to revoke without a key.
	none := &fakeAuth{}
	ns := &SignIn{Auth: none}
	ns.Close(false)
	settle(t, ns)
	if len(none.revoked) != 0 {
		t.Error("revoked without a key")
	}
}

// Page 5a: waits for 1Password, stores the key, reads it back, wipes it.
func TestKeyStage(t *testing.T) {
	key := secret.New([]byte("dck_stage_test_key"))
	store := &keystore.Fake{NotReadyFor: 2}
	var stored keystore.Ref
	forgot := false
	k := &KeyStage{Store: store, Poll: time.Millisecond,
		Key:    func() *secret.Secret { return key },
		Forget: func() { forgot = true; key.Wipe() },
		Stored: func(r keystore.Ref) { stored = r }}
	u := newUpdater()
	if err := k.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if store.Readies() != 3 || store.Puts() != 1 || stored == "" || !forgot || !key.Empty() {
		t.Errorf("readies %d puts %d stored %q forgot %v wiped %v", store.Readies(), store.Puts(), stored, forgot, key.Empty())
	}
	if u.st.Programmes.OnePassword != "fertig" {
		t.Errorf("5a ends at %q", u.st.Programmes.OnePassword)
	}
	// A failed store keeps the key, so "Nochmals versuchen" can try again.
	key2 := secret.New([]byte("dck_stage_test_key"))
	k2 := &KeyStage{Store: &keystore.Fake{PutErr: errors.New("Windows Hello dismissed")}, Poll: time.Millisecond,
		Key: func() *secret.Secret { return key2 }, Forget: func() { key2.Wipe() }}
	if err := k2.Enter(ctx(t), newUpdater()); err == nil || key2.Empty() {
		t.Errorf("failed store: err %v, key wiped %v; want an error and the key kept", err, key2.Empty())
	}
	if err := (&KeyStage{Store: &keystore.Fake{}, Key: func() *secret.Secret { return nil }}).Enter(ctx(t), newUpdater()); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: err %v", err)
	}
}

// The Driver hands page 2 and 5a to their stages and the rest to Next; Close
// reaches the sign-in.
func TestDriverCloses(t *testing.T) {
	a := &fakeAuth{}
	s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if err := s.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	var d gui.Closer = &Driver{SignIn: s}
	d.Close(false)
	if len(a.revokedKeys()) != 1 {
		t.Errorf("Driver.Close did not revoke before consent")
	}
}

// After her consent, a minted key page 5a has not stored yet is still
// dropped by Close, so it is revoked (#12 review, finding 4). Once 5a has
// stored it and read it back (ForgetKey), Close has nothing to revoke.
func TestCloseRevokesAKeyNotYetStored(t *testing.T) {
	a := &fakeAuth{}
	s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if err := s.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	k := s.Key()
	s.Close(true)
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("Close(true) before page 5a stored the key: revoked %q, want it once", got)
	}
	if s.Key() != nil || !k.Empty() {
		t.Error("the key is not wiped")
	}

	// The permit side: page 5a stores it, wired as the program wires it.
	a2 := &fakeAuth{}
	s2 := &SignIn{Auth: a2, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if err := s2.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	store := &keystore.Fake{}
	ks := &KeyStage{Store: store, Poll: time.Millisecond, Key: s2.Key, Forget: s2.ForgetKey}
	if err := ks.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	s2.Close(true)
	settle(t, s2)
	if got := a2.revokedKeys(); store.Puts() != 1 || len(got) != 0 {
		t.Errorf("after page 5a stored the key (puts %d): revoked %q, want nothing", store.Puts(), got)
	}
}

// A minted key that a paste replaces is dropped unstored, so it is revoked,
// once; the pasted key that replaced it is not (#12 review, finding 4, its
// probe P1). SignIn.Act takes the paste at any sub-step: a click on a view
// drawn before the exchange's update arrived reaches it.
func TestPasteRevokesTheMintedKeyItReplaces(t *testing.T) {
	a := &fakeAuth{}
	s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	if err := s.Enter(c, u); err != nil {
		t.Fatal(err)
	}
	minted := s.Key()
	if _, err := s.Act(c, gui.ActEinfuegen, "", u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Act(c, gui.ActSchluessel, "dck_pasted_key_0123", u); err != nil {
		t.Fatal(err)
	}
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("after the paste: revoked %q, want the minted key once", got)
	}
	if !minted.Empty() {
		t.Error("the replaced minted key is not wiped")
	}
	if k := s.Key(); k == nil || !k.Equal([]byte("dck_pasted_key_0123")) {
		t.Error("the pasted key is not the key held")
	}
	s.Close(false)
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 {
		t.Errorf("after Close: revoked %d keys, want only the minted one", len(got))
	}
}

// A pasted key is never revoked, however it is dropped: replaced by another
// paste, rejected by jules-api, or held at Close before or after her
// consent. The revoke route refuses every key the exchange did not mint
// (contracts section 4).
func TestPastedKeyIsNeverRevoked(t *testing.T) {
	a := &fakeAuth{}
	p := &fakeProfiles{}
	s := &SignIn{Auth: a, Profiles: p, Poll: time.Millisecond}
	c := ctx(t)
	paste := func(v string) *secret.Secret {
		t.Helper()
		if _, err := s.Act(c, gui.ActSchluessel, v, newUpdater()); err != nil {
			t.Fatal(err)
		}
		return s.Key()
	}
	first := paste("dck_pasted_one")
	p.mu.Lock()
	p.answers = []error{downloads.ErrKeyRejected}
	p.mu.Unlock()
	paste("dck_pasted_two") // replaces the first, then jules-api rejects it
	if !first.Empty() || s.Key() != nil {
		t.Errorf("replaced key wiped %v, rejected key still held %v", first.Empty(), s.Key() != nil)
	}
	third := paste("dck_pasted_three")
	s.Close(true)
	s2 := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if _, err := s2.Act(c, gui.ActSchluessel, "dck_pasted_four", newUpdater()); err != nil {
		t.Fatal(err)
	}
	settle(t, s)
	s2.Close(false)
	settle(t, s2)
	if got := a.revokedKeys(); len(got) != 0 {
		t.Errorf("pasted keys were revoked (%d calls); the route refuses keys the exchange did not mint", len(got))
	}
	if third == nil || !third.Empty() || s.Key() != nil || s2.Key() != nil {
		t.Error("a pasted key is not wiped at Close")
	}
}

// fakeClipboard is her clipboard.
type fakeClipboard struct {
	mu   sync.Mutex
	text string
	sets int
}

func (c *fakeClipboard) Text() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text, nil
}

func (c *fakeClipboard) SetText(s string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.text = s
	c.sets++
	return nil
}

func (c *fakeClipboard) get() (string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text, c.sets
}

// The last fallback (contracts section 4): she leaves the browser for the
// paste; the browser sign-in ends, the pasted key is checked by the profile
// fetch, and her clipboard no longer holds it. This run did not mint a
// pasted key, so a stop before her consent only wipes it.
func TestSignInPaste(t *testing.T) {
	started := make(chan struct{})
	a := &fakeAuth{flows: []*fakeFlow{{started: started, release: make(chan struct{})}}}
	p := &fakeProfiles{}
	clip := &fakeClipboard{text: "dck_pasted_key_0123\r\n"}
	s := &SignIn{Auth: a, Profiles: p, Clipboard: clip, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	browser := make(chan error, 1)
	go func() { browser <- s.Enter(c, u) }()
	<-started
	if handled, err := s.Act(c, gui.ActEinfuegen, "", u); !handled || err != nil {
		t.Fatalf("einfuegen: handled %v, err %v", handled, err)
	}
	if err := <-browser; !errors.Is(err, context.Canceled) {
		t.Errorf("the browser sign-in returned %v, want it ended", err)
	}
	if u.st.SignIn.Step != "paste" || u.last() != gui.PhaseWaiting {
		t.Fatalf("after einfuegen: step %q, phase %v", u.st.SignIn.Step, u.last())
	}
	if handled, err := s.Act(c, gui.ActSchluessel, "  dck_pasted_key_0123\n", u); !handled || err != nil {
		t.Fatalf("schluessel: handled %v, err %v", handled, err)
	}
	if u.last() != gui.PhaseDone || u.st.SignIn.Step != "done" || s.Bundle() == nil {
		t.Errorf("end: phase %v, step %q, bundle held %v", u.last(), u.st.SignIn.Step, s.Bundle() != nil)
	}
	if len(p.keys) != 1 || p.keys[0] != "dck_pasted_key_0123" {
		t.Errorf("profile asked with %q, want the trimmed pasted key once", p.keys)
	}
	if text, _ := clip.get(); text != "" {
		t.Error("the clipboard still holds the key")
	}
	k := s.Key()
	s.Close(false)
	settle(t, s)
	if n := len(a.revokedKeys()); n != 0 {
		t.Errorf("a pasted key was revoked (%d calls); the route refuses keys it did not mint", n)
	}
	if s.Key() != nil || !k.Empty() {
		t.Error("the pasted key is not wiped")
	}
}

// Her clipboard is cleared only when it holds the key; whatever else she
// copied stays.
func TestPasteLeavesOtherClipboardAlone(t *testing.T) {
	clip := &fakeClipboard{text: "Einkaufsliste"}
	s := &SignIn{Auth: &fakeAuth{}, Profiles: &fakeProfiles{}, Clipboard: clip, Poll: time.Millisecond}
	if _, err := s.Act(ctx(t), gui.ActSchluessel, "dck_typed_by_hand", newUpdater()); err != nil {
		t.Fatal(err)
	}
	if text, sets := clip.get(); text != "Einkaufsliste" || sets != 0 {
		t.Errorf("clipboard %q after %d sets; want it untouched", text, sets)
	}
}

// What cannot be a key never leaves the program, and a key the platform
// rejects is forgotten. Both leave her on the paste field with the error.
func TestPasteRefusals(t *testing.T) {
	for _, v := range []string{"", "   ", "hello", "dck_", "dck_with space", "dck_ctl\x00", "dck_" + strings.Repeat("a", maxKeyLen)} {
		p := &fakeProfiles{}
		s := &SignIn{Auth: &fakeAuth{}, Profiles: p, Poll: time.Millisecond}
		u := newUpdater()
		if _, err := s.Act(ctx(t), gui.ActSchluessel, v, u); err != nil {
			t.Errorf("%q: %v", v, err)
			continue
		}
		if p.calls != 0 || s.Key() != nil || u.st.SignIn.Step != "paste" || u.st.SignIn.Error != "anmelden.schluessel_fehler" {
			t.Errorf("%q: profile calls %d, key held %v, step %q, error %q", v, p.calls, s.Key() != nil, u.st.SignIn.Step, u.st.SignIn.Error)
		}
	}
	p := &fakeProfiles{answers: []error{downloads.ErrKeyRejected}}
	s := &SignIn{Auth: &fakeAuth{}, Profiles: p, Poll: time.Millisecond}
	u := newUpdater()
	if _, err := s.Act(ctx(t), gui.ActSchluessel, "dck_revoked_key", u); err != nil {
		t.Fatal(err)
	}
	if p.calls != 1 || s.Key() != nil || u.st.SignIn.Step != "paste" || u.st.SignIn.Error != "anmelden.schluessel_fehler" || u.last() != gui.PhaseWaiting {
		t.Errorf("rejected: profile calls %d, key held %v, step %q, error %q, phase %v", p.calls, s.Key() != nil, u.st.SignIn.Step, u.st.SignIn.Error, u.last())
	}
}

// A sign-in that was ended changes nothing: a code that arrives after
// "Schlüssel einfügen" mints a key nobody will use, so that key is revoked
// and not kept, and the page stays on the paste field.
func TestEndedSignInKeepsNothing(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	a := &fakeAuth{flows: []*fakeFlow{{started: started, release: release, deaf: true}}}
	p := &fakeProfiles{}
	s := &SignIn{Auth: a, Profiles: p, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	done := make(chan error, 1)
	go func() { done <- s.Enter(c, u) }()
	<-started
	if _, err := s.Act(c, gui.ActEinfuegen, "", u); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the ended sign-in returned %v, want context.Canceled", err)
	}
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("revoked %q, want the late key once", got)
	}
	if s.Key() != nil || p.calls != 0 || u.st.SignIn.Step != "paste" {
		t.Errorf("key held %v, profile calls %d, step %q; want nothing kept and the paste field", s.Key() != nil, p.calls, u.st.SignIn.Step)
	}
}

// Until a page's stage is built, the page fails instead of showing itself
// done; page 1 runs nothing and passes.
func TestUnbuiltPagesFail(t *testing.T) {
	for _, page := range gui.Pages {
		err := Unbuilt{}.Enter(ctx(t), page, nil)
		if page == gui.PageWillkommen {
			if err != nil {
				t.Errorf("%s: %v, want nil", page, err)
			}
			continue
		}
		if !errors.Is(err, ErrNotBuilt) {
			t.Errorf("%s: %v, want ErrNotBuilt", page, err)
		}
	}
}

// A refusal that reaches an ended sign-in does not reach the page: the
// paste field she switched to stays as it is.
func TestEndedSignInLeavesThePage(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	a := &fakeAuth{flows: []*fakeFlow{{started: started, release: release, deaf: true, err: signin.ErrAccessDenied}}}
	s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	done := make(chan error, 1)
	go func() { done <- s.Enter(c, u) }()
	<-started
	if _, err := s.Act(c, gui.ActEinfuegen, "", u); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if u.st.SignIn.Step != "paste" || u.st.SignIn.Error != "" || u.last() != gui.PhaseWaiting {
		t.Errorf("step %q, error %q, phase %v; want the paste field untouched", u.st.SignIn.Step, u.st.SignIn.Error, u.last())
	}
}

// F5 (a), #12 review finding 5: her profile arriving for a run that has
// ended is not kept. «Schlüssel einfügen» ends the browser sign-in while
// jules-api answers its profile request.
func TestEndedRunSetsNoBundle(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	p := &fakeProfiles{asked: asked, release: release} // the held answer is her profile
	s := &SignIn{Auth: &fakeAuth{}, Profiles: p, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	done := make(chan error, 1)
	go func() { done <- s.Enter(c, u) }()
	<-asked
	if _, err := s.Act(c, gui.ActEinfuegen, "", u); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if s.Bundle() != nil {
		t.Error("the ended run's profile was kept as her bundle")
	}
	if u.st.SignIn.Step != "paste" {
		t.Errorf("step %q, want the paste field", u.st.SignIn.Step)
	}
}

// F5 (b): jules-api's 401 for a run that has ended forgets nothing. The
// browser sign-in asked with its minted key; before the answer came she
// pasted a key, which the profile fetch accepted. The late 401 leaves the
// pasted key in memory and the page done.
func TestEndedRunForgetsNoKey(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	p := &fakeProfiles{asked: asked, release: release, heldErr: downloads.ErrKeyRejected}
	s := &SignIn{Auth: &fakeAuth{}, Profiles: p, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	done := make(chan error, 1)
	go func() { done <- s.Enter(c, u) }()
	<-asked
	if _, err := s.Act(c, gui.ActEinfuegen, "", u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Act(c, gui.ActSchluessel, "dck_pasted_key_0123", u); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if k := s.Key(); k == nil || !k.Equal([]byte("dck_pasted_key_0123")) {
		t.Errorf("key held %v; the ended run's 401 forgot the pasted key", k != nil)
	}
	if u.st.SignIn.Step != "done" || u.st.SignIn.Error != "" || u.last() != gui.PhaseDone {
		t.Errorf("step %q, error %q, phase %v; want the paste's page left done", u.st.SignIn.Step, u.st.SignIn.Error, u.last())
	}
}

// F5 (c): a run that has ended asks nothing with a key: not the key she
// pasted meanwhile, and not its own. Her paste lands while the browser
// sign-in is between the exchange and its first profile request; the run's
// log line there is the one point between the two where it holds no lock,
// so the test pastes from it.
func TestEndedRunAsksWithNoKey(t *testing.T) {
	p := &fakeProfiles{}
	u := newUpdater()
	c := ctx(t)
	var s *SignIn
	held := make(chan struct{})
	var once sync.Once
	pasted := make(chan error, 1)
	logf := func(format string, _ ...any) {
		switch {
		case strings.HasPrefix(format, "signin: signed in"):
			go func() {
				_, err := s.Act(c, gui.ActSchluessel, "dck_pasted_key_0123", u)
				pasted <- err
			}()
			<-held
		case strings.HasPrefix(format, "signin: key pasted"):
			once.Do(func() { close(held) })
		}
	}
	s = &SignIn{Auth: &fakeAuth{}, Profiles: p, Poll: time.Millisecond, Log: logf}
	_ = s.Enter(c, u)
	if err := <-pasted; err != nil {
		t.Fatal(err)
	}
	if got := p.keysAsked(); len(got) != 1 || got[0] != "dck_pasted_key_0123" {
		t.Errorf("the profile was asked with %q; want the pasted key once, by the paste", got)
	}
	if u.st.SignIn.Step != "done" || s.Bundle() == nil {
		t.Errorf("step %q, bundle held %v; want the paste's page done", u.st.SignIn.Step, s.Bundle() != nil)
	}
}

// F5 (d): a run that has ended answers that it was ended, whatever its late
// answer was, so the controller never reads it as page 2's: a nil would mark
// the page done under a later run, an error would mark it failed.
func TestEndedRunReportsItsEnd(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flowErr error // the browser's late answer
		exch    error // the exchange's late answer
	}{
		{"a late refusal", signin.ErrAccessDenied, nil},
		{"a late failure", nil, errors.New("connection reset")},
	} {
		started, release := make(chan struct{}), make(chan struct{})
		a := &fakeAuth{flows: []*fakeFlow{{started: started, release: release, deaf: true, err: tc.flowErr}}, exchanges: []error{tc.exch}}
		s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
		u := newUpdater()
		c := ctx(t)
		done := make(chan error, 1)
		go func() { done <- s.Enter(c, u) }()
		<-started
		if _, err := s.Act(c, gui.ActEinfuegen, "", u); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("%s: the ended run answered %v, want context.Canceled", tc.name, err)
		}
	}
}

// «Anmeldung erneut öffnen» while the sign-in waits opens the same authorize
// URL again (contracts section 4): no new PKCE request, so the exchange that
// is pending after her registration still completes.
func TestReopenKeepsTheSameSignIn(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	a := &fakeAuth{flows: []*fakeFlow{{started: started, release: release}}}
	var mu sync.Mutex
	var opened []string
	open := func(u string) error { mu.Lock(); opened = append(opened, u); mu.Unlock(); return nil }
	s := &SignIn{Auth: a, Profiles: &fakeProfiles{}, Open: open, Poll: time.Millisecond}
	u := newUpdater()
	c := ctx(t)
	done := make(chan error, 1)
	go func() { done <- s.Enter(c, u) }()
	<-started
	if handled, err := s.Act(c, gui.ActBrowser, "", u); !handled || err != nil {
		t.Fatalf("reopen: handled %v, err %v", handled, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 2 || opened[0] != opened[1] || a.begun != 1 {
		t.Errorf("opened %q with %d sign-ins; want the same URL twice and one sign-in", opened, a.begun)
	}
	if u.last() != gui.PhaseDone {
		t.Errorf("phase %v, want the pending sign-in done", u.last())
	}
}
