package downloads

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

const neutralProfile = `{"v":1,"client":"beispiel","name":"Anna","address":"du",
 "vault":{"mode":"clone","repo":"Jules-Solutions/Beispiel.Life","dir":"%USERPROFILE%\\Beispiel.Life"},
 "support":{"offer":true,"modes":["auf-anfrage"],"tailnet":"tail000000"}}`

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

const key = "dck_test_profile_key_0123"

// server answers GET /api/vault/profile the way contracts section 3 states.
func server(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vault/profile" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-API-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{APIURL: srv.URL + "/", UserAgent: "jules-installer/test"}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func serveZip(b []byte, shaHeader string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Sha256", shaHeader)
		w.Header().Set("X-Jules-Version", "3")
		w.Header().Set("Content-Disposition", `attachment; filename="profile-beispiel-3.zip"`)
		_, _ = w.Write(b)
	}
}

func TestProfileFetch(t *testing.T) {
	z := zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/steps/30-New-Vault.ps1": "# step"})
	c := server(t, serveZip(z, strings.ToUpper(sha(z))))
	b, err := c.Profile(ctx(t), secret.New([]byte(key)))
	if err != nil {
		t.Fatal(err)
	}
	if b.Profile.Client != "beispiel" || b.Profile.Name != "Anna" || b.Sha256 != sha(z) || b.Version != "3" || b.FileName != "profile-beispiel-3.zip" || !bytes.Equal(b.Zip, z) {
		t.Errorf("bundle = %+v", b)
	}
}

// The waits of his MVZSA2 and the refusals, each as its own answer.
func TestProfileAnswers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"not approved", 403, `{"error":"not_approved"}`, ErrNotApproved},
		{"not approved, detail form", 403, `{"detail":"not_approved"}`, ErrNotApproved},
		{"no profile linked", 404, `{"detail":{"error":"no_profile_linked"}}`, ErrNoProfileLinked},
	} {
		c := server(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		if _, err := c.Profile(ctx(t), secret.New([]byte(key))); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	// A 404 without the code (a missing route) is not a wait.
	c := server(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	if _, err := c.Profile(ctx(t), secret.New([]byte(key))); err == nil || errors.Is(err, ErrNoProfileLinked) {
		t.Errorf("plain 404: err = %v, want a plain error", err)
	}
	if _, err := c.Profile(ctx(t), secret.New([]byte("dck_wrong"))); !errors.Is(err, ErrKeyRejected) {
		t.Errorf("wrong key: err = %v, want ErrKeyRejected", err)
	}
}

// What is refused before profile.json is read: a wrong hash, no hash, and a
// zip that breaks the contract's rules.
func TestProfileRefusesBadBundles(t *testing.T) {
	good := zipOf(t, map[string]string{"profile.json": neutralProfile})
	for name, tc := range map[string]struct {
		zip []byte
		sha string
	}{
		"wrong sha":    {good, sha([]byte("other"))},
		"no sha":       {good, ""},
		"backslash":    {zipOf(t, map[string]string{"profile.json": neutralProfile, `setup\steps\x.ps1`: "x"}), ""},
		"parent path":  {zipOf(t, map[string]string{"profile.json": neutralProfile, "../evil.ps1": "x"}), ""},
		"case twins":   {zipOf(t, map[string]string{"profile.json": neutralProfile, "A.txt": "1", "a.txt": "2"}), ""},
		"no profile":   {zipOf(t, map[string]string{"setup/x.ps1": "x"}), ""},
		"bad profile":  {zipOf(t, map[string]string{"profile.json": `{"v":2}`}), ""},
		"not a zip":    {[]byte("not a zip"), ""},
		"nested json":  {zipOf(t, map[string]string{"sub/profile.json": neutralProfile}), ""},
		"absolute":     {zipOf(t, map[string]string{"/profile.json": neutralProfile}), ""},
		"dir entry":    {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/": ""}), ""},
		"dot segments": {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/./x.ps1": "x"}), ""},
		// #12 review, finding 15: names Windows would write elsewhere than they read.
		"drive letter":   {zipOf(t, map[string]string{"profile.json": neutralProfile, "C:/Users/x.ps1": "x"}), ""},
		"drive relative": {zipOf(t, map[string]string{"profile.json": neutralProfile, "C:x.ps1": "x"}), ""},
		"data stream":    {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/x.ps1:hidden": "x"}), ""},
		"device name":    {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/CON.ps1": "x"}), ""},
		"trailing dot":   {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/x.ps1.": "x"}), ""},
		"wildcard":       {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/*.ps1": "x"}), ""},
		"control char":   {zipOf(t, map[string]string{"profile.json": neutralProfile, "setup/x\x01.ps1": "x"}), ""},
	} {
		s := tc.sha
		if s == "" && name != "no sha" {
			s = sha(tc.zip)
		}
		c := server(t, serveZip(tc.zip, s))
		if b, err := c.Profile(ctx(t), secret.New([]byte(key))); err == nil {
			t.Errorf("%s: accepted %+v", name, b)
		}
	}
}

// CheckMemberName is the one rule for a bundle member's name, here and in
// t26's extractor: the contract's names pass, and every name Windows would
// write somewhere other than it reads is refused (#12 review, finding 15).
func TestCheckMemberName(t *testing.T) {
	for _, n := range []string{
		"profile.json", "clients/beispiel.psd1", "setup/steps/30-New-Vault.ps1", "setup/lib/Common.ps1",
		"console.txt", "COM10.txt", "auxiliary/x", "LPT", "a.b.c", "Beispiel.Life/README.md", "äöü/ß.md",
	} {
		if err := CheckMemberName(n); err != nil {
			t.Errorf("%q refused: %v", n, err)
		}
	}
	for _, n := range []string{
		"", "/abs", "../up", "..", "a/../b", "./a", "a//b", "a/", `a\b`, `\\server\share`,
		"C:/x", "C:x", "c:", "a:b", "setup/x.ps1:Zone.Identifier", "x::$DATA",
		"CON", "con.txt", "setup/NUL", "Aux.ps1", "COM1", "lpt9.log", "COM¹", "CON .txt", "CONOUT$",
		"x.", "dir./x", "x ", "dir /x",
		"a<b", "a>b", `a"b`, "a|b", "a?b", "a*b", "a\x00b", "a\tb", "a\x7fb",
		"a\xffb", "caf\xe9.txt", // Windows' old encodings: not UTF-8
	} {
		if err := CheckMemberName(n); err == nil {
			t.Errorf("%q passed", n)
		}
	}
}
