package auth

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// The browser gets the listener's address as a number: for the name localhost it may ask [::1], where somebody else can
// listen. An answer with a wrong state is refused and changes nothing; the right one ends the sign-in.
func TestBrowserFlow(t *testing.T) {
	opened := make(chan string, 1)
	old := OpenURL
	OpenURL = func(u string) error { opened <- u; return nil }
	t.Cleanup(func() { OpenURL = old })
	type result struct {
		key string
		err error
	}
	done := make(chan result, 1)
	go func() {
		key, err := browserFlow("https://auth.example.test")
		done <- result{key, err}
	}()

	page, err := url.Parse(<-opened)
	if err != nil || page.Host != "auth.example.test" || page.Path != "/installer/authorize" {
		t.Fatalf("the browser opens %v, %v", page, err)
	}
	callback, state := page.Query().Get("redirect_uri"), page.Query().Get("state")
	to, err := url.Parse(callback)
	if err != nil || to.Scheme != "http" || to.Path != "/callback" {
		t.Fatalf("redirect_uri = %q, %v", callback, err)
	}
	if ip := net.ParseIP(to.Hostname()); ip == nil || !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("redirect_uri = %q; want the listener's address, 127.0.0.1", callback)
	}

	answer := func(state, key string) (int, string) {
		t.Helper()
		resp, err := http.Get(callback + "?" + url.Values{"state": {state}, "api_key": {key}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	for range 3 { // more than one, so that no answer blocks the next
		if code, _ := answer("not-"+state, "dck_somebody_elses"); code != http.StatusBadRequest {
			t.Errorf("a wrong state: HTTP %d, want 400", code)
		}
	}
	select {
	case r := <-done:
		t.Fatalf("a wrong state ended the sign-in: %q, %v", r.key, r.err)
	case <-time.After(100 * time.Millisecond):
	}
	if code, _ := answer(state, "dck_mine"); code != http.StatusOK {
		t.Errorf("the right answer: HTTP %d", code)
	}
	select {
	case r := <-done:
		if r.err != nil || r.key != "dck_mine" {
			t.Errorf("the sign-in ends with %q, %v", r.key, r.err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the right answer did not end the sign-in")
	}
}
