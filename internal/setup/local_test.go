package setup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow/nofollowtest"
)

const (
	localKey  = "dck_test_local_install"
	wheelName = "jules_local-9.9.9-py3-none-any.whl"
)

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// entry is one zip entry; a set is a list, so a test can plant a name twice.
type entry struct {
	name string
	data []byte
}

// goodSet is a wheel set as jules-local's release writes it.
func goodSet(t *testing.T) []entry {
	t.Helper()
	wheel, constraints := []byte("wheel bytes"), []byte("rich==14.0.0\n")
	m, err := json.Marshal(manifest{Package: "jules-local", Version: "9.9.9", Wheel: wheelName, WheelSha256: hexSum(wheel),
		Constraints: "constraints.txt", ConstraintsSha256: hexSum(constraints), Python: "3.12"})
	if err != nil {
		t.Fatal(err)
	}
	return []entry{{"constraints.txt", constraints}, {wheelName, wheel}, {"manifest.json", m}}
}

func zipOf(t *testing.T, set []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range set {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// serve is jules-api's route: the zip for the right key, 401 otherwise. sum "" sends no header.
func serve(t *testing.T, body []byte, sum string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/vault/jules-local" || r.Header.Get("X-API-Key") != localKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if sum != "" {
			w.Header().Set("X-Sha256", sum)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/vault/jules-local"
}

// fakeUV stands for uv and the installed jules: `tool install` puts the two programs into bin, as uv does.
type fakeUV struct {
	t          *testing.T
	uv, bin    string
	tools      string
	version    string // what `jules --version` answers
	installErr error
	shellErr   error
	calls      [][]string
	files      []string // what the wheel and constraints paths of `tool install` held
}

func (f *fakeUV) Run(_ context.Context, bin string, args []string, _ []byte) ([]byte, error) {
	f.calls = append(f.calls, args)
	switch {
	case bin == filepath.Join(f.bin, exeName("jules")) && slices.Equal(args, []string{"--version"}):
		return []byte("jules-local " + f.version + "\r\n"), nil
	case bin != f.uv:
		f.t.Errorf("ran %s %v, want only uv and jules", bin, args)
	case slices.Equal(args, []string{"tool", "dir", "--bin"}):
		return []byte(f.bin + "\r\n"), nil
	case slices.Equal(args, []string{"tool", "dir"}):
		return []byte(f.tools + "\r\n"), nil
	case slices.Equal(args, []string{"tool", "update-shell"}):
		return nil, f.shellErr
	case len(args) > 3 && args[1] == "install":
		for _, p := range []string{args[3], args[5]} {
			b, err := os.ReadFile(p)
			if err != nil {
				f.t.Errorf("uv got a path it cannot read: %v", err)
			}
			f.files = append(f.files, string(b))
		}
		if f.installErr != nil {
			return nil, f.installErr
		}
		f.put()
		return nil, nil
	}
	return nil, nil
}

func (f *fakeUV) put() {
	for _, n := range []string{"jules", mcpProgram} {
		if err := os.WriteFile(filepath.Join(f.bin, exeName(n)), nil, 0o700); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fakeUV) installs() (out [][]string) {
	for _, c := range f.calls {
		if len(c) > 1 && c[1] == "install" {
			out = append(out, c)
		}
	}
	return out
}

func testInstaller(t *testing.T, url string) (*localInstaller, *fakeUV) {
	t.Helper()
	f := &fakeUV{t: t, uv: filepath.Join(t.TempDir(), exeName("uv")), bin: t.TempDir(), tools: t.TempDir(), version: "9.9.9"}
	return &localInstaller{url: url, run: f, findUV: func() (string, error) { return f.uv, nil },
		installUV: func() error { t.Error("uv's installer ran although uv is there"); return nil },
		running:   programsRunningIn}, f
}

// The permit: the route as it answers, installed with the set's own files, pins and Python.
func TestInstallJulesLocal(t *testing.T) {
	z := zipOf(t, goodSet(t))
	in, uv := testInstaller(t, serve(t, z, hexSum(z)))
	got, err := in.install(context.Background(), localKey)
	if err != nil {
		t.Fatal(err)
	}
	if want := (LocalInstall{Version: "9.9.9", MCPCommand: filepath.Join(uv.bin, exeName(mcpProgram))}); got != want {
		t.Errorf("installed %+v, want %+v", got, want)
	}
	runs := uv.installs()
	if len(runs) != 1 {
		t.Fatalf("uv tool install ran %d times: %v", len(runs), uv.calls)
	}
	a := runs[0]
	want := []string{"tool", "install", "--quiet", a[3], "--constraints", a[5], "--python", "3.12"}
	if !slices.Equal(a, want) || filepath.Base(a[3]) != wheelName || filepath.Base(a[5]) != "constraints.txt" {
		t.Errorf("uv %v, want %v", a, want)
	}
	if !slices.Equal(uv.files, []string{"wheel bytes", "rich==14.0.0\n"}) {
		t.Errorf("uv read %q", uv.files)
	}
	if _, err := os.Stat(filepath.Dir(a[3])); !os.IsNotExist(err) {
		t.Errorf("the download folder is still there: %v", err)
	}
	for _, c := range uv.calls {
		if strings.Contains(strings.Join(c, " "), localKey) {
			t.Errorf("the key is an argument: %v", c)
		}
	}
}

// Nothing is installed from a download that is not what the platform says it is.
func TestInstallJulesLocalRefuses(t *testing.T) {
	good := goodSet(t)
	replaced := func(name string, data []byte) []entry {
		out := slices.Clone(good)
		for i := range out {
			if out[i].name == name {
				out[i].data = data
			}
		}
		return out
	}
	withManifest := func(change func(*manifest)) []entry {
		var m manifest
		if err := json.Unmarshal(good[2].data, &m); err != nil {
			t.Fatal(err)
		}
		change(&m)
		b, _ := json.Marshal(m)
		return replaced("manifest.json", b)
	}
	z := zipOf(t, good)
	for _, tc := range []struct {
		name, key, sum, want string // sum "=" is the body's own
		body                 []byte
	}{
		{"wrong key", "dck_other", "=", "refused the API key (HTTP 401)", z},
		{"no key", "", "=", "no API key", z},
		{"no sha256", localKey, "", "carries no sha256", z},
		{"a sha256 that is none", localKey, "abc", "carries no sha256", z},
		{"another sha256", localKey, hexSum([]byte("x")), "does not match its sha256", z},
		{"not a zip", localKey, "=", "not a zip", []byte("<html>")},
		{"a path out of the folder", localKey, "=", `unexpected entry "../evil.exe"`, zipOf(t, append(slices.Clone(good), entry{"../evil.exe", nil}))},
		{"a Windows path", localKey, "=", "unexpected entry", zipOf(t, append(slices.Clone(good), entry{`..\evil.exe`, nil}))},
		{"a name twice", localKey, "=", "unexpected entry", zipOf(t, append(slices.Clone(good), good[1]))},
		{"no manifest", localKey, "=", "no manifest.json", zipOf(t, good[:2])},
		{"another wheel", localKey, "=", wheelName + " does not match", zipOf(t, replaced(wheelName, []byte("other")))},
		{"other constraints", localKey, "=", "constraints.txt does not match", zipOf(t, replaced("constraints.txt", []byte("rich\n")))},
		{"another package", localKey, "=", "not one of a wheel set", zipOf(t, withManifest(func(m *manifest) { m.Package = "other" }))},
		{"a flag as Python", localKey, "=", "not one of a wheel set", zipOf(t, withManifest(func(m *manifest) { m.Python = "--index-url=x" }))},
		{"a flag as wheel", localKey, "=", "not one of a wheel set", zipOf(t, withManifest(func(m *manifest) { m.Wheel = "--x.whl" }))},
		{"a wheel that is not there", localKey, "=", "gone.whl does not match", zipOf(t, withManifest(func(m *manifest) { m.Wheel = "gone.whl" }))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.sum == "=" {
				tc.sum = hexSum(tc.body)
			}
			in, uv := testInstaller(t, serve(t, tc.body, tc.sum))
			got, err := in.install(context.Background(), tc.key)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if len(uv.calls) != 0 || got != (LocalInstall{}) {
				t.Errorf("uv ran %v and %+v was reported", uv.calls, got)
			}
			if err != nil && tc.key != "" && strings.Contains(err.Error(), tc.key) {
				t.Error("the error names the key")
			}
		})
	}
}

// The key reaches one https address, and no redirect takes it elsewhere.
func TestJulesLocalKeyGoesToOneAddress(t *testing.T) {
	u, err := url.Parse(newLocalInstaller().url)
	if err != nil || u.Scheme != "https" || u.Host != "api.jules.solutions" || u.Path != "/api/vault/jules-local" {
		t.Errorf("the download address is %v (%v)", u, err)
	}
	z := zipOf(t, goodSet(t))
	for _, status := range nofollowtest.Statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			el := nofollowtest.NewElsewhere(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Sha256", hexSum(z)) // a client that followed would install this
				_, _ = w.Write(z)
			})
			srv := httptest.NewServer(nofollowtest.Redirect(status, el.URL))
			t.Cleanup(srv.Close)
			in, uv := testInstaller(t, srv.URL)
			_, err := in.install(context.Background(), localKey)
			if !errors.Is(err, nofollow.ErrRedirect) {
				t.Errorf("err = %v, want ErrRedirect", err)
			}
			if strings.Contains(fmt.Sprint(err), nofollowtest.Marker) {
				t.Errorf("the error names the redirect's target: %v", err)
			}
			if n := len(el.Requests()); n != 0 || el.Carried(localKey) || len(uv.calls) != 0 {
				t.Errorf("%d requests reached Elsewhere, key carried %v, uv ran %v", n, el.Carried(localKey), uv.calls)
			}
		})
	}
}

func TestInstallJulesLocalStates(t *testing.T) {
	z := zipOf(t, goodSet(t))
	sum := hexSum(z)
	t.Run("the served version is installed: nothing runs", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		uv.put()
		got, err := in.install(context.Background(), localKey)
		if err != nil || got.Version != "9.9.9" || got.MCPCommand == "" || len(uv.installs()) != 0 {
			t.Errorf("%+v, %v, installs %v", got, err, uv.installs())
		}
	})
	t.Run("another version is installed: replaced", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		uv.put()
		uv.version = "0.1.0"
		_, err := in.install(context.Background(), localKey)
		if len(uv.installs()) != 1 {
			t.Errorf("installs %v", uv.installs())
		}
		// The fake keeps answering 0.1.0: an install that did not take effect is a failure.
		if err == nil || !strings.Contains(err.Error(), `answers "0.1.0"`) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("another version is running: left alone", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		uv.put()
		uv.version = "0.1.0"
		var asked []string
		in.running = func(paths ...string) []string {
			asked = paths
			return []string{"python.exe", "jules-local-mcp.exe", "python.exe"}
		}
		_, err := in.install(context.Background(), localKey)
		if err == nil || !strings.Contains(err.Error(), "is running (jules-local-mcp.exe, python.exe)") || !strings.Contains(err.Error(), closeAndRetry) {
			t.Errorf("err = %v", err)
		}
		if len(uv.installs()) != 0 {
			t.Errorf("uv ran and would have emptied it: %v", uv.installs())
		}
		if !slices.Contains(asked, filepath.Join(uv.tools, "jules-local")) || !slices.Contains(asked, filepath.Join(uv.bin, exeName(mcpProgram))) {
			t.Errorf("looked at %v; want the tool's environment and its programs", asked)
		}
	})
	t.Run("the served version is running: nothing to do", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		uv.put()
		in.running = func(...string) []string { return []string{"jules-local-mcp.exe"} }
		if got, err := in.install(context.Background(), localKey); err != nil || got.Version != "9.9.9" {
			t.Errorf("%+v, %v", got, err)
		}
	})
	t.Run("it was started after the look: the same advice", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		if err := os.Mkdir(filepath.Join(uv.tools, "jules-local"), 0o700); err != nil {
			t.Fatal(err)
		}
		uv.installErr = errors.New("Access is denied")
		if _, err := in.install(context.Background(), localKey); err == nil || !strings.Contains(err.Error(), "Access is denied. "+closeAndRetry) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("uv fails", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		uv.installErr = errors.New("no space left")
		if _, err := in.install(context.Background(), localKey); err == nil || !strings.Contains(err.Error(), "uv tool install: no space left") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("the PATH stays: a note, not a failure", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		uv.shellErr = errors.New("denied")
		if got, err := in.install(context.Background(), localKey); err != nil || !strings.Contains(got.Note, "denied") {
			t.Errorf("%+v, %v", got, err)
		}
	})
	t.Run("uv is missing: installed first, and found where its installer puts it", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		there := false
		in.findUV = func() (string, error) {
			if there {
				return uv.uv, nil
			}
			return "", errors.New("not found")
		}
		in.installUV = func() error { there = true; return nil }
		if _, err := in.install(context.Background(), localKey); err != nil || len(uv.installs()) != 1 {
			t.Errorf("%v, installs %v", err, uv.installs())
		}
	})
	t.Run("uv is missing and cannot be installed", func(t *testing.T) {
		in, uv := testInstaller(t, serve(t, z, sum))
		in.findUV = func() (string, error) { return "", errors.New("not found") }
		in.installUV = func() error { return errors.New("offline") }
		if _, err := in.install(context.Background(), localKey); err == nil || !strings.Contains(err.Error(), "offline") || len(uv.calls) != 0 {
			t.Errorf("%v, calls %v", err, uv.calls)
		}
	})
}
