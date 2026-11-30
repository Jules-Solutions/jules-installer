package gate

import (
	"bufio"
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The spoke's order (States, "Trennen"): rule off, jules-support's
// processes ended, sshd stopped. P8 changes CloseOrder and this test together.
func TestCloseOrderPinned(t *testing.T) {
	want := []ActionKind{ActRuleOff, ActEndSupportProcesses, ActSshdStop}
	if !reflect.DeepEqual(CloseOrder, want) {
		t.Fatalf("CloseOrder %v, want %v", CloseOrder, want)
	}
	if !reflect.DeepEqual(OpenOrder, []ActionKind{ActSshdStart, ActRuleOn}) {
		t.Fatalf("OpenOrder %v", OpenOrder)
	}
}

func TestGuardDecide(t *testing.T) {
	cases := []struct {
		running, answered bool
		want              GuardVerdict
	}{
		{true, false, GuardVerdict{StopSshd: true, RuleOff: true, Record: true}},
		{true, true, GuardVerdict{}},
		{false, false, GuardVerdict{}},
		{false, true, GuardVerdict{}},
	}
	for _, tc := range cases {
		if got := GuardDecide(tc.running, tc.answered); got != tc.want {
			t.Errorf("sshd running %t, gate answered %t: %+v, want %+v", tc.running, tc.answered, got, tc.want)
		}
	}
	if GuardPipeTimeout != 5*time.Second {
		t.Fatalf("guard pipe timeout %v, want 5 s (support-gate.md)", GuardPipeTimeout)
	}
}

func TestParseAccepted(t *testing.T) {
	good := []struct {
		line string
		want Accepted
	}{
		{"Accepted publickey for jules-support from 100.101.102.103 port 51234 ssh2: ED25519 SHA256:abc",
			Accepted{User: "jules-support", Remote: "100.101.102.103", Port: 51234}},
		{"sshd: Accepted publickey for jules-support from fd7a:115c:a1e0::1 port 22022 ssh2",
			Accepted{User: "jules-support", Remote: "fd7a:115c:a1e0::1", Port: 22022}},
		{"Accepted publickey for anna from 100.64.0.9 port 60000 ssh2: RSA SHA256:x",
			Accepted{User: "anna", Remote: "100.64.0.9", Port: 60000}},
	}
	for _, tc := range good {
		got, ok := ParseAccepted(tc.line)
		if !ok || got != tc.want {
			t.Errorf("ParseAccepted(%q) = %+v %t, want %+v", tc.line, got, ok, tc.want)
		}
	}
	bad := []string{
		"Accepted password for jules-support from 100.101.102.103 port 51234 ssh2",
		"Failed publickey for jules-support from 100.101.102.103 port 51234 ssh2",
		"Accepted publickey for jules-support from not-an-ip port 51234 ssh2",
		"Accepted publickey for jules-support from 100.101.102.103 port 70000 ssh2",
		"Disconnected from user jules-support 100.101.102.103 port 51234",
		"",
		"garbage",
	}
	for _, line := range bad {
		if got, ok := ParseAccepted(line); ok {
			t.Errorf("ParseAccepted(%q) accepted: %+v", line, got)
		}
	}
}

func TestSupportSessions(t *testing.T) {
	support := testID.SupportSID
	start := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	procs := []Proc{
		{PID: 100, PPID: 4, Image: "sshd.exe", UserSID: "S-1-5-18", Started: start},                             // the service's sshd
		{PID: 200, PPID: 100, Image: "sshd.exe", UserSID: support, Started: start.Add(time.Second)},             // session 1 root
		{PID: 201, PPID: 200, Image: "sshd.exe", UserSID: support, Started: start.Add(time.Second)},             // its child
		{PID: 202, PPID: 201, Image: "pwsh.exe", UserSID: support, Started: start.Add(time.Second)},             // its shell
		{PID: 300, PPID: 100, Image: "SSHD-SESSION.EXE", UserSID: support, Started: start.Add(2 * time.Second)}, // session 2 root (newer OpenSSH)
		{PID: 400, PPID: 100, Image: "sshd.exe", UserSID: testID.OwnerSID, Started: start},                      // another user's session: not his
		{PID: 500, PPID: 1, Image: "notepad.exe", UserSID: support, Started: start},                             // his other process: not a session
	}
	got := SupportSessions(procs, support)
	if len(got) != 2 {
		t.Fatalf("sessions %+v, want 2", got)
	}
	ids := []string{got[0].ID, got[1].ID}
	if !strings.HasPrefix(ids[0], "200@") || !strings.HasPrefix(ids[1], "300@") {
		t.Fatalf("session ids %v, want roots 200 and 300", ids)
	}
	if s := SupportSessions(procs, ""); len(s) != 0 {
		t.Fatalf("no support SID: %+v, want none", s)
	}
	// A reused process id with another start time is another session.
	again := []Proc{{PID: 200, PPID: 100, Image: "sshd.exe", UserSID: support, Started: start.Add(time.Hour)}}
	if s := SupportSessions(again, support); s[0].ID == ids[0] {
		t.Fatal("a reused pid kept the old session id")
	}
}

func TestDiffSessions(t *testing.T) {
	a, b, c := Conn{ID: "a"}, Conn{ID: "b"}, Conn{ID: "c"}
	started, ended := DiffSessions([]Conn{a, b}, []Conn{b, c})
	if len(started) != 1 || started[0].ID != "c" || len(ended) != 1 || ended[0].ID != "a" {
		t.Fatalf("started %+v ended %+v, want c and a", started, ended)
	}
	started, ended = DiffSessions(nil, nil)
	if started != nil || ended != nil {
		t.Fatal("empty readings produced changes")
	}
}

func TestProtocolRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteRequest(&buf, Request{Cmd: CmdMode, Args: map[string]string{"mode": "staendig"}}); err != nil {
		t.Fatal(err)
	}
	line, err := ReadLine(bufio.NewReader(&buf))
	if err != nil {
		t.Fatal(err)
	}
	req, key := ParseRequest(line)
	if key != "" || req.Cmd != CmdMode || req.Args["mode"] != "staendig" || req.V != ProtocolVersion {
		t.Fatalf("request %+v key %q", req, key)
	}

	buf.Reset()
	if err := WriteResponse(&buf, Response{OK: true, State: Verbunden, Banner: &Banner{Since: at(1), Conns: 1}}); err != nil {
		t.Fatal(err)
	}
	line, err = ReadLine(bufio.NewReader(&buf))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ParseResponse(line)
	if err != nil || !resp.OK || resp.State != Verbunden || resp.Banner == nil || !resp.Banner.Since.Equal(at(1)) {
		t.Fatalf("response %+v err %v", resp, err)
	}
}

func TestParseRequestRefusals(t *testing.T) {
	cases := map[string]string{
		`{"v":1,"cmd":"shell"}`:                 ErrKeyUnknownCommand,
		`{"v":2,"cmd":"status"}`:                ErrKeyVersion,
		`{"cmd":"status"}`:                      ErrKeyVersion,
		`{"v":1,"cmd":"status","extra":true}`:   ErrKeyMalformed,
		`not json`:                              ErrKeyMalformed,
		`{"v":1,"cmd":"status","args":{"a":1}}`: ErrKeyMalformed,
	}
	for line, want := range cases {
		if _, key := ParseRequest([]byte(line)); key != want {
			t.Errorf("ParseRequest(%s) key %q, want %q", line, key, want)
		}
	}
	// The permit side: every known command parses.
	for _, c := range AllCommands {
		if _, key := ParseRequest([]byte(`{"v":1,"cmd":"` + string(c) + `"}`)); key != "" {
			t.Errorf("command %s refused with %q", c, key)
		}
	}
}

func TestReadLineBounds(t *testing.T) {
	long := strings.Repeat("x", MaxLine+10) + "\n"
	if _, err := ReadLine(bufio.NewReader(strings.NewReader(long))); err != ErrLineTooLong {
		t.Fatalf("oversized line: err %v, want ErrLineTooLong", err)
	}
	ok := strings.Repeat("x", MaxLine-1) + "\n"
	if b, err := ReadLine(bufio.NewReader(strings.NewReader(ok))); err != nil || len(b) != MaxLine-1 {
		t.Fatalf("line at the bound: %d bytes err %v", len(b), err)
	}
	if b, err := ReadLine(bufio.NewReader(strings.NewReader("{\"v\":1}\r\n"))); err != nil || string(b) != `{"v":1}` {
		t.Fatalf("CRLF line: %q err %v", b, err)
	}
	var buf bytes.Buffer
	if err := WriteResponse(&buf, Response{History: make([]Visit, 2000)}); err == nil {
		t.Fatal("an oversized response was written")
	}
}

func TestMainUsage(t *testing.T) {
	var out, errb bytes.Buffer
	for _, args := range [][]string{nil, {"nope"}, {"status", "extra"}} {
		out.Reset()
		errb.Reset()
		if code := Main(args, &out, &errb); code != ExitUsage {
			t.Errorf("Main(%v) = %d, want %d", args, code, ExitUsage)
		}
		if !strings.Contains(errb.String(), "usage: jules-installer gate") {
			t.Errorf("Main(%v) printed no usage", args)
		}
	}
}
