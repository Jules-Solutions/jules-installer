package gate

import (
	"errors"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SupportUser is the only account sshd lets in (AllowUsers).
const SupportUser = "jules-support"

// Accepted is a parsed OpenSSH accept line.
type Accepted struct {
	User   string
	Remote string
	Port   int
}

// acceptedLine matches the OpenSSH/Operational line of a key login
// (support study, section 2: "Accepted publickey for <user> from <ip> port
// <port> ssh2: <key>"). Prototype row P7 records the verbatim text and event
// id on the VM; that text joins the test.
var acceptedLine = regexp.MustCompile(`^(?:sshd: )?Accepted publickey for (\S+) from (\S+) port (\d+) ssh2\b`)

// ParseAccepted parses an accept line. It accepts only public-key logins
// with a valid address and port.
func ParseAccepted(line string) (Accepted, bool) {
	m := acceptedLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return Accepted{}, false
	}
	if net.ParseIP(m[2]) == nil {
		return Accepted{}, false
	}
	port, err := strconv.Atoi(m[3])
	if err != nil || port < 1 || port > 65535 {
		return Accepted{}, false
	}
	return Accepted{User: m[1], Remote: m[2], Port: port}, true
}

// Proc is one process from the process list (the close's sweep reads it).
type Proc struct {
	PID     uint32
	PPID    uint32
	Image   string // base name, any case
	UserSID string // the token's user; empty if unreadable
	Started time.Time
}

// SSHPort is sshd's port.
const SSHPort = 22

// TCPConn is one established inbound TCP connection to SSHPort.
type TCPConn struct {
	Remote string // the remote address, normalized (NormalizeIP)
	Port   int    // the remote (source) port
}

// Key identifies a connection by its remote address and source port.
func (c TCPConn) Key() string { return connKey(c.Remote, c.Port) }

func connKey(ip string, port int) string {
	return net.JoinHostPort(NormalizeIP(ip), strconv.Itoa(port))
}

// NormalizeIP writes an address the same way whichever source it comes
// from: IPv4 (also IPv4-mapped IPv6) dotted, IPv6 in its canonical form.
func NormalizeIP(s string) string {
	ip := net.ParseIP(s)
	if ip == nil {
		return s
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

// UnconfirmedAfter: an established connection to port 22 this old without
// an accept line counts as a session (r2 review findings 2 and 11): one that
// predates the gate's first read, or one the event channel missed. Longer
// than authentication takes (the accept event comes about 1 s after the
// connect, P7), so a probe or a refused key never counts.
const UnconfirmedAfter = 15 * time.Second

// Sessions finds jules-support's sessions (support-gate.md r5, States,
// "verbunden", from prototype rows P7 and P8): an established connection to
// port 22, confirmed by an accept line for jules-support from that address
// and source port, starting when the accept line was read. A connection
// without one counts once it has been established UnconfirmedAfter (seen
// since firstSeen), flagged NoAccept. A session ends when its connection ends.
func Sessions(conns []TCPConn, confirmed, firstSeen map[string]time.Time, now time.Time) []Conn {
	var out []Conn
	for _, c := range conns {
		k := c.Key()
		if at, ok := confirmed[k]; ok {
			out = append(out, Conn{ID: k, Remote: NormalizeIP(c.Remote), From: at})
			continue
		}
		if seen, ok := firstSeen[k]; ok && now.Sub(seen) >= UnconfirmedAfter {
			out = append(out, Conn{ID: k, Remote: NormalizeIP(c.Remote), From: seen, NoAccept: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// DiffSessions compares two readings: the sessions that appeared and the
// ones that are gone.
func DiffSessions(prev, cur []Conn) (started, ended []Conn) {
	in := func(xs []Conn, id string) bool {
		for _, x := range xs {
			if x.ID == id {
				return true
			}
		}
		return false
	}
	for _, c := range cur {
		if !in(prev, c.ID) {
			started = append(started, c)
		}
	}
	for _, p := range prev {
		if !in(cur, p.ID) {
			ended = append(ended, p)
		}
	}
	return started, ended
}

// ErrNoSupportSID: jules-support's processes cannot be told apart, so none
// is ended (r2 review finding 1).
var ErrNoSupportSID = errors.New("jules-support's SID is unknown: no process is ended")

// SupportPIDs picks jules-support's processes from a process list. Without
// a valid account SID it picks none. A process whose user is unreadable is
// never a match, and neither are the idle and system processes.
func SupportPIDs(procs []Proc, supportSID string) ([]Proc, error) {
	if !ValidAccountSID(supportSID) {
		return nil, ErrNoSupportSID
	}
	var out []Proc
	for _, p := range procs {
		if p.PID == 0 || p.PID == 4 || p.UserSID == "" || p.UserSID != supportSID {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}
