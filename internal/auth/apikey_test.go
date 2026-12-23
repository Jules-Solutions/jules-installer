package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow/nofollowtest"
)

const testKey = "dck_test_paste_verify_key"

// valid is the verify route's success.
func valid(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"valid":true,"user_id":"u_test"}`)
}

// The permit: the verify route as it answers, the key in the JSON body.
func TestVerifyAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Key string `json:"key"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/auth/api-key/verify" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Key != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		valid(w, r)
	}))
	t.Cleanup(srv.Close)
	if err := verifyAPIKey(srv.URL+"/", testKey); err != nil {
		t.Errorf("the right key: %v", err)
	}
	if err := verifyAPIKey(srv.URL, "dck_test_wrong"); err == nil {
		t.Error("a wrong key: want an error")
	}
}

// A refused key, as the live service says it (22 December 2026): HTTP 200, and the error is an object. The user reads the
// service's word, never the decoder's.
func TestVerifyAPIKeyRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		status       int
		body, reason string
	}{
		"unknown":       {200, `{"valid":false,"error":{"message":"Invalid API key","code":"KEY_NOT_FOUND"},"key":null}`, "Invalid API key"},
		"disabled":      {200, `{"valid":false,"error":{"message":"API key is disabled","code":"KEY_DISABLED"},"key":null}`, "API key is disabled"},
		"no reason":     {200, `{"valid":false,"error":null,"key":null}`, ""},
		"another shape": {200, `{"valid":false,"error":"revoked"}`, ""},
		"an old answer": {401, ``, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		err := verifyAPIKey(srv.URL, testKey)
		srv.Close()
		if !errors.Is(err, errKeyRefused) || !strings.HasSuffix(err.Error(), tc.reason) || strings.Contains(err.Error(), "json") {
			t.Errorf("%s: %v", name, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()
	if err := verifyAPIKey(srv.URL, testKey); err == nil || errors.Is(err, errKeyRefused) || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("the service is down: %v", err)
	}
}

// The terminal installer's paste path (retired by t27, still shipped) POSTs
// the key in its body, which net/http sends again on 307 and 308. A redirect
// is refused: nothing reaches its target, which answers the route's success,
// so a client that followed would take the key as verified.
func TestVerifyAPIKeyRefusesRedirects(t *testing.T) {
	for _, status := range nofollowtest.Statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			el := nofollowtest.NewElsewhere(t, valid)
			srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
			t.Cleanup(srv.Close)
			err := verifyAPIKey(srv.URL, testKey)
			if !errors.Is(err, nofollow.ErrRedirect) {
				t.Errorf("err = %v, want ErrRedirect", err)
			}
			if strings.Contains(fmt.Sprint(err), nofollowtest.Marker) {
				t.Errorf("the error names the redirect's target: %v", err)
			}
			if n := len(el.Requests()); n != 0 || el.Carried(testKey) {
				t.Errorf("%d requests reached Elsewhere, key carried %v", n, el.Carried(testKey))
			}
		})
	}
}
