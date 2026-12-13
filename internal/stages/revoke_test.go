package stages

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
	"github.com/Jules-Solutions/jules-installer/internal/signin"
)

// logRecorder keeps the log lines a test reads back.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (l *logRecorder) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logRecorder) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// revokeServer is jules-auth's revoke route answering with the statuses in
// order, then 200; it counts the attempts and the key each one carried.
func revokeServer(t *testing.T, statuses ...int) (*signin.Client, func() (int, []string)) {
	t.Helper()
	var mu sync.Mutex
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/installer/revoke" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		keys = append(keys, r.Header.Get("X-API-Key"))
		n := len(keys)
		mu.Unlock()
		status := http.StatusOK
		if n <= len(statuses) {
			status = statuses[n-1]
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = w.Write([]byte(`{"error":"server_error"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return &signin.Client{AuthURL: srv.URL}, func() (int, []string) {
		mu.Lock()
		defer mu.Unlock()
		return len(keys), append([]string(nil), keys...)
	}
}

// A revoke that fails for a reason that can pass is retried after each wait,
// through jules-auth's real client, until it holds; the key is wiped after
// it, and the log names the failures but never the key (#12 review, finding
// 15). A refusal (403: the route does not know the key) is not retried.
func TestRevokeRetriesUntilItHolds(t *testing.T) {
	c, attempts := revokeServer(t, http.StatusServiceUnavailable, http.StatusBadGateway)
	log := &logRecorder{}
	s := &SignIn{Auth: AuthClient{C: c}, Log: log.logf, RevokeBackoff: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}}
	key := secret.New([]byte("dck_revoke_retry_key"))
	s.drop(key, false, "test")
	settle(t, s)
	n, keys := attempts()
	if n != 3 || keys[2] != "dck_revoke_retry_key" {
		t.Errorf("%d attempts; want 3 (503, 502, then 200) with her key", n)
	}
	if !key.Empty() {
		t.Error("the key is not wiped after the revoke")
	}
	if l := log.text(); strings.Contains(l, "dck_") || !strings.Contains(l, "attempt 3") {
		t.Errorf("log:\n%s\nwant the attempts and no key", l)
	}

	refused, refusedAttempts := revokeServer(t, http.StatusForbidden)
	s2 := &SignIn{Auth: AuthClient{C: refused}, Log: log.logf, RevokeBackoff: []time.Duration{time.Millisecond}}
	key2 := secret.New([]byte("dck_revoke_refused_key"))
	s2.drop(key2, false, "test")
	settle(t, s2)
	if n, _ := refusedAttempts(); n != 1 || !key2.Empty() {
		t.Errorf("a refused revoke: %d attempts, wiped %v; want 1 and wiped", n, key2.Empty())
	}
}

// The retries are bounded: after the last wait the revoke gives up, says so
// in the log and wipes the key.
func TestRevokeGivesUpAfterTheLastWait(t *testing.T) {
	down := &signin.Error{Op: "revoke", Status: http.StatusServiceUnavailable}
	a := &fakeAuth{revokeErr: []error{down, down, down, down, down}}
	log := &logRecorder{}
	s := &SignIn{Auth: a, Log: log.logf, RevokeBackoff: []time.Duration{time.Millisecond, time.Millisecond}}
	key := secret.New([]byte("dck_revoke_down_key"))
	s.drop(key, false, "test")
	settle(t, s)
	a.mu.Lock()
	n := a.attempts
	a.mu.Unlock()
	if n != 3 || len(a.revokedKeys()) != 0 || !key.Empty() {
		t.Errorf("%d attempts, revoked %v, wiped %v; want 3 attempts, none revoked, the key wiped", n, a.revokedKeys(), key.Empty())
	}
	if l := log.text(); !strings.Contains(l, "given up") || strings.Contains(l, "dck_") {
		t.Errorf("log:\n%s\nwant that it gave up, and no key", l)
	}
}

// slowAuth's revoke waits for release, as jules-auth does when it is slow.
type slowAuth struct {
	*fakeAuth
	release chan struct{}
	delay   time.Duration
}

func (a slowAuth) Revoke(ctx context.Context, key *secret.Secret) error {
	if a.release != nil {
		<-a.release
	}
	time.Sleep(a.delay)
	return a.fakeAuth.Revoke(ctx, key)
}

// Her page never waits on jules-auth: Close (her «Abbrechen», the end of the
// sign-in) returns while the revoke is still on its way.
func TestRevokeNeverBlocksHer(t *testing.T) {
	a := &fakeAuth{}
	release := make(chan struct{})
	s := &SignIn{Auth: slowAuth{fakeAuth: a, release: release}, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if err := s.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		s.Close(false)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Close waited on jules-auth's revoke")
	}
	if s.WaitRevokes(20 * time.Millisecond) {
		t.Error("the revoke ended before jules-auth answered")
	}
	close(release)
	settle(t, s)
	if got := a.revokedKeys(); len(got) != 1 || got[0] != "dck_stage_test_key" {
		t.Errorf("revoked %q; want her minted key once", got)
	}
}

// The program's end (Driver.Close, once the window is closed) waits for the
// revokes still on their way, so the process does not end before them.
func TestDriverCloseWaitsForTheRevokes(t *testing.T) {
	a := &fakeAuth{}
	s := &SignIn{Auth: slowAuth{fakeAuth: a, delay: 200 * time.Millisecond}, Profiles: &fakeProfiles{}, Poll: time.Millisecond}
	if err := s.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	var d gui.Closer = &Driver{SignIn: s}
	d.Close(false)
	if got := a.revokedKeys(); len(got) != 1 {
		t.Errorf("after the program's end: revoked %q; want her minted key, revoked before it ended", got)
	}
}
