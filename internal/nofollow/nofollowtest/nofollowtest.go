// Package nofollowtest serves the redirect tests of the clients that carry her
// key: a server on another host name that records everything that reaches it,
// and a handler that redirects there.
package nofollowtest

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Statuses are the redirects net/http follows. On 301, 302 and 303 it sends the
// headers again (a POST becomes a GET without its body); on 307 and 308 it also
// keeps the method and sends the body again.
var Statuses = []int{
	http.StatusMovedPermanently,
	http.StatusFound,
	http.StatusSeeOther,
	http.StatusTemporaryRedirect,
	http.StatusPermanentRedirect,
}

// Request is one request that reached Elsewhere.
type Request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
}

// Elsewhere is the target of the redirects. It listens on 127.0.0.1, as
// httptest.NewServer does, and is addressed as localhost: another host to
// net/http, which copies X-API-Key there all the same. It records every
// request and answers with the handler it was made with; a test makes that the
// real route's success, so a client that followed would read the redirect as
// success.
type Elsewhere struct {
	URL string // http://localhost:<port>

	mu   sync.Mutex
	reqs []Request
}

// NewElsewhere starts an Elsewhere for the test; it stops when the test ends.
// A nil answer answers 200 with no body.
func NewElsewhere(t testing.TB, answer http.HandlerFunc) *Elsewhere {
	t.Helper()
	e := &Elsewhere{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.reqs = append(e.reqs, Request{Method: r.Method, URL: r.URL.String(), Header: r.Header.Clone(), Body: body})
		e.mu.Unlock()
		if answer != nil {
			answer(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	e.URL = "http://localhost:" + port
	return e
}

// Requests returns every request that reached Elsewhere, in order.
func (e *Elsewhere) Requests() []Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Request(nil), e.reqs...)
}

// Carried reports whether s reached Elsewhere in any request: in its URL, a
// header value or its body.
func (e *Elsewhere) Carried(s string) bool {
	for _, r := range e.Requests() {
		if strings.Contains(r.URL, s) || strings.Contains(string(r.Body), s) {
			return true
		}
		for _, vs := range r.Header {
			for _, v := range vs {
				if strings.Contains(v, s) {
					return true
				}
			}
		}
	}
	return false
}

// Marker stands in the query of every Location that Redirect sends, for what
// may be there: an error a user or a log gets never holds it.
const Marker = "code_test_in_a_location"

// Redirect answers every request with status and a Location on target, the
// request's path and query appended, and Marker.
func Redirect(status int, target string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sep := "?"
		if r.URL.RawQuery != "" {
			sep = "&"
		}
		w.Header().Set("Location", strings.TrimRight(target, "/")+r.URL.RequestURI()+sep+"code="+Marker)
		w.WriteHeader(status)
	}
}
