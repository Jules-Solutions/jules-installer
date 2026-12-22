package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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
			if err := verifyAPIKey(srv.URL, testKey); !errors.Is(err, nofollow.ErrRedirect) {
				t.Errorf("err = %v, want ErrRedirect", err)
			}
			if n := len(el.Requests()); n != 0 || el.Carried(testKey) {
				t.Errorf("%d requests reached Elsewhere, key carried %v", n, el.Carried(testKey))
			}
		})
	}
}
