package nofollow_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow/nofollowtest"
)

const key = "dck_test_nofollow_key"

// send POSTs a body holding the key, with the key in X-API-Key, as the
// installer's clients do.
func send(c *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"key":"`+key+`"}`))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	return resp, err
}

// The control: the sensor sees a key that follows a redirect. A client with
// net/http's own policy carries X-API-Key, and on 307 and 308 the body, to
// Elsewhere (the #12 review's probe P2). Were this ever false, the tests that
// assert "nothing reached Elsewhere" would prove nothing.
func TestTheDefaultPolicyCarriesTheKey(t *testing.T) {
	for _, status := range nofollowtest.Statuses {
		el := nofollowtest.NewElsewhere(t, nil)
		srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
		t.Cleanup(srv.Close)
		resp, err := send(&http.Client{Timeout: 10 * time.Second}, srv.URL+"/api/x")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%d: the default client: %v", status, err)
		}
		reqs := el.Requests()
		if len(reqs) != 1 || reqs[0].Header.Get("X-API-Key") != key {
			t.Errorf("%d: Elsewhere saw %d requests, X-API-Key %v; want the key there", status, len(reqs), reqs)
		}
		bodyFollows := status == http.StatusTemporaryRedirect || status == http.StatusPermanentRedirect
		if len(reqs) == 1 && strings.Contains(string(reqs[0].Body), key) != bodyFollows {
			t.Errorf("%d: body %q at Elsewhere; net/http sends it again on 307 and 308 only", status, reqs[0].Body)
		}
	}
}

// Every redirect is refused: another host, and the same host (a slash
// redirect, or one to plain http, is refused as well; the platform's routes
// never redirect). Nothing reaches the target and the call fails with
// ErrRedirect, which names the status and the host.
func TestEveryRedirectIsRefused(t *testing.T) {
	for _, status := range nofollowtest.Statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			el := nofollowtest.NewElsewhere(t, nil)
			srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
			t.Cleanup(srv.Close)
			_, err := send(nofollow.Client(nil, 10*time.Second), srv.URL+"/api/x")
			if !errors.Is(err, nofollow.ErrRedirect) {
				t.Fatalf("err = %v, want ErrRedirect", err)
			}
			if want := "HTTP " + strconv.Itoa(status) + " to localhost:"; !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to name %q", err, want)
			}
			if n := len(el.Requests()); n != 0 || el.Carried(key) {
				t.Errorf("%d requests reached Elsewhere, key carried %v", n, el.Carried(key))
			}

			var same atomic.Int32
			self := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/moved" {
					same.Add(1)
					return
				}
				w.Header().Set("Location", "/moved")
				w.WriteHeader(status)
			}))
			t.Cleanup(self.Close)
			if _, err := send(nofollow.Client(nil, 10*time.Second), self.URL+"/api/x"); !errors.Is(err, nofollow.ErrRedirect) || same.Load() != 0 {
				t.Errorf("same host: err = %v, %d requests at the target", err, same.Load())
			}
		})
	}
}

// What a caller hands on names no URL: not the redirect's target, and not the
// request's own, which net/http puts into the error of any call that fails.
// The cause stays, and an error from elsewhere is not touched.
func TestWithoutURL(t *testing.T) {
	const code = "code_test_in_the_request"
	el := nofollowtest.NewElsewhere(t, nil)
	answer := func(h http.HandlerFunc) string {
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	gone := httptest.NewServer(nil)
	gone.Close()
	malformed := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", el.URL+"/%zz?code="+nofollowtest.Marker)
		w.WriteHeader(http.StatusFound)
	}
	for name, x := range map[string]struct {
		url      string
		redirect bool
		says     string
	}{
		"a redirect":            {answer(nofollowtest.Redirect(http.StatusFound, el.URL)), true, "HTTP 302 to localhost:"},
		"a target that is none": {answer(malformed), true, "not a URL"},
		"nobody answers":        {gone.URL, false, "dial tcp"},
	} {
		_, raw := send(nofollow.Client(nil, 10*time.Second), x.url+"/api/x?code="+code)
		if raw == nil {
			t.Fatalf("%s: no error", name)
		}
		if s := raw.Error(); !strings.Contains(s, code) && !strings.Contains(s, nofollowtest.Marker) {
			t.Fatalf("%s: net/http's own error names no URL, so this test shows nothing: %s", name, s)
		}
		err := nofollow.WithoutURL(raw)
		if errors.Is(err, nofollow.ErrRedirect) != x.redirect || !strings.Contains(err.Error(), x.says) {
			t.Errorf("%s: %v; want ErrRedirect %v and %q", name, err, x.redirect, x.says)
		}
		for _, no := range []string{code, nofollowtest.Marker, "/api/x", "/%zz"} {
			if strings.Contains(err.Error(), no) {
				t.Errorf("%s: the error names %s: %v", name, no, err)
			}
		}
	}
	if n := len(el.Requests()); n != 0 {
		t.Errorf("%d requests reached Elsewhere", n)
	}
	for _, err := range []error{nil, io.EOF, nofollow.ErrRedirect} {
		if got := nofollow.WithoutURL(err); got != err {
			t.Errorf("WithoutURL(%v) = %v", err, got)
		}
	}
}

// The permit: an answer that is not a redirect comes back as it is, through
// the default client and through a caller's.
func TestDirectAnswersPass(t *testing.T) {
	var seen atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("X-API-Key"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	for name, c := range map[string]*http.Client{
		"default": nofollow.Client(nil, 10*time.Second),
		"caller":  nofollow.Client(&http.Client{Timeout: 10 * time.Second}, 0),
	} {
		seen.Store("")
		resp, err := send(c, srv.URL+"/api/x")
		if err != nil || resp.StatusCode != http.StatusUnauthorized || seen.Load() != key {
			t.Errorf("%s: resp %v, err %v, key at the server %q", name, resp, err, seen.Load())
		}
	}
}

// A caller's client is copied, never changed: the copy refuses, the caller's
// own client keeps following for its other requests, and the copy keeps its
// transport and timeout.
func TestCallersClientIsCopied(t *testing.T) {
	follow := func(*http.Request, []*http.Request) error { return nil }
	tr := &http.Transport{}
	t.Cleanup(tr.CloseIdleConnections)
	for name, base := range map[string]*http.Client{
		"net/http's policy": {Timeout: 7 * time.Second, Transport: tr},
		"its own policy":    {Timeout: 7 * time.Second, Transport: tr, CheckRedirect: follow},
	} {
		el := nofollowtest.NewElsewhere(t, nil)
		srv := httptest.NewServer(nofollowtest.Redirect(http.StatusTemporaryRedirect, el.URL))
		t.Cleanup(srv.Close)
		c := nofollow.Client(base, time.Second)
		if c == base || c.Timeout != 7*time.Second || c.Transport != tr {
			t.Errorf("%s: the copy: same %v, timeout %s, transport kept %v", name, c == base, c.Timeout, c.Transport == tr)
		}
		if _, err := send(c, srv.URL+"/api/x"); !errors.Is(err, nofollow.ErrRedirect) || len(el.Requests()) != 0 {
			t.Errorf("%s: through the copy: err %v, %d requests at Elsewhere", name, err, len(el.Requests()))
		}
		if _, err := send(base, srv.URL+"/api/x"); err != nil || len(el.Requests()) != 1 {
			t.Errorf("%s: the caller's own client was changed: err %v, %d requests at Elsewhere, want it to follow", name, err, len(el.Requests()))
		}
	}
}
