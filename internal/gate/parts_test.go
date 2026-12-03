package gate

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The order P8 measured (support-gate.md r5, States, "Trennen"): block rule
// on, jules-support's processes ended, sshd stopped, a second sweep.
func TestCloseOrderPinned(t *testing.T) {
	want := []ActionKind{ActBlockOn, ActEndSupportProcesses, ActSshdStop, ActSweep}
	if !reflect.DeepEqual(CloseOrder, want) {
		t.Fatalf("CloseOrder %v, want %v", CloseOrder, want)
	}
	if !reflect.DeepEqual(OpenOrder, []ActionKind{ActSshdStart, ActBlockOff}) {
		t.Fatalf("OpenOrder %v", OpenOrder)
	}
}

func TestGuardDecide(t *testing.T) {
	cases := []struct {
		running, answered bool
		want              GuardVerdict
	}{
		{true, false, GuardVerdict{BlockOn: true, StopSshd: true, Record: true}},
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

// A session is a connection to port 22 confirmed by an accept line for that
// address and source port (support-gate.md r5, P7): a probe or a refused key
// (TCP without an accept) is not one, and addresses match across forms.
func TestSessions(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	conns := []TCPConn{
		{Remote: "100.101.102.103", Port: 50001},      // confirmed
		{Remote: "100.101.102.103", Port: 50002},      // a probe: no accept line
		{Remote: "fd7a:115c:a1e0::1", Port: 50003},    // confirmed, IPv6
		{Remote: "::ffff:100.101.102.104", Port: 501}, // confirmed, IPv4-mapped
	}
	confirmed := map[string]time.Time{
		connKey("100.101.102.103", 50001):          at,
		connKey("fd7a:115c:a1e0:0:0:0:0:1", 50003): at,
		connKey("100.101.102.104", 501):            at,
		connKey("100.101.102.103", 50009):          at, // accept without a connection
	}
	got := Sessions(conns, confirmed, nil, at)
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
		if !c.From.Equal(at) {
			t.Errorf("%s: from %v, want the accept time", c.ID, c.From)
		}
	}
	want := []string{"100.101.102.103:50001", "100.101.102.104:501", "[fd7a:115c:a1e0::1]:50003"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("sessions %v, want %v", ids, want)
	}
	if s := Sessions(conns, nil, nil, at); len(s) != 0 {
		t.Fatalf("without accept lines: %v, want none", s)
	}
}

// The TCP table parsers, on tables laid out as iphlpapi writes them.
func TestParseTCPTables(t *testing.T) {
	le := binary.LittleEndian
	port := func(p int) []byte { return []byte{byte(p >> 8), byte(p), 0, 0} } // network order in a DWORD
	row4 := func(state uint32, lport int, remote [4]byte, rport int) []byte {
		r := make([]byte, tcp4RowSize)
		le.PutUint32(r[0:], state)
		copy(r[4:], []byte{100, 64, 0, 1})
		copy(r[8:], port(lport))
		copy(r[12:], remote[:])
		copy(r[16:], port(rport))
		le.PutUint32(r[20:], 1234)
		return r
	}
	t4 := make([]byte, 4)
	le.PutUint32(t4, 3)
	t4 = append(t4, row4(tcpStateEstablished, 22, [4]byte{100, 101, 102, 103}, 50001)...)
	t4 = append(t4, row4(2 /* listen */, 22, [4]byte{}, 0)...)
	t4 = append(t4, row4(tcpStateEstablished, 443, [4]byte{1, 2, 3, 4}, 50002)...)
	got4, err := ParseTCP4Table(t4)
	if err != nil || !reflect.DeepEqual(got4, []TCPConn{{Remote: "100.101.102.103", Port: 50001}}) {
		t.Fatalf("IPv4: %v %v", got4, err)
	}
	row6 := make([]byte, tcp6RowSize)
	copy(row6[20:], port(22))
	copy(row6[24:], net.ParseIP("fd7a:115c:a1e0::5"))
	copy(row6[44:], port(50003))
	le.PutUint32(row6[48:], tcpStateEstablished)
	t6 := append([]byte{1, 0, 0, 0}, row6...)
	got6, err := ParseTCP6Table(t6)
	if err != nil || !reflect.DeepEqual(got6, []TCPConn{{Remote: "fd7a:115c:a1e0::5", Port: 50003}}) {
		t.Fatalf("IPv6: %v %v", got6, err)
	}
	// A table shorter than its count is an error, never a short list.
	if _, err := ParseTCP4Table(t4[:len(t4)-1]); err == nil {
		t.Fatal("a truncated IPv4 table parsed")
	}
	if _, err := ParseTCP6Table(t6[:10]); err == nil {
		t.Fatal("a truncated IPv6 table parsed")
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
