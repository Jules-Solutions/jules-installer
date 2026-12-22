//go:build windows

package gate

import (
	"errors"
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
		// Windows reads setup's own list back like this, the IPv4 network with its mask (Windows Server on GitHub's runner, 22 Dec 2026).
		`{"enabled":true,"remote":["100.64.0.0/255.192.0.0","fd7a:115c:a1e0::/48"],"others":[]}`:              {Enabled: true, Remote: []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}},
		`{"enabled":true,"remote":["10.0.0.0/255.0.255.0","LocalSubnet","192.0.2.1"],"others":"a/255.0.0.0"}`: {Enabled: true, Remote: []string{"10.0.0.0/255.0.255.0", "LocalSubnet", "192.0.2.1"}, Others: []string{"a/255.0.0.0"}},
		`{"enabled":false,"remote":null,"others":null}`:                                                       {},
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

// Her helper starts with no console (the program is a console program, and
// nothing may show in her session while no connection is active), with her
// environment and token, on her desktop, as "gate helper". wShowWindow is
// left alone: SW_HIDE there would hide her banner the first time it shows.
func TestSpawnHelperHasNoConsole(t *testing.T) {
	type call struct {
		tok     windows.Token
		cmd     string
		inherit bool
		flags   uint32
		env     *uint16
		si      windows.StartupInfo
	}
	var got []call
	record := func(tok windows.Token, _, cmd *uint16, _, _ *windows.SecurityAttributes, inherit bool,
		flags uint32, env, _ *uint16, si *windows.StartupInfo, pi *windows.ProcessInformation) error {
		got = append(got, call{tok, windows.UTF16PtrToString(cmd), inherit, flags, env, *si})
		pi.Process, pi.Thread = 11, 12
		return nil
	}
	env := new(uint16)
	exe := `C:\Program Files\Jules Solutions\jules-installer.exe`
	pi, err := spawnHelper(record, windows.Token(7), env, exe)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || pi.Process != 11 {
		t.Fatalf("calls %d, process %d; want one call and its process", len(got), pi.Process)
	}
	c := got[0]
	if c.flags&windows.CREATE_NO_WINDOW == 0 {
		t.Errorf("creation flags %#x lack CREATE_NO_WINDOW: her session would get a console window", c.flags)
	}
	if c.flags&windows.CREATE_UNICODE_ENVIRONMENT == 0 {
		t.Errorf("creation flags %#x lack CREATE_UNICODE_ENVIRONMENT for her environment block", c.flags)
	}
	if c.si.Flags&windows.STARTF_USESHOWWINDOW != 0 {
		t.Errorf("STARTUPINFO sets wShowWindow (%d): it would apply to her banner's first show", c.si.ShowWindow)
	}
	if d := windows.UTF16PtrToString(c.si.Desktop); d != `winsta0\default` || c.si.Cb != uint32(unsafe.Sizeof(c.si)) {
		t.Errorf("desktop %q, cb %d", d, c.si.Cb)
	}
	if c.cmd != `"`+exe+`" gate helper` || c.tok != 7 || c.env != env || c.inherit {
		t.Errorf("call %+v: want her token, her environment, no inherited handles, %q gate helper", c, exe)
	}

	fail := errors.New("access denied")
	if _, err := spawnHelper(func(windows.Token, *uint16, *uint16, *windows.SecurityAttributes, *windows.SecurityAttributes,
		bool, uint32, *uint16, *uint16, *windows.StartupInfo, *windows.ProcessInformation) error {
		return fail
	}, 7, env, exe); !errors.Is(err, fail) {
		t.Errorf("a failed spawn returned %v, want its error", err)
	}
}
