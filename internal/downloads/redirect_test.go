package downloads

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow/nofollowtest"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// redirected is a jules-api that answers the profile route with status and a
// Location on Elsewhere, which serves a valid bundle: a client that followed
// would load it.
func redirected(t *testing.T, status int) (*Client, *nofollowtest.Elsewhere) {
	z := zipOf(t, map[string]string{"profile.json": neutralProfile})
	el := nofollowtest.NewElsewhere(t, serveZip(z, sha(z)))
	srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
	t.Cleanup(srv.Close)
	return &Client{APIURL: srv.URL + "/", UserAgent: "jules-installer/test"}, el
}

// The #12 review's finding 3 (its probe P2): jules-api's profile route never
// redirects, so a redirect is refused and her X-API-Key reaches nothing but
// the URL the client addressed.
func TestProfileRedirectsCarryNothing(t *testing.T) {
	for _, status := range nofollowtest.Statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			c, el := redirected(t, status)
			b, err := c.Profile(ctx(t), secret.New([]byte(key)))
			if !errors.Is(err, nofollow.ErrRedirect) || b != nil {
				t.Errorf("bundle %v, err %v; want ErrRedirect and no bundle", b, err)
			}
			if strings.Contains(fmt.Sprint(err), nofollowtest.Marker) {
				t.Errorf("the error names the redirect's target: %v", err)
			}
			if n := len(el.Requests()); n != 0 || el.Carried(key) {
				t.Errorf("%d requests reached Elsewhere, key carried %v", n, el.Carried(key))
			}
		})
	}
}

// A client the caller passes in is used through a copy that refuses
// redirects as well, whatever its own policy; the caller's client is not
// changed (it still follows when used on its own).
func TestProfileRedirectsRefusedOnTheCallersClient(t *testing.T) {
	follow := func(*http.Request, []*http.Request) error { return nil }
	for name, injected := range map[string]*http.Client{
		"net/http's policy": {Timeout: 10 * time.Second},
		"its own policy":    {Timeout: 10 * time.Second, CheckRedirect: follow},
	} {
		c, el := redirected(t, http.StatusFound)
		c.HTTP = injected
		if b, err := c.Profile(ctx(t), secret.New([]byte(key))); !errors.Is(err, nofollow.ErrRedirect) || b != nil {
			t.Errorf("%s: bundle %v, err %v; want ErrRedirect", name, b, err)
		}
		if n := len(el.Requests()); n != 0 || el.Carried(key) {
			t.Errorf("%s: %d requests reached Elsewhere, key carried %v", name, n, el.Carried(key))
		}
		resp, err := injected.Get(c.APIURL + "api/vault/profile")
		if err != nil {
			t.Fatalf("%s: the caller's own client: %v", name, err)
		}
		resp.Body.Close()
		if n := len(el.Requests()); n != 1 {
			t.Errorf("%s: the caller's own client was changed: %d requests at Elsewhere, want it to follow", name, n)
		}
	}
}
