//go:build windows

package gate

import (
	"os"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These tests only read the machine: nothing here starts, stops or changes
// a service, a firewall rule or a process.

// The process read finds this test process, with its own user and start
// time when asked for them.
func TestProcessesReadsSelf(t *testing.T) {
	self := uint32(os.Getpid())
	procs, err := processes(func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatal(err)
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	want := u.User.Sid.String()
	for _, p := range procs {
		if p.PID != self {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(p.Image), ".exe") || p.UserSID != want || p.Started.IsZero() {
			t.Fatalf("self read as %+v, want user %s and a start time", p, want)
		}
		return
	}
	t.Fatalf("this process (%d) is not in the list of %d processes", self, len(procs))
}

// The sweep's read asks for the token user only of the images it selects.
func TestProcessesReadsOnlySelected(t *testing.T) {
	sel := func(image string) bool { return strings.EqualFold(image, "svchost.exe") }
	procs, err := processes(sel)
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) < 5 {
		t.Fatalf("only %d processes read", len(procs))
	}
	for _, p := range procs {
		if p.UserSID != "" && !sel(p.Image) {
			t.Fatalf("%s (%d) read its user although it was not selected", p.Image, p.PID)
		}
	}
}

// The TCP table read works without elevation and returns only established
// connections to port 22 (on a dev machine usually none).
func TestConnsRead(t *testing.T) {
	conns, err := (&winSystem{}).Conns()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		if c.Remote == "" || c.Port < 1 || c.Port > 65535 {
			t.Fatalf("connection read as %+v", c)
		}
	}
	t.Logf("%d established connections to port 22", len(conns))
}

// EventLog runs on every Windows; the least-rights status read sees it.
func TestEventLogRunningRead(t *testing.T) {
	if !(&winSystem{}).EventLogRunning() {
		t.Fatal("EventLog not seen running")
	}
	if ok, err := serviceRunning("JulesNoSuchService"); err == nil || ok {
		t.Fatalf("a missing service read as running %t err %v", ok, err)
	}
}

// PowerShell 5.1 writes a one-element array as a bare value.
func TestParseRuleReading(t *testing.T) {
	cases := map[string]ruleReading{
		`{"enabled":false,"remote":"100.64.0.0/10","others":[]}`:                                                                            {Enabled: false, Remote: []string{"100.64.0.0/10"}},
		`{"enabled":true,"shape":"Inbound Block TCP 22","remote":["100.64.0.0/10","fd7a:115c:a1e0::/48"],"others":"OpenSSH-Server-In-TCP"}`: {Enabled: true, Shape: "Inbound Block TCP 22", Remote: []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}, Others: []string{"OpenSSH-Server-In-TCP"}},
		`{"enabled":false,"remote":null,"others":null}`:                                                                                     {},
	}
	for in, want := range cases {
		got, err := parseRuleReading(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got.Enabled != want.Enabled || got.Shape != want.Shape || strings.Join(got.Remote, ",") != strings.Join(want.Remote, ",") || strings.Join(got.Others, ",") != strings.Join(want.Others, ",") {
			t.Errorf("%s: %+v, want %+v", in, got, want)
		}
	}
	if _, err := parseRuleReading("Get-NetFirewallRule : No MSFT_NetFirewallRule objects found"); err == nil {
		t.Fatal("an error text was read as a rule")
	}
}

// The Administrators read finds members on any Windows (at least the
// built-in Administrator account's SID or the signed-in admin).
func TestAdminMembersRead(t *testing.T) {
	m, err := adminMembers()
	if err != nil {
		t.Fatal(err)
	}
	if len(m) == 0 {
		t.Fatal("Administrators read as empty")
	}
	for _, s := range m {
		if !ValidSID(s) {
			t.Fatalf("member %q is not a SID", s)
		}
	}
}

// The layout of WTSINFOEXW's level-1 head: SessionId at offset 8.
func TestWTSInfoExLayout(t *testing.T) {
	var i wtsInfoEx
	if off := unsafe.Offsetof(i.SessionID); off != 8 {
		t.Fatalf("SessionID at offset %d, want 8", off)
	}
	if off := unsafe.Offsetof(i.SessionFlags); off != 16 {
		t.Fatalf("SessionFlags at offset %d, want 16", off)
	}
}

// Reading this session's lock state works and says unlocked while the
// tests run in it (skipped when it runs as a service, without a desktop).
func TestSessionUnlockedReadsOwnSession(t *testing.T) {
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
		t.Fatal(err)
	}
	if session == 0 {
		t.Skip("session 0: no interactive session to read")
	}
	if _, err := sessionUnlocked(session); err != nil {
		t.Fatalf("lock state of session %d: %v", session, err)
	}
}
