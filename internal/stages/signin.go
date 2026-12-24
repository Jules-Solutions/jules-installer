package stages

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
	"github.com/Jules-Solutions/jules-installer/internal/signin"
)

// Flow is one browser sign-in (signin.Flow behind AuthClient).
type Flow interface {
	AuthorizeURL() string
	Wait(ctx context.Context) (code string, err error)
	Close()
}

// Auth is jules-auth's installer handoff (contracts section 4).
type Auth interface {
	Begin() (Flow, error)
	Exchange(ctx context.Context, f Flow, code string) (*secret.Secret, string, error)
	Revoke(ctx context.Context, key *secret.Secret) error
}

// Profiles fetches her profile bundle (contracts section 3).
type Profiles interface {
	Profile(ctx context.Context, key *secret.Secret) (*downloads.Bundle, error)
}

// Clipboard is her clipboard (*gui.Clipboard in the program).
type Clipboard interface {
	Text() (string, error)
	SetText(s string) error
}

// keyPrefix starts every platform key jules-auth mints.
const keyPrefix = "dck_"

// maxKeyLen bounds a pasted key; a real one is far shorter.
const maxKeyLen = 512

// pastedKey trims what she pasted and refuses what cannot be a key, so a
// stray paste never goes over the network. The platform answers the rest.
func pastedKey(v string) (*secret.Secret, bool) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, keyPrefix) || len(v) == len(keyPrefix) || len(v) > maxKeyLen {
		return nil, false
	}
	for i := 0; i < len(v); i++ {
		if c := v[i]; c <= ' ' || c > '~' {
			return nil, false
		}
	}
	return secret.New([]byte(v)), true
}

// ProfilePoll is how often page 2 asks again while Jules links her profile.
const ProfilePoll = 5 * time.Second

// Page 2's sub-steps (gui.State.SignIn.Step).
const (
	stepBrowser      = ""
	stepPaste        = "paste"
	stepProfile      = "profile"
	stepProfilWarten = "profil_warten"
	stepDone         = "done"
)

// SignIn is page 2: the platform sign-in, then her profile into memory.
//
// His MVZSA2: she registers during the call, he approves her, then links her
// profile. So the page waits through "not approved" (403) and "no profile
// linked" (404) without failing out: the first needs a new sign-in after his
// approval ("Nochmals versuchen"), the second polls by itself.
//
// The key paste is the last fallback (contracts section 4): the field is
// masked, and her clipboard is cleared once the key is read from it.
type SignIn struct {
	Auth      Auth
	Profiles  Profiles
	Open      func(url string) error // opens her browser
	Clipboard Clipboard              // optional: cleared after a paste
	Poll      time.Duration          // 0: ProfilePoll
	Log       Logf
	// RevokeBackoff is the wait before each retry of a revoke that failed for
	// a reason that can pass (no network, jules-auth busy or down); nil:
	// DefaultRevokeBackoff. Its length is the number of retries.
	RevokeBackoff []time.Duration

	revoking inflight // the revokes still running, in the background

	mu     sync.Mutex
	key    *secret.Secret
	pasted bool // the key came by paste: the exchange did not mint it, so it is never revoked
	user   string
	bundle *downloads.Bundle
	flow   Flow
	stop   context.CancelFunc // ends the current run when the next one starts, or at Close
}

// run is one run of page 2: an Enter, «Schlüssel einfügen», or a paste.
// Starting a run ends the one before it, and Close ends the last; both
// cancel under s.mu. Every effect of a run passes one check, do, under the
// same lock, so once a run has ended it changes nothing: not the page, not
// the key in memory, not the bundle. It asks nothing with a key, and it
// answers that it was ended instead of what it was doing.
type run struct {
	s      *SignIn
	ctx    context.Context
	page   Updater        // reached only through do
	key    *secret.Secret // the key this run asks with: held when it started, or minted or pasted by it
	pasted bool           // key came by paste
}

// start ends the current run of the page and starts the next. A key already
// in memory becomes the new run's own; the ended run's sign-in is not
// reopened («Anmeldung erneut öffnen» reopens the current run's only).
func (s *SignIn) start(ctx context.Context, u Updater) *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
	}
	r := &run{s: s, page: u}
	r.ctx, s.stop = context.WithCancel(ctx)
	if !s.key.Empty() {
		r.key, r.pasted = s.key, s.pasted
	}
	s.flow = nil
	return r
}

// do runs f under s.mu while the run is the current one, and reports whether
// it ran: the one check every effect of a run passes.
func (r *run) do(f func()) bool {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.ctx.Err() != nil {
		return false
	}
	f()
	return true
}

// Update changes the page while the run is current (Updater).
func (r *run) Update(f func(st *gui.State)) { r.do(func() { r.page.Update(f) }) }

// Phase sets the page's phase while the run is current (Updater).
func (r *run) Phase(p gui.Phase) { r.do(func() { r.page.Phase(p) }) }

// end is the run's answer to its caller: once the run has ended, that it was
// ended (ctx.Err()), whatever it was doing, so an ended run's late answer
// never reads as the page's (the controller marks a page done on a nil).
func (r *run) end(err error) error {
	if !r.do(func() {}) {
		return r.ctx.Err()
	}
	return err
}

// hold makes key the key in memory and this run's own, while the run is
// current, and drops the key it replaces: a pasted key that replaces a
// minted one revokes it. Once the run has ended it keeps nothing and reports
// false; the caller drops key.
func (r *run) hold(key *secret.Secret, user string, pasted bool) bool {
	var old *secret.Secret
	var oldPasted bool
	if !r.do(func() {
		if r.s.key != key {
			old, oldPasted = r.s.key, r.s.pasted
		}
		r.s.key, r.s.user, r.s.pasted = key, user, pasted
		r.key, r.pasted = key, pasted
	}) {
		return false
	}
	r.s.drop(old, oldPasted, "a pasted key replaced it")
	return true
}

// ask lends the run's own key for one request, while the run is current: an
// ended run asks with no key, neither its own nor the one held now.
func (r *run) ask() (*secret.Secret, bool) {
	var key *secret.Secret
	ok := r.do(func() { key = r.key })
	return key, ok
}

// Enter runs page 2. With a key already in memory it only (re)loads the profile.
func (s *SignIn) Enter(ctx context.Context, u Updater) error {
	r := s.start(ctx, u)
	return r.end(s.signIn(r))
}

// signIn is Enter's run: the browser sign-in, then her profile.
func (s *SignIn) signIn(r *run) error {
	if r.key != nil {
		return s.loadProfile(r)
	}
	f, err := s.Auth.Begin()
	if err != nil {
		return err
	}
	defer s.endFlow(f)
	if !r.do(func() { s.flow = f }) {
		return r.ctx.Err()
	}
	r.Update(func(st *gui.State) { st.SignIn = gui.SignIn{Step: stepBrowser} })
	r.Phase(gui.PhaseWaiting)
	if s.Open != nil {
		if err := s.Open(f.AuthorizeURL()); err != nil {
			s.Log.printf("signin: the browser did not open (%v); she can use \"Anmeldung erneut öffnen\"", err)
		}
	}
	code, err := f.Wait(r.ctx)
	if err != nil {
		return s.refused(r, err)
	}
	key, user, err := s.Auth.Exchange(r.ctx, f, code)
	if err != nil {
		return s.refused(r, err)
	}
	if !r.hold(key, user, false) {
		// The run ended while the key was minted: nothing will use it.
		s.drop(key, false, "the sign-in it came from was ended")
		return r.ctx.Err()
	}
	s.Log.printf("signin: signed in as user %s (key held in memory only)", user)
	return s.loadProfile(r)
}

func (s *SignIn) endFlow(f Flow) {
	f.Close()
	s.mu.Lock()
	if s.flow == f {
		s.flow = nil
	}
	s.mu.Unlock()
}

// waiting shows a text and leaves the page waiting for her, with
// "Nochmals versuchen"; it is not a failure.
func waiting(u Updater, k i18n.Key, retryAfter string) error {
	return waitingAt(u, stepBrowser, k, retryAfter)
}

// waitingAt is waiting on a given sub-step: the paste stays on its field.
func waitingAt(u Updater, step string, k i18n.Key, retryAfter string) error {
	u.Update(func(st *gui.State) {
		st.SignIn.Step = step
		st.SignIn.Error = k
		st.SignIn.RetryAfter = retryAfter
	})
	u.Phase(gui.PhaseWaiting)
	return nil
}

// refused maps the handoff's answers to the page (contracts section 4).
func (s *SignIn) refused(u Updater, err error) error {
	s.Log.printf("signin: %v", err)
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, signin.ErrAccessDenied):
		return waiting(u, "anmelden.freigabe_warten", "")
	case errors.Is(err, signin.ErrSlowDown):
		secs := int(signin.RetryAfter(err) / time.Second)
		if secs <= 0 {
			secs = 30
		}
		return waiting(u, "anmelden.zu_viele", strconv.Itoa(secs))
	case errors.Is(err, signin.ErrInvalidGrant), errors.Is(err, signin.ErrInvalidRequest):
		return waiting(u, "anmelden.abgelaufen", "")
	case errors.Is(err, signin.ErrUnavailable):
		return waiting(u, "anmelden.gesperrt", "")
	}
	return err
}

// loadProfile fetches her profile with the run's key, polling while Jules
// approves her account or links her profile.
func (s *SignIn) loadProfile(r *run) error {
	poll := s.Poll
	if poll <= 0 {
		poll = ProfilePoll
	}
	r.Update(func(st *gui.State) { st.SignIn.Step, st.SignIn.Error = stepProfile, "" })
	r.Phase(gui.PhaseRunning)
	for {
		key, ok := r.ask()
		if !ok {
			return r.ctx.Err()
		}
		b, err := s.Profiles.Profile(r.ctx, key)
		switch {
		case err == nil:
			// Her profile and the page that shows it, as one effect.
			if !r.do(func() {
				s.bundle = b
				r.page.Update(func(st *gui.State) {
					st.ApplyProfile(b.Profile)
					st.SignIn = gui.SignIn{Step: stepDone}
				})
				r.page.Phase(gui.PhaseDone)
			}) {
				return r.ctx.Err()
			}
			s.Log.printf("signin: profile %s version %s loaded (sha256 %s), in memory", b.Profile.Client, b.Version, b.Sha256)
			return nil
		case errors.Is(err, downloads.ErrNotApproved), errors.Is(err, downloads.ErrNoProfileLinked):
			r.Update(func(st *gui.State) { st.SignIn.Step, st.SignIn.Error = stepProfilWarten, "" })
			r.Phase(gui.PhaseWaiting)
		case errors.Is(err, downloads.ErrKeyRejected):
			// The key is no good: forget it, so "Nochmals versuchen" signs in
			// again; a pasted one leaves her on the paste field. Only this
			// run's key, and the page with it, as one effect. jules-api's 401
			// does not disable a minted key at jules-auth, so it is dropped
			// like any other: revoked, after the page says so.
			var dropped *secret.Secret
			var pasted bool
			if !r.do(func() {
				dropped, pasted = r.key, r.pasted
				if s.key == r.key {
					s.key, s.pasted = nil, false
				}
				r.key = nil
				step := stepBrowser
				if pasted {
					step = stepPaste
				}
				_ = waitingAt(r.page, step, "anmelden.schluessel_fehler", "")
			}) {
				return r.ctx.Err()
			}
			s.drop(dropped, pasted, "jules-api rejected it")
			return nil
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return err
		default:
			s.Log.printf("signin: profile: %v (asking again)", err)
		}
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case <-time.After(poll):
		}
	}
}

// Act handles page 2's own actions. handled is false for anything else.
func (s *SignIn) Act(ctx context.Context, action, value string, u Updater) (handled bool, err error) {
	switch action {
	case gui.ActBrowser:
		s.mu.Lock()
		f := s.flow
		s.mu.Unlock()
		if f != nil && s.Open != nil {
			return true, s.Open(f.AuthorizeURL())
		}
		return true, nil
	case gui.ActEinfuegen:
		// The paste replaces the browser sign-in: end it, so its loopback
		// closes and a late answer cannot race the pasted key. The paste
		// field is the new run's page.
		r := s.start(ctx, u)
		return true, r.end(waitingAt(r, stepPaste, "", ""))
	case gui.ActSchluessel:
		return true, s.paste(ctx, u, value)
	}
	return false, nil
}

// paste takes the key she pasted. The platform's answer to the profile
// fetch is the check (flow.md page 2: done when the key answers 200 at
// jules-api and her profile is loaded).
func (s *SignIn) paste(ctx context.Context, u Updater, value string) error {
	key, ok := pastedKey(value)
	if !ok {
		s.Log.printf("signin: the pasted text is not a key (%d characters)", len(value))
		return waitingAt(u, stepPaste, "anmelden.schluessel_fehler", "")
	}
	s.clearClipboard(key)
	r := s.start(ctx, u)
	if !r.hold(key, "", true) {
		s.drop(key, true, "")
		return r.ctx.Err()
	}
	s.Log.printf("signin: key pasted (held in memory only)")
	return r.end(s.loadProfile(r))
}

// clearClipboard empties her clipboard when it holds the pasted key, and
// leaves anything else she copied alone.
func (s *SignIn) clearClipboard(key *secret.Secret) {
	if s.Clipboard == nil {
		return
	}
	text, err := s.Clipboard.Text()
	if err != nil {
		s.Log.printf("signin: clipboard not read: %v", err)
		return
	}
	held := []byte(strings.TrimSpace(text))
	defer secret.Zero(held)
	if !key.Equal(held) {
		return
	}
	if err := s.Clipboard.SetText(""); err != nil {
		s.Log.printf("signin: clipboard not cleared: %v", err)
		return
	}
	s.Log.printf("signin: clipboard cleared after the paste")
}

// Key lends the key in memory (nil when there is none). The caller must not
// keep it past its use.
func (s *SignIn) Key() *secret.Secret {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key.Empty() {
		return nil
	}
	return s.key
}

// Bundle is her profile bundle, in memory (nil before page 2 is done).
func (s *SignIn) Bundle() *downloads.Bundle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bundle
}

// ForgetKey wipes the key: page 5a calls it once the key is in her store
// and read back. From then on there is no key in memory to drop, so Close
// revokes nothing.
func (s *SignIn) ForgetKey() {
	key, _ := s.takeKey()
	key.Wipe()
}

// takeKey takes the key out of memory and hands it to the caller, with
// whether it came by paste.
func (s *SignIn) takeKey() (*secret.Secret, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, pasted := s.key, s.pasted
	s.key, s.pasted = nil, false
	return key, pasted
}

// drop ends a key the program no longer holds. A key the exchange minted
// is revoked at jules-auth first: page 5a has not stored it (its ForgetKey
// leaves nothing to drop), so nothing will ever use it, and it must not stay
// valid (flow.md page 2). A pasted key is only wiped: the revoke route
// refuses every key the exchange did not mint (contracts section 4).
func (s *SignIn) drop(key *secret.Secret, pasted bool, why string) {
	if key.Empty() {
		return
	}
	if pasted {
		s.Log.printf("signin: the pasted key is not revoked (the exchange did not mint it); wiped")
		key.Wipe()
		return
	}
	s.revoke(key, why)
}

// revokeTimeout bounds each attempt of a revoke.
const revokeTimeout = 10 * time.Second

// DefaultRevokeBackoff is the wait before each retry of a failed revoke: five
// attempts over about a minute, while the program runs.
var DefaultRevokeBackoff = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}

// maxRetryAfter caps a Retry-After that jules-auth sends with a 429.
const maxRetryAfter = 30 * time.Second

// RevokeSettle bounds how long the program's end waits for revokes that are
// still retrying (Driver.Close).
const RevokeSettle = 30 * time.Second

// Close ends page 2's part of the run: it ends the current run, so nothing
// of it changes anything after, and takes the key out of memory in the same
// step. A key still in memory was not stored by page 5a, before her consent
// or after it, so it is dropped: a minted key is revoked at jules-auth
// (flow.md page 2: she stopped, so nothing of it may stay valid), a pasted
// one is wiped.
func (s *SignIn) Close(consented bool) {
	s.mu.Lock()
	if s.stop != nil {
		s.stop()
	}
	key, pasted := s.key, s.pasted
	s.key, s.pasted = nil, false
	s.mu.Unlock()
	why := "she stopped before her consent"
	if consented {
		why = "she stopped before page 5a stored it"
	}
	s.drop(key, pasted, why)
}

// revoke disables a key the exchange minted (200 and 401 both mean gone),
// in the background, so neither her page nor the program waits on jules-auth.
// A failure that can pass is retried after each wait of RevokeBackoff; a
// refusal (the route does not know the key) is not. The key is wiped after
// the last attempt. The log names the reason and the error, never the key.
func (s *SignIn) revoke(key *secret.Secret, why string) {
	s.revoking.begin()
	go func() {
		defer s.revoking.end()
		defer key.Wipe()
		s.revokeRetrying(key, why)
	}()
}

func (s *SignIn) revokeRetrying(key *secret.Secret, why string) {
	backoff := s.RevokeBackoff
	if backoff == nil {
		backoff = DefaultRevokeBackoff
	}
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), revokeTimeout)
		err := s.Auth.Revoke(ctx, key)
		cancel()
		if err == nil {
			s.Log.printf("signin: key revoked (%s), attempt %d", why, attempt)
			return
		}
		if !revokeRetryable(err) {
			s.Log.printf("signin: revoke refused (%s), not retried: %v", why, err)
			return
		}
		if attempt > len(backoff) {
			s.Log.printf("signin: revoke failed %d times (%s), given up; the key stays valid until it is deleted in her account: %v", attempt, why, err)
			return
		}
		wait := backoff[attempt-1]
		if ra := signin.RetryAfter(err); ra > wait {
			wait = min(ra, maxRetryAfter)
		}
		s.Log.printf("signin: revoke failed (%s), attempt %d, again in %s: %v", why, attempt, wait, err)
		time.Sleep(wait)
	}
}

// revokeRetryable: no answer (the network, a timeout) and jules-auth busy or
// down (429, 5xx) can pass; any other answer is a refusal that a retry would
// only repeat.
func revokeRetryable(err error) bool {
	var e *signin.Error
	if errors.As(err, &e) {
		return e.Status == 429 || e.Status >= 500
	}
	return true
}

// WaitRevokes waits up to d for the revokes still running, one that starts
// while it waits included, and reports whether all of them ended. The
// program's end calls it (Driver.Close).
func (s *SignIn) WaitRevokes(d time.Duration) bool {
	if s.revoking.wait(d) {
		return true
	}
	s.Log.printf("signin: revokes still retrying after %s as the program ends", d)
	return false
}

// inflight counts work that runs on in the background. It is not a
// sync.WaitGroup, because work may begin while another goroutine waits: an
// ended sign-in run drops a key it minted late while the program's end waits
// for the revokes. A WaitGroup forbids that and ends the process with
// "WaitGroup is reused before previous Wait has returned". The zero value is
// ready to use.
type inflight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n is back at 0; made when it leaves 0
}

func (f *inflight) begin() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == 0 {
		f.idle = make(chan struct{})
	}
	f.n++
}

func (f *inflight) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n == 0 {
		close(f.idle)
	}
}

// wait waits up to d until nothing runs, and reports whether it got there.
// After every wake it looks again: new work may have begun meanwhile.
func (f *inflight) wait(d time.Duration) bool {
	timeout := time.NewTimer(d)
	defer timeout.Stop()
	for {
		f.mu.Lock()
		n, idle := f.n, f.idle
		f.mu.Unlock()
		if n == 0 {
			return true
		}
		select {
		case <-idle:
		case <-timeout.C:
			return false
		}
	}
}

// AuthClient adapts *signin.Client to Auth.
type AuthClient struct{ C *signin.Client }

type flowAdapter struct{ f *signin.Flow }

func (a flowAdapter) AuthorizeURL() string                     { return a.f.URL }
func (a flowAdapter) Wait(ctx context.Context) (string, error) { return a.f.Wait(ctx) }
func (a flowAdapter) Close()                                   { a.f.Close() }

// Begin implements Auth.
func (a AuthClient) Begin() (Flow, error) {
	f, err := a.C.Begin()
	if err != nil {
		return nil, err
	}
	return flowAdapter{f}, nil
}

// Exchange implements Auth.
func (a AuthClient) Exchange(ctx context.Context, f Flow, code string) (*secret.Secret, string, error) {
	fa, ok := f.(flowAdapter)
	if !ok {
		return nil, "", errors.New("stages: a flow from another Auth")
	}
	return a.C.Exchange(ctx, fa.f, code)
}

// Revoke implements Auth.
func (a AuthClient) Revoke(ctx context.Context, key *secret.Secret) error {
	return a.C.Revoke(ctx, key)
}
