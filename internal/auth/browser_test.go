package auth

import (
	"context"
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

	"github.com/Jules-Solutions/jules-installer/internal/signin"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

const (
	testCode  = "one-time-code-0123456789abcdefghijklmnopqrstu"
	mintedKey = "dck_minted_by_the_exchange_0123456789"
)

// standIn is jules-auth's token route: it buys mintedKey with testCode and the verifier whose S256 challenge the browser
// carried, or gives the answer refuse writes. It keeps every address it is asked for.
type standIn struct {
	srv       *httptest.Server
	mu        sync.Mutex
	challenge string
	verifiers []string
	urls      []string
	agent     string
	refuse    func(http.ResponseWriter)
}

func newStandIn(t *testing.T, refuse func(http.ResponseWriter)) *standIn {
	s := &standIn{refuse: refuse}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.urls = append(s.urls, r.URL.String())
		if r.Method != http.MethodPost || r.URL.Path != "/api/auth/installer/token" {
			http.NotFound(w, r)
			return
		}
		var in struct{ Code, Verifier string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.verifiers = append(s.verifiers, in.Verifier)
		s.agent = r.UserAgent()
		if s.refuse != nil {
			s.refuse(w)
			return
		}
		if in.Code != testCode || signin.Challenge(in.Verifier) != s.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		_, _ = io.WriteString(w, `{"api_key":"`+mintedKey+`","user_id":"u"}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func refuseWith(status int, body, retryAfter string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

type flowResult struct {
	key string
	err error
}

// begin starts a sign-in against authURL and gives the address the browser was sent to, and the sign-in's end.
func begin(t *testing.T, authURL string) (*url.URL, <-chan flowResult) {
	t.Helper()
	opened := make(chan string, 1)
	old := OpenURL
	OpenURL = func(u string) error { opened <- u; return nil }
	t.Cleanup(func() { OpenURL = old })
	done := make(chan flowResult, 1)
	go func() {
		key, err := browserFlow(authURL)
		done <- flowResult{key, err}
	}()
	page, err := url.Parse(<-opened)
	if err != nil {
		t.Fatal(err)
	}
	return page, done
}

// back is the browser coming back to the installer with query; it gives the status and the page it shows.
func back(t *testing.T, page *url.URL, query url.Values) (int, string) {
	t.Helper()
	resp, err := http.Get(page.Query().Get("redirect_uri") + "?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func end(t *testing.T, done <-chan flowResult) flowResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("the sign-in does not end")
		return flowResult{}
	}
}

// clean fails when text holds the code, a verifier or the key.
func clean(t *testing.T, what, text string, s *standIn) {
	t.Helper()
	secrets := append([]string{testCode, mintedKey}, s.verifiers...)
	for _, x := range secrets {
		if x != "" && strings.Contains(text, x) {
			t.Errorf("%s holds a secret: %q", what, text)
		}
	}
}

// The browser is sent to /installer/authorize with an S256 challenge and a state, and back to 127.0.0.1. A wrong state
// gets 400 and the wait goes on; the right one brings the code, which buys the key. No address carries the key, and the
// last page tells her she can close it.
func TestBrowserFlow(t *testing.T) {
	s := newStandIn(t, nil)
	page, done := begin(t, s.srv.URL)
	q := page.Query()
	if page.Path != "/installer/authorize" || q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Get("state") == "" {
		t.Fatalf("the browser opens %s", page)
	}
	s.mu.Lock()
	s.challenge = q.Get("code_challenge")
	s.mu.Unlock()
	to, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || to.Scheme != "http" || to.Path != "/callback" {
		t.Fatalf("redirect_uri = %q, %v", q.Get("redirect_uri"), err)
	}
	if ip := net.ParseIP(to.Hostname()); ip == nil || !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("redirect_uri = %q; want 127.0.0.1", to)
	}

	for range 3 { // more than one, so that no answer blocks the next
		if code, _ := back(t, page, url.Values{"state": {"not-" + q.Get("state")}, "code": {"somebody-elses"}}); code != http.StatusBadRequest {
			t.Errorf("a wrong state: HTTP %d, want 400", code)
		}
	}
	select {
	case r := <-done:
		t.Fatalf("a wrong state ended the sign-in: %v", r.err)
	case <-time.After(100 * time.Millisecond):
	}

	code, body := back(t, page, url.Values{"state": {q.Get("state")}, "code": {testCode}})
	if code != http.StatusOK || !strings.Contains(body, "You can close this page and go back to the installer.") {
		t.Errorf("the last page: HTTP %d %q", code, body)
	}
	if r := end(t, done); r.err != nil || r.key != mintedKey {
		t.Fatalf("the sign-in ends with a key %v, %v", r.key == mintedKey, r.err)
	}
	if strings.Contains(page.String(), "api_key") {
		t.Errorf("the address asks for the key: %s", page)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.urls {
		clean(t, "an address", u, s)
	}
	if len(s.verifiers) != 1 || signin.Challenge(s.verifiers[0]) != s.challenge {
		t.Errorf("the exchange did not send the challenge's verifier")
	}
	if want := "jules-installer/" + version.Version; s.agent != want {
		t.Errorf("the exchange names itself %q, want %q", s.agent, want)
	}
}

// Every refusal reaches the screen as one plain sentence, without the code, the verifier or the key.
func TestBrowserFlowRefused(t *testing.T) {
	for _, tc := range []struct {
		name   string
		refuse func(http.ResponseWriter)
		denied bool // the browser comes back with error=access_denied
		gone   bool // no network
		want   string
	}{
		{"not approved", refuseWith(403, `{"error":"access_denied","error_description":"`+mintedKey+`"}`, ""), false, false, "Your account is not approved yet"},
		{"declined in the browser", nil, true, false, "Your account is not approved yet"},
		{"too many tries", refuseWith(429, `{"error":"slow_down"}`, "42"), false, false, "Too many sign-in tries. Wait 42 seconds"},
		{"switched off", refuseWith(503, `{"error":"temporarily_unavailable"}`, ""), false, false, "Signing in is switched off at the moment"},
		{"expired", refuseWith(400, `{"error":"invalid_grant"}`, ""), false, false, "This sign-in has expired"},
		{"no network", nil, false, true, "Jules.Solutions cannot be reached. Check your internet connection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStandIn(t, tc.refuse)
			page, done := begin(t, s.srv.URL)
			if tc.gone {
				s.srv.Close()
			}
			answer := url.Values{"state": {page.Query().Get("state")}, "code": {testCode}}
			if tc.denied {
				answer = url.Values{"state": {page.Query().Get("state")}, "error": {"access_denied"}, "error_description": {testCode}}
			}
			back(t, page, answer)
			r := end(t, done)
			if r.err == nil || r.key != "" {
				t.Fatalf("the sign-in ends with a key %v, %v", r.key != "", r.err)
			}
			msg := r.err.Error()
			if !strings.HasPrefix(msg, tc.want) || strings.Count(msg, ". ") > 1 || strings.Contains(msg, "\n") {
				t.Errorf("the screen says %q; want one plain sentence starting %q", msg, tc.want)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			clean(t, "the error", msg, s)
		})
	}
}

// Every way a network can be missing gives the sentence about the connection, as signin's errors carry it.
func TestNoNetwork(t *testing.T) {
	for name, err := range map[string]error{
		"no name":   &net.DNSError{Err: "no such host", Name: "auth.example.test", IsNotFound: true},
		"no route":  &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")},
		"no answer": context.DeadlineExceeded,
	} {
		if got := plain(fmt.Errorf("signin: /api/auth/installer/token: %w", err)).Error(); !strings.HasPrefix(got, "Jules.Solutions cannot be reached.") {
			t.Errorf("%s: the screen says %q", name, got)
		}
	}
	if got := plain(errors.New("anything else")).Error(); strings.Contains(got, "connection") {
		t.Errorf("another error: the screen says %q", got)
	}
}
