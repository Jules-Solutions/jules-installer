package signin

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// Client talks to jules-auth's installer routes.
type Client struct {
	AuthURL string // https://auth.jules.solutions
	// HTTP nil: a client with a 20 s timeout. Either way the requests go
	// through a copy that never follows a redirect (internal/nofollow): the
	// revoke carries her key, the exchange the code and verifier that mint it.
	HTTP      *http.Client
	UserAgent string // jules-installer/<version>
	// Page is the text her browser shows after the callback, from the
	// catalog in her form of address; ok is false when the sign-in failed.
	// Nil shows an empty page.
	Page func(ok bool) string
}

// maxBody bounds every answer read from jules-auth.
const maxBody = 64 << 10

func (c *Client) httpClient() *http.Client { return nofollow.Client(c.HTTP, 20*time.Second) }

func (c *Client) endpoint(path string) string { return strings.TrimRight(c.AuthURL, "/") + path }

// Flow is one sign-in: the loopback listener waiting for the browser.
type Flow struct {
	// URL is the authorize URL to open in her browser (it carries the state
	// and the challenge, never a key). Open it again for "Anmeldung erneut
	// öffnen": the same state, so the pending exchange still completes.
	URL string
	// Redirect is the redirect_uri: http on 127.0.0.1, the loopback form
	// jules-auth accepts (127.0.0.1, not localhost, which a browser may
	// resolve to ::1 where nothing listens).
	Redirect string

	verifier string
	state    string
	srv      *http.Server
	done     chan result
}

type result struct {
	code string
	err  error
}

// Begin opens the loopback listener on 127.0.0.1 and builds the authorize URL.
// Close the flow when done.
func (c *Client) Begin() (*Flow, error) {
	verifier, err := NewVerifier()
	if err != nil {
		return nil, err
	}
	state, err := newState()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("signin: no loopback port for the callback: %w", err)
	}
	f := &Flow{
		Redirect: fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port),
		verifier: verifier,
		state:    state,
		done:     make(chan result, 1),
	}
	q := url.Values{
		"redirect_uri":          {f.Redirect},
		"state":                 {state},
		"code_challenge":        {Challenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	f.URL = c.endpoint("/installer/authorize") + "?" + q.Encode()
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", f.callback(c.Page))
	f.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

// callback takes the browser's redirect. A request with the wrong state is
// answered 400 and ignored, so another page cannot end her sign-in; the first
// request with the right state ends it, with a code or her browser's error.
func (f *Flow) callback(page func(bool) string) http.HandlerFunc {
	var once sync.Once
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.state)) != 1 {
			writePage(w, http.StatusBadRequest, page, false)
			return
		}
		res := result{code: q.Get("code")}
		if e := q.Get("error"); e != "" {
			res = result{err: browserError(e, q.Get("error_description"))}
		} else if res.code == "" {
			writePage(w, http.StatusBadRequest, page, false)
			return
		}
		once.Do(func() { f.done <- res })
		writePage(w, http.StatusOK, page, res.err == nil)
	}
}

func browserError(code, desc string) error {
	e := &Error{Op: "authorize", Code: code, Description: desc, sentinel: byCode[code]}
	if e.sentinel == nil {
		e.sentinel = ErrAccessDenied
	}
	return e
}

func writePage(w http.ResponseWriter, status int, page func(bool) string, ok bool) {
	text := ""
	if page != nil {
		text = page(ok)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="de-CH"><meta charset="utf-8"><body style="background:#121513;color:#EEEADE;font:18px/1.5 system-ui;display:grid;place-items:center;height:100vh;margin:0"><p>%s</p></body></html>`, html.EscapeString(text))
}

// Wait blocks until her browser comes back with a code (or an error) or ctx ends.
func (f *Flow) Wait(ctx context.Context) (string, error) {
	select {
	case r := <-f.done:
		return r.code, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Close stops the loopback listener.
func (f *Flow) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = f.srv.Shutdown(ctx)
}

// Exchange posts the code and the flow's verifier and returns her key and her
// user id. The key never exists as a Go string in this package; the answer's
// buffers are wiped.
func (c *Client) Exchange(ctx context.Context, f *Flow, code string) (*secret.Secret, string, error) {
	if !verifierRE.MatchString(f.verifier) || code == "" {
		return nil, "", errors.New("signin: no code or no valid verifier to exchange")
	}
	body, err := json.Marshal(map[string]string{"code": code, "verifier": f.verifier})
	if err != nil {
		return nil, "", err
	}
	resp, raw, err := c.post(ctx, "/api/auth/installer/token", body, nil)
	defer secret.Zero(raw)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", refused("token", resp, raw)
	}
	var ok struct {
		APIKey json.RawMessage `json:"api_key"`
		UserID string          `json:"user_id"`
	}
	if err := json.Unmarshal(raw, &ok); err != nil {
		return nil, "", fmt.Errorf("signin: token: unreadable answer: %w", err)
	}
	defer secret.Zero(ok.APIKey)
	key, err := keyFrom(ok.APIKey)
	if err != nil {
		return nil, "", err
	}
	return key, ok.UserID, nil
}

// keyFrom copies the key out of its JSON string. A key never needs escaping;
// one that does is refused rather than decoded through a string.
func keyFrom(raw json.RawMessage) (*secret.Secret, error) {
	if len(raw) < 3 || raw[0] != '"' || raw[len(raw)-1] != '"' || len(raw) > 514 {
		return nil, errors.New("signin: token: the answer has no usable api_key")
	}
	inner := raw[1 : len(raw)-1]
	for _, b := range inner {
		if b < 0x21 || b > 0x7e || b == '\\' || b == '"' {
			return nil, errors.New("signin: token: the api_key holds a character a key never has")
		}
	}
	return secret.New(bytes.Clone(inner)), nil
}

// Revoke disables her key: page 2's stop before her consent (contracts
// section 4, item 4). 200 and 401 both mean the key is gone.
func (c *Client) Revoke(ctx context.Context, key *secret.Secret) error {
	if key.Empty() {
		return nil
	}
	// net/http takes header values as strings: the one copy of the key this
	// package makes, for this one request.
	resp, raw, err := c.post(ctx, "/api/auth/installer/revoke", nil, map[string]string{"X-API-Key": string(key.Bytes())})
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusUnauthorized:
		return nil
	}
	e := refused("revoke", resp, raw)
	if resp.StatusCode == http.StatusForbidden {
		e.sentinel = ErrNotInstallerKey
	}
	return e
}

func (c *Client) post(ctx context.Context, path string, body []byte, headers map[string]string) (*http.Response, []byte, error) {
	if body == nil {
		body = []byte("{}")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(path), bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("signin: %s: %w", path, nofollow.WithoutURL(err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		secret.Zero(raw)
		return nil, nil, fmt.Errorf("signin: %s: reading the answer: %w", path, err)
	}
	return resp, raw, nil
}

func refused(op string, resp *http.Response, raw []byte) *Error {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &e)
	return newError(op, resp, e.Error, e.Description)
}
