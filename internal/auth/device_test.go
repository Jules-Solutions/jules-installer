package auth

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow/nofollowtest"
)

const (
	testDeviceCode = "dc_test_device_code"
	elsewhereKey   = "dck_test_minted_elsewhere"
)

// deviceCodeAnswer is the device/code route's success.
func deviceCodeAnswer(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"device_code":"`+testDeviceCode+`","user_code":"TEST-CODE","verification_uri":"https://auth.example.invalid/device","expires_in":900,"interval":5}`)
}

// tokenAnswer is the device/token route's success: the key.
func tokenAnswer(key string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"complete","api_key":"`+key+`"}`)
	}
}

// The permit: both routes as they answer.
func TestDeviceEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth/device/code":
			deviceCodeAnswer(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/auth/device/token" && r.URL.Query().Get("device_code") == testDeviceCode:
			tokenAnswer("dck_test_device_key")(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dc, err := requestDeviceCode(srv.URL + "/")
	if err != nil || dc.DeviceCode != testDeviceCode || dc.UserCode != "TEST-CODE" {
		t.Fatalf("device code: %+v, %v", dc, err)
	}
	tr, err := pollDeviceToken(srv.URL, dc.DeviceCode)
	if err != nil || tr.Status != "complete" || tr.APIKey != "dck_test_device_key" {
		t.Errorf("token: %+v, %v", tr, err)
	}
}

// The terminal installer's device flow (retired by t27, still shipped): the
// device code is redeemed for her key, so neither route follows a redirect.
// The redirect target answers each route's success; a client that followed
// would show its user code, or take its key for hers.
func TestDeviceRoutesRefuseRedirects(t *testing.T) {
	for _, status := range nofollowtest.Statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			el := nofollowtest.NewElsewhere(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/auth/device/token" {
					tokenAnswer(elsewhereKey)(w, r)
					return
				}
				deviceCodeAnswer(w, r)
			})
			srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
			t.Cleanup(srv.Close)
			dc, err := requestDeviceCode(srv.URL)
			if !errors.Is(err, nofollow.ErrRedirect) || dc != nil {
				t.Errorf("device code: %+v, err %v; want ErrRedirect", dc, err)
			}
			namesNoCode(t, err)
			tr, err := pollDeviceToken(srv.URL, testDeviceCode)
			if !errors.Is(err, nofollow.ErrRedirect) || tr != nil {
				t.Errorf("token: %+v, err %v; want ErrRedirect and no key", tr, err)
			}
			namesNoCode(t, err)
			if n := len(el.Requests()); n != 0 || el.Carried(testDeviceCode) {
				t.Errorf("%d requests reached Elsewhere, device code carried %v", n, el.Carried(testDeviceCode))
			}
		})
	}
}

// namesNoCode: the error reaches the screen, so it holds neither the live
// device code nor anything of a redirect's target but its host.
func namesNoCode(t *testing.T, err error) {
	t.Helper()
	for _, no := range []string{testDeviceCode, nofollowtest.Marker, "device_code="} {
		if err != nil && strings.Contains(err.Error(), no) {
			t.Errorf("the error names %s: %v", no, err)
		}
	}
}

// The token poll carries the device code in its URL. When the service cannot
// be reached, the error does not show it.
func TestDeviceCodeStaysOutOfNetworkErrors(t *testing.T) {
	srv := httptest.NewServer(nil)
	srv.Close()
	_, err := pollDeviceToken(srv.URL, testDeviceCode)
	if err == nil {
		t.Fatal("a closed server answered")
	}
	namesNoCode(t, err)
}

// The whole flow: jules-auth hands out the device code, then its token route
// answers with a redirect to a host that says "complete" with a key. The flow
// fails at its first poll and never returns that key.
func TestDeviceFlowNeverTakesARedirectedKey(t *testing.T) {
	el := nofollowtest.NewElsewhere(t, tokenAnswer(elsewhereKey))
	redirect := nofollowtest.Redirect(http.StatusTemporaryRedirect, el.URL)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/device/code" {
			deviceCodeAnswer(w, r)
			return
		}
		redirect(w, r)
	}))
	t.Cleanup(srv.Close)
	key, err := deviceFlow(srv.URL, nil)
	if key != "" || !errors.Is(err, nofollow.ErrRedirect) {
		t.Errorf("deviceFlow = %q, %v; want no key and ErrRedirect", key, err)
	}
	if n := len(el.Requests()); n != 0 {
		t.Errorf("%d requests reached Elsewhere", n)
	}
}
