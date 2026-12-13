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

	mu     sync.Mutex
	key    *secret.Secret
	pasted bool // the key came by paste: the exchange did not mint it, so it is never revoked
	user   string
	bundle *downloads.Bundle
	flow   Flow
	stop   context.CancelFunc // ends the previous run when the page is entered again
}

// Enter runs page 2. With a key already in memory it only (re)loads the profile.
func (s *SignIn) Enter(ctx context.Context, u Updater) error {
	ctx = s.begin(ctx)
	u = s.guard(ctx, u)
	if s.Key() != nil {
		return s.loadProfile(ctx, u)
	}
	f, err := s.Auth.Begin()
	if err != nil {
		return err
	}
	s.setFlow(f)
	defer s.endFlow(f)
	u.Update(func(st *gui.State) { st.SignIn = gui.SignIn{Step: stepBrowser} })
	u.Phase(gui.PhaseWaiting)
	if s.Open != nil {
		if err := s.Open(f.AuthorizeURL()); err != nil {
			s.Log.printf("signin: the browser did not open (%v); she can use \"Anmeldung erneut öffnen\"", err)
		}
	}
	code, err := f.Wait(ctx)
	if err != nil {
		return s.refused(u, err)
	}
	key, user, err := s.Auth.Exchange(ctx, f, code)
	if err != nil {
		return s.refused(u, err)
	}
	if !s.holdLive(ctx, key, user, false) {
		// The run ended while the key was minted: nothing will use it.
		s.revoke(key, "the sign-in it came from was ended")
		key.Wipe()
		return ctx.Err()
	}
	s.Log.printf("signin: signed in as user %s (key held in memory only)", user)
	return s.loadProfile(ctx, u)
}

// holdLive keeps a key in memory, unless a later run or Close has ended
// this run meanwhile: then it keeps nothing and reports false. A key held
// before is dropped: a pasted key replaces a minted one, which is revoked.
func (s *SignIn) holdLive(ctx context.Context, key *secret.Secret, user string, pasted bool) bool {
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	var old *secret.Secret
	var oldPasted bool
	if s.key != key {
		old, oldPasted = s.key, s.pasted
	}
	s.key, s.user, s.pasted = key, user, pasted
	s.mu.Unlock()
	s.drop(old, oldPasted, "a pasted key replaced it")
	return true
}

// guard drops the page changes of a run that a later run or Close ended:
// begin and Close cancel under s.mu, and every change checks under s.mu, so
// once they return nothing of the old run reaches the page.
func (s *SignIn) guard(ctx context.Context, u Updater) Updater {
	return runUpdater{s: s, ctx: ctx, u: u}
}

type runUpdater struct {
	s   *SignIn
	ctx context.Context
	u   Updater
}

func (r runUpdater) Update(f func(st *gui.State)) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.ctx.Err() == nil {
		r.u.Update(f)
	}
}

func (r runUpdater) Phase(p gui.Phase) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.ctx.Err() == nil {
		r.u.Phase(p)
	}
}

// begin cancels a previous run of the page (a second Enter after "Nochmals")
// and returns this run's context.
func (s *SignIn) begin(ctx context.Context) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
	}
	ctx, s.stop = context.WithCancel(ctx)
	return ctx
}

func (s *SignIn) setFlow(f Flow) {
	s.mu.Lock()
	s.flow = f
	s.mu.Unlock()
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

// loadProfile fetches her profile with the key, polling while Jules approves
// her account or links her profile.
func (s *SignIn) loadProfile(ctx context.Context, u Updater) error {
	poll := s.Poll
	if poll <= 0 {
		poll = ProfilePoll
	}
	u.Update(func(st *gui.State) { st.SignIn.Step, st.SignIn.Error = stepProfile, "" })
	u.Phase(gui.PhaseRunning)
	for {
		b, err := s.Profiles.Profile(ctx, s.Key())
		switch {
		case err == nil:
			s.mu.Lock()
			s.bundle = b
			s.mu.Unlock()
			s.Log.printf("signin: profile %s version %s loaded (sha256 %s), in memory", b.Profile.Client, b.Version, b.Sha256)
			u.Update(func(st *gui.State) {
				st.ApplyProfile(b.Profile)
				st.SignIn = gui.SignIn{Step: stepDone}
			})
			u.Phase(gui.PhaseDone)
			return nil
		case errors.Is(err, downloads.ErrNotApproved), errors.Is(err, downloads.ErrNoProfileLinked):
			u.Update(func(st *gui.State) { st.SignIn.Step, st.SignIn.Error = stepProfilWarten, "" })
			u.Phase(gui.PhaseWaiting)
		case errors.Is(err, downloads.ErrKeyRejected):
			// The key is no good: forget it, so "Nochmals versuchen" signs in
			// again; a pasted one leaves her on the paste field. jules-api's
			// 401 does not disable a minted key at jules-auth, so it is
			// dropped like any other: revoked, after the page says so.
			key, pasted := s.takeKey()
			step := stepBrowser
			if pasted {
				step = stepPaste
			}
			err := waitingAt(u, step, "anmelden.schluessel_fehler", "")
			s.drop(key, pasted, "jules-api rejected it")
			return err
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return err
		default:
			s.Log.printf("signin: profile: %v (asking again)", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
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
		// closes and a late answer cannot race the pasted key.
		s.begin(ctx)
		return true, waitingAt(u, stepPaste, "", "")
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
	ctx = s.begin(ctx)
	if !s.holdLive(ctx, key, "", true) {
		key.Wipe()
		return ctx.Err()
	}
	s.Log.printf("signin: key pasted (held in memory only)")
	return s.loadProfile(ctx, s.guard(ctx, u))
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
	} else {
		s.revoke(key, why)
	}
	key.Wipe()
}

// revokeTimeout bounds each revoke, so a drop never holds the page or the
// program's end for long.
const revokeTimeout = 10 * time.Second

// Close ends page 2's part of the run. A key still in memory was not stored
// by page 5a, before her consent or after it, so it is dropped: a minted key
// is revoked at jules-auth (flow.md page 2: she stopped, so nothing of it may
// stay valid), a pasted one is wiped.
func (s *SignIn) Close(consented bool) {
	s.mu.Lock()
	if s.stop != nil {
		s.stop()
	}
	s.mu.Unlock()
	key, pasted := s.takeKey()
	why := "she stopped before her consent"
	if consented {
		why = "she stopped before page 5a stored it"
	}
	s.drop(key, pasted, why)
}

// revoke disables a key this run minted (200 and 401 both mean gone).
func (s *SignIn) revoke(key *secret.Secret, why string) {
	ctx, cancel := context.WithTimeout(context.Background(), revokeTimeout)
	defer cancel()
	if err := s.Auth.Revoke(ctx, key); err != nil {
		s.Log.printf("signin: revoke failed (%s): %v", why, err)
		return
	}
	s.Log.printf("signin: key revoked (%s)", why)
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
