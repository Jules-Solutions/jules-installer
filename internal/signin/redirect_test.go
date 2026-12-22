package signin

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow/nofollowtest"
)

// minted is what Elsewhere answers the exchange: the token route's success,
// so a client that followed would take it for her key.
func minted(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"api_key":"dck_test_minted_elsewhere","user_id":"u_elsewhere"}`)
}

// redirected is a jules-auth that answers every route with status and a
// Location on Elsewhere.
func redirected(t *testing.T, status int) (*Client, *nofollowtest.Elsewhere) {
	el := nofollowtest.NewElsewhere(t, minted)
	srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
	t.Cleanup(srv.Close)
	return client(srv), el
}

// The #12 review's finding 3: jules-auth's routes never redirect, so a
// redirect is refused. Nothing reaches its target: not the revoke's
// X-API-Key, not the exchange's code and verifier (which mint her key), and
// no request at all. Elsewhere answers both routes' success, so a client that
// followed would read the redirect as success.
func TestRedirectsCarryNothing(t *testing.T) {
	const key = "dck_test_revoke_redirect_key"
	const code = "code_test_redirect"
	for _, status := range nofollowtest.Statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			c, el := redirected(t, status)
			err := c.Revoke(ctx(t), secretOf(key))
			if !errors.Is(err, nofollow.ErrRedirect) {
				t.Errorf("revoke: err = %v, want ErrRedirect", err)
			}
			if strings.Contains(fmt.Sprint(err), nofollowtest.Marker) {
				t.Errorf("the error names the redirect's target: %v", err)
			}
			verifier, err := NewVerifier()
			if err != nil {
				t.Fatal(err)
			}
			got, user, err := c.Exchange(ctx(t), &Flow{verifier: verifier}, code)
			if !errors.Is(err, nofollow.ErrRedirect) || got != nil || user != "" {
				t.Errorf("exchange: key %v, user %q, err %v; want ErrRedirect and no key", got, user, err)
			}
			if strings.Contains(fmt.Sprint(err), nofollowtest.Marker) {
				t.Errorf("the error names the redirect's target: %v", err)
			}
			if n := len(el.Requests()); n != 0 || el.Carried(key) || el.Carried(code) || el.Carried(verifier) {
				t.Errorf("%d requests reached Elsewhere; key %v, code %v, verifier %v", n, el.Carried(key), el.Carried(code), el.Carried(verifier))
			}
		})
	}
}

// A client the caller passes in is used through a copy that refuses
// redirects as well, whatever its own policy; the caller's client is not
// changed (it still follows when used on its own).
func TestRedirectsRefusedOnTheCallersClient(t *testing.T) {
	const key = "dck_test_injected_redirect_key"
	follow := func(*http.Request, []*http.Request) error { return nil }
	for name, injected := range map[string]*http.Client{
		"net/http's policy": {Timeout: 10 * time.Second},
		"its own policy":    {Timeout: 10 * time.Second, CheckRedirect: follow},
	} {
		c, el := redirected(t, http.StatusTemporaryRedirect)
		c.HTTP = injected
		if err := c.Revoke(ctx(t), secretOf(key)); !errors.Is(err, nofollow.ErrRedirect) {
			t.Errorf("%s: revoke: err = %v, want ErrRedirect", name, err)
		}
		if n := len(el.Requests()); n != 0 || el.Carried(key) {
			t.Errorf("%s: %d requests reached Elsewhere, key carried %v", name, n, el.Carried(key))
		}
		resp, err := injected.Post(c.endpoint("/probe"), "application/json", nil)
		if err != nil {
			t.Fatalf("%s: the caller's own client: %v", name, err)
		}
		resp.Body.Close()
		if n := len(el.Requests()); n != 1 {
			t.Errorf("%s: the caller's own client was changed: %d requests at Elsewhere, want it to follow", name, n)
		}
	}
}
