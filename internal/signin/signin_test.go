package signin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// fakeAuth is jules-auth's installer routes as contracts section 4 states
// them (revision 4.1, with bc53172): loopback http redirect_uri only, one-time
// codes, a malformed request that does not burn the code, a wrong verifier
// that does, and the revoke route.
type fakeAuth struct {
	mu      sync.Mutex
	codes   map[string]*grant
	minted  map[string]bool // key -> enabled
	urls    []string        // every request URL, to prove no key travels in one
	deny    bool            // the browser comes back with error=access_denied
	tokenAs *forced         // forces the token route's answer
	revokAs *forced
	tokens  int
}

type grant struct {
	challenge string
	expires   time.Time
	used      bool
}

type forced struct {
	status     int
	code       string
	retryAfter string
}

func newFakeAuth(t *testing.T) (*fakeAuth, *httptest.Server) {
	f := &fakeAuth{codes: map[string]*grant{}, minted: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func rnd(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeErr(w http.ResponseWriter, status int, code, retryAfter string) {
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": "fake " + code})
}

func (f *fakeAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, r.URL.String())
	switch r.URL.Path {
	case "/installer/authorize":
		q := r.URL.Query()
		ru, err := url.Parse(q.Get("redirect_uri"))
		if err != nil || ru.Scheme != "http" || (ru.Hostname() != "127.0.0.1" && ru.Hostname() != "localhost") {
			writeErr(w, 400, "invalid_request", "")
			return
		}
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			writeErr(w, 400, "invalid_request", "")
			return
		}
		back := url.Values{"state": {q.Get("state")}}
		if f.deny {
			back.Set("error", "access_denied")
		} else {
			code := rnd(16)
			f.codes[code] = &grant{challenge: q.Get("code_challenge"), expires: time.Now().Add(60 * time.Second)}
			back.Set("code", code)
		}
		http.Redirect(w, r, ru.String()+"?"+back.Encode(), http.StatusFound)
	case "/api/auth/installer/token":
		f.tokens++
		if fa := f.tokenAs; fa != nil {
			writeErr(w, fa.status, fa.code, fa.retryAfter)
			return
		}
		var in struct{ Code, Verifier string }
		body, _ := io.ReadAll(r.Body)
		if json.Unmarshal(body, &in) != nil || in.Code == "" || !verifierRE.MatchString(in.Verifier) {
			writeErr(w, 400, "invalid_request", "") // malformed: the code is NOT burned
			return
		}
		g := f.codes[in.Code]
		if g == nil || g.used || time.Now().After(g.expires) {
			writeErr(w, 400, "invalid_grant", "")
			return
		}
		g.used = true // every well-formed attempt burns the code
		if Challenge(in.Verifier) != g.challenge {
			writeErr(w, 400, "invalid_grant", "")
			return
		}
		key := "dck_" + rnd(24)
		f.minted[key] = true
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"api_key": key, "user_id": "user-anna"})
	case "/api/auth/installer/revoke":
		if fa := f.revokAs; fa != nil {
			writeErr(w, fa.status, fa.code, fa.retryAfter)
			return
		}
		k := r.Header.Get("X-API-Key")
		if k == "dck_dashboard_key" {
			writeErr(w, 403, "access_denied", "")
			return
		}
		if !f.minted[k] {
			writeErr(w, 401, "invalid_token", "")
			return
		}
		f.minted[k] = false
		_ = json.NewEncoder(w).Encode(map[string]bool{"revoked": true})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeAuth) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.urls...)
}

func client(srv *httptest.Server) *Client {
	return &Client{AuthURL: srv.URL + "/", UserAgent: "jules-installer/test", Page: func(ok bool) string {
		if ok {
			return "Du bist angemeldet. Du kannst dieses Fenster schliessen."
		}
		return "Das hat nicht geklappt. Geh zurück zum Programm."
	}}
}

// browser follows the authorize redirect to the loopback callback, as her
// browser does, and returns the callback page.
func browser(t *testing.T, u string) (int, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

// The whole handoff: authorize, callback with a code, exchange for the key,
// revoke. The key is never in a URL.
func TestHandoffEndToEnd(t *testing.T) {
	fa, srv := newFakeAuth(t)
	c := client(srv)
	f, err := c.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	status, page := browser(t, f.URL)
	if status != 200 || !strings.Contains(page, "Du bist angemeldet") {
		t.Fatalf("callback page = %d %q", status, page)
	}
	code, err := f.Wait(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	key, user, err := c.Exchange(ctx(t), f, code)
	if err != nil {
		t.Fatal(err)
	}
	if user != "user-anna" || !strings.HasPrefix(string(key.Bytes()), "dck_") || !fa.minted[string(key.Bytes())] {
		t.Fatalf("exchange gave user %q and a key the server did not mint", user)
	}
	if s := fmt.Sprint(key); s != "<secret>" {
		t.Errorf("the key prints as %q", s)
	}
	for _, u := range fa.seen() {
		if strings.Contains(u, string(key.Bytes())) {
			t.Errorf("the key travelled in a URL: %s", u)
		}
	}
	if err := c.Revoke(ctx(t), key); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if fa.minted[string(key.Bytes())] {
		t.Error("the key is still enabled after revoke")
	}
	// A second revoke lands on 401, which also means "gone".
	if err := c.Revoke(ctx(t), key); err != nil {
		t.Errorf("second revoke: %v", err)
	}
}

func TestAuthorizeURL(t *testing.T) {
	_, srv := newFakeAuth(t)
	f, err := client(srv).Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u, err := url.Parse(f.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Path != "/installer/authorize" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != Challenge(f.verifier) || q.Get("state") != f.state {
		t.Errorf("authorize URL = %s", f.URL)
	}
	ru, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || ru.Scheme != "http" || ru.Hostname() != "127.0.0.1" || ru.Path != "/callback" {
		t.Errorf("redirect_uri = %q, want http://127.0.0.1:<port>/callback", q.Get("redirect_uri"))
	}
	if ip := net.ParseIP(ru.Hostname()); ip == nil || !ip.IsLoopback() {
		t.Errorf("the callback listens on %q, not loopback", ru.Hostname())
	}
	if !verifierRE.MatchString(f.verifier) || strings.Contains(f.URL, f.verifier) {
		t.Error("the verifier is malformed or in the URL")
	}
}

// Another page hitting the callback with a wrong state is refused and does not
// end her sign-in; the real redirect still completes it.
func TestCallbackIgnoresWrongState(t *testing.T) {
	_, srv := newFakeAuth(t)
	f, err := client(srv).Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	status, _ := browser(t, f.Redirect+"?code=stolen&state=wrong")
	if status != http.StatusBadRequest {
		t.Errorf("wrong state answered %d, want 400", status)
	}
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := f.Wait(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a wrong state ended the flow: %v", err)
	}
	browser(t, f.URL)
	if code, err := f.Wait(ctx(t)); err != nil || code == "" || code == "stolen" {
		t.Fatalf("Wait = %q, %v", code, err)
	}
}

func TestCallbackAccessDenied(t *testing.T) {
	fa, srv := newFakeAuth(t)
	fa.deny = true
	f, err := client(srv).Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, page := browser(t, f.URL)
	if !strings.Contains(page, "nicht geklappt") {
		t.Errorf("page = %q", page)
	}
	if _, err := f.Wait(ctx(t)); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("err = %v, want ErrAccessDenied", err)
	}
}

// A code works once: a second exchange (a replay) is invalid_grant.
func TestCodeIsOneTime(t *testing.T) {
	_, srv := newFakeAuth(t)
	c := client(srv)
	f, err := c.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	browser(t, f.URL)
	code, err := f.Wait(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Exchange(ctx(t), f, code); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Exchange(ctx(t), f, code); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("replay: err = %v, want ErrInvalidGrant", err)
	}
}

// Another verifier than the flow's own fails, and the server burns the code.
func TestWrongVerifierBurnsCode(t *testing.T) {
	_, srv := newFakeAuth(t)
	c := client(srv)
	f, err := c.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	browser(t, f.URL)
	code, _ := f.Wait(ctx(t))
	orig := f.verifier
	f.verifier, _ = NewVerifier()
	if _, _, err := c.Exchange(ctx(t), f, code); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("wrong verifier: err = %v", err)
	}
	f.verifier = orig
	if _, _, err := c.Exchange(ctx(t), f, code); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("after a wrong verifier the code must be burned: err = %v", err)
	}
}

// The client never sends a malformed verifier (the server's invalid_request).
func TestExchangeRefusesBadVerifier(t *testing.T) {
	fa, srv := newFakeAuth(t)
	c := client(srv)
	f := &Flow{verifier: "too-short"}
	if _, _, err := c.Exchange(ctx(t), f, "somecode"); err == nil {
		t.Fatal("want refusal")
	}
	if fa.tokens != 0 {
		t.Error("a malformed verifier was sent")
	}
}

// Each refusal of the token route maps to its sentinel; 429 carries Retry-After.
func TestExchangeRefusals(t *testing.T) {
	for _, tc := range []struct {
		forced forced
		want   error
		retry  time.Duration
	}{
		{forced{403, "access_denied", ""}, ErrAccessDenied, 0},
		{forced{503, "temporarily_unavailable", ""}, ErrUnavailable, 0},
		{forced{429, "slow_down", "7"}, ErrSlowDown, 7 * time.Second},
		{forced{429, "", "3"}, ErrSlowDown, 3 * time.Second},
		{forced{400, "invalid_request", ""}, ErrInvalidRequest, 0},
	} {
		fa, srv := newFakeAuth(t)
		fa.tokenAs = &tc.forced
		f := &Flow{}
		f.verifier, _ = NewVerifier()
		_, _, err := client(srv).Exchange(ctx(t), f, "code")
		if !errors.Is(err, tc.want) || RetryAfter(err) != tc.retry {
			t.Errorf("HTTP %d %s: err = %v, retry %s; want %v, %s", tc.forced.status, tc.forced.code, err, RetryAfter(err), tc.want, tc.retry)
		}
	}
	// An answer that is not the contract's JSON is an error naming the status.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, "<html>bad gateway</html>")
	}))
	defer srv.Close()
	f := &Flow{}
	f.verifier, _ = NewVerifier()
	_, _, err := client(srv).Exchange(ctx(t), f, "code")
	var e *Error
	if !errors.As(err, &e) || e.Status != 502 {
		t.Errorf("502: err = %v", err)
	}
}

func TestKeyFromRefuses(t *testing.T) {
	for _, raw := range []string{`""`, `"dck_a\"b"`, `"dck_a\\u0041"`, `"dck a"`, `123`, `null`, `"` + strings.Repeat("a", 513) + `"`} {
		if _, err := keyFrom(json.RawMessage(raw)); err == nil {
			t.Errorf("keyFrom(%s): want refusal", raw)
		}
	}
	k, err := keyFrom(json.RawMessage(`"dck_abc123"`))
	if err != nil || string(k.Bytes()) != "dck_abc123" {
		t.Errorf("keyFrom permit = %v", err)
	}
}

func TestRevokeRefusals(t *testing.T) {
	fa, srv := newFakeAuth(t)
	c := client(srv)
	if err := c.Revoke(ctx(t), secretOf("dck_dashboard_key")); !errors.Is(err, ErrNotInstallerKey) {
		t.Errorf("403: err = %v, want ErrNotInstallerKey", err)
	}
	fa.revokAs = &forced{429, "slow_down", "5"}
	err := c.Revoke(ctx(t), secretOf("dck_x"))
	if !errors.Is(err, ErrSlowDown) || RetryAfter(err) != 5*time.Second {
		t.Errorf("429: err = %v", err)
	}
	fa.revokAs = &forced{500, "", ""}
	if err := c.Revoke(ctx(t), secretOf("dck_x")); err == nil {
		t.Error("500: want an error (the page then says where to delete the key)")
	}
}

// PKCE S256 against an independent implementation: the pair below was
// computed with Python's hashlib and base64 (30 Nov, gi-ui-1), not with this
// code.
func TestChallengeMatchesIndependentImplementation(t *testing.T) {
	const v = "dBjftJeZ4CVP-mJ92K9qXMdXNr0AZ3fF6zW1oRyX2OQ"
	if got, want := Challenge(v), "35CGJL9dwTXlV1fsHtHXUcO0mH4WS8cMsAoqy0zpqiQ"; got != want {
		t.Errorf("Challenge = %s, want %s", got, want)
	}
	for i := 0; i < 50; i++ {
		v, err := NewVerifier()
		if err != nil || !verifierRE.MatchString(v) || len(v) != 43 {
			t.Fatalf("NewVerifier = %q, %v", v, err)
		}
	}
}

func secretOf(s string) *secret.Secret { return secret.New([]byte(s)) }
