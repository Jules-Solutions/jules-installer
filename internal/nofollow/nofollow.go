// Package nofollow builds the HTTP client of every request that carries her
// platform key, or the one-time code and verifier that mint one: a client that
// never follows a redirect.
//
// net/http follows up to ten redirects. It copies every request header to the
// new target except Authorization, WWW-Authenticate, Cookie and their proxy
// kin, whatever the target's host and scheme, and on 307 and 308 it sends the
// body again. X-API-Key, or a JSON body holding a key or a code, would go
// wherever a Location points: another host, or plain http (the #12 review's
// finding 3). The platform's routes never redirect (guided-installer contracts,
// sections 3 and 4), so a redirect is refused: the request reaches the URL the
// code addressed and nothing else, and the call fails with ErrRedirect.
package nofollow

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrRedirect is the error of a call that was answered with a redirect. The
// redirect was not followed: nothing was sent to its target.
var ErrRedirect = errors.New("nofollow: redirect refused, a request that carries a key never follows one")

// Client returns the client to send such a request with.
//
// A nil base gives a new client with the given timeout. Otherwise base is
// copied, its transport, cookie jar and timeout kept, and the copy refuses
// every redirect, whatever base's own CheckRedirect says. base itself is never
// changed: a client a caller passes in keeps its own policy for its other
// requests.
func Client(base *http.Client, timeout time.Duration) *http.Client {
	c := http.Client{Timeout: timeout}
	if base != nil {
		c = *base
	}
	c.CheckRedirect = refuse
	return &c
}

// refuse is the CheckRedirect of every client Client builds. req is the
// request the redirect asks for, which is never sent. The error names the
// redirect's status and its target's host only: a Location's path and query
// may carry anything. net/http puts the whole Location beside it again; every
// caller takes that off with WithoutURL.
func refuse(req *http.Request, _ []*http.Request) error {
	status := 0
	if req.Response != nil {
		status = req.Response.StatusCode
	}
	return fmt.Errorf("%w (HTTP %d to %s)", ErrRedirect, status, req.URL.Host)
}

// WithoutURL returns the error of a call with one of these clients without the
// URL that net/http wraps around it. That URL is the request's own, or for a
// refused redirect the raw Location, path and query included: in the device
// flow both carry the live code, and an error's text reaches the screen and
// the log. The cause stays, for errors.Is and for the reader.
func WithoutURL(err error) error {
	var ue *url.Error
	for errors.As(err, &ue) {
		err = ue.Err
	}
	// A Location that is no URL never gets as far as refuse, and net/http
	// quotes it in the cause itself.
	if ue != nil && err != nil && strings.Contains(err.Error(), "Location header") {
		return fmt.Errorf("%w (its target is not a URL)", ErrRedirect)
	}
	return err
}
