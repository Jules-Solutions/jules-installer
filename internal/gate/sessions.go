package gate

import (
	"fmt"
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

// SessionImages are the process images of a session's sshd. Windows' inbox
// OpenSSH 9.5 runs sessions in sshd.exe; OpenSSH 9.8 and later split them
// into sshd-session.exe. Prototype row P7 records what the VM runs.
var SessionImages = []string{"sshd.exe", "sshd-session.exe"}

// Proc is one process from the process list.
type Proc struct {
	PID     uint32
	PPID    uint32
	Image   string // base name, any case
	UserSID string // the token's user; empty if unreadable
	Started time.Time
}

// SupportSessions finds the sessions of jules-support in a process list. A
// session's root is an sshd process running as jules-support whose parent
// is not one (the parent is the service's sshd, running as SYSTEM). Per
// session there is one root, with children: more sshd, conhost, the shell.
func SupportSessions(procs []Proc, supportSID string) []Conn {
	byPID := make(map[uint32]Proc, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	isSessionSshd := func(p Proc) bool {
		return p.UserSID == supportSID && supportSID != "" && contains(SessionImages, strings.ToLower(p.Image))
	}
	var out []Conn
	for _, p := range procs {
		if !isSessionSshd(p) {
			continue
		}
		if parent, ok := byPID[p.PPID]; ok && isSessionSshd(parent) {
			continue
		}
		out = append(out, Conn{ID: sessionID(p), From: p.Started})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// sessionID identifies a session by its root process id and start time, so
// a reused process id is a new session.
func sessionID(p Proc) string {
	return strconv.FormatUint(uint64(p.PID), 10) + "@" + strconv.FormatInt(p.Started.UnixNano(), 10)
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

// IsSessionImage reports whether a process image is one the session watch
// attributes by its token user.
func IsSessionImage(image string) bool { return contains(SessionImages, strings.ToLower(image)) }

// SessionUsersRead fails when a session image still running has no user: a
// session the gate cannot attribute is a session it cannot see, so the read
// counts as unreadable and the watch counts it toward DeafAfter. A process
// that ended between the snapshot and the token read is no blind spot.
func SessionUsersRead(procs []Proc, alive func(pid uint32) bool) error {
	for _, p := range procs {
		if IsSessionImage(p.Image) && p.UserSID == "" && alive(p.PID) {
			return fmt.Errorf("the user of %s (%d) is unreadable", p.Image, p.PID)
		}
	}
	return nil
}
