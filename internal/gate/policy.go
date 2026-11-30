package gate

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

// Command is a pipe command.
type Command string

const (
	CmdStatus  Command = "status"
	CmdOpen    Command = "open" // "Jules hereinlassen"
	CmdLock    Command = "lock" // "Sperren", or the banner's "Trennen" (args reason=trennen)
	CmdHistory Command = "history"
	CmdMode    Command = "mode"   // args mode=auf-anfrage|staendig
	CmdRepair  Command = "repair" // after a tamper finding
	CmdRemove  Command = "remove" // "Fernwartung entfernen": closes, then the elevated removal runs
	CmdFertig  Command = "fertig" // Jules declares the work done
	// Her helper's own commands, not in her window.
	CmdHeartbeat  Command = "heartbeat"   // every HeartbeatEvery; args banner=shown while the banner is up and topmost
	CmdAbsenceAck Command = "absence-ack" // she closed the "Jules war verbunden" window
)

// AllCommands is every command the pipe knows. Tests take their inputs from it.
var AllCommands = []Command{
	CmdStatus, CmdOpen, CmdLock, CmdHistory, CmdMode, CmdRepair, CmdRemove, CmdFertig,
	CmdHeartbeat, CmdAbsenceAck,
}

// windowCommands are the commands of her window (support-gate.md, Trust
// boundary, the pipe): she and the other local administrators may send them.
// "fertig" is Jules's word, not hers; her way to end access is "lock".
var windowCommands = []Command{CmdStatus, CmdOpen, CmdLock, CmdHistory, CmdMode, CmdRepair, CmdRemove}

// helperCommands come only from her own session.
var helperCommands = []Command{CmdHeartbeat, CmdAbsenceAck}

// supportCommands are all jules-support may send: through the pipe he can end
// a grant, never extend it, change the mode, repair or remove.
var supportCommands = []Command{CmdStatus, CmdFertig}

// Known reports whether c is a command of the pipe.
func (c Command) Known() bool { return contains(AllCommands, c) }

// CallerClass is who is on the other end of the pipe.
type CallerClass string

const (
	// CallerOwner: her installing SID.
	CallerOwner CallerClass = "owner"
	// CallerOtherAdmin: another local administrator, with an elevated token (her IT on a managed PC).
	CallerOtherAdmin CallerClass = "other-admin"
	// CallerSupport: the account jules-support, admin or not.
	CallerSupport CallerClass = "support"
	// CallerSystem: LocalSystem, which is the guard task asking whether the gate answers.
	CallerSystem CallerClass = "system"
	// CallerOther: anyone else ("Besucher").
	CallerOther CallerClass = "other"
)

// AllCallerClasses is every class. Tests take their inputs from it.
var AllCallerClasses = []CallerClass{CallerOwner, CallerOtherAdmin, CallerSupport, CallerSystem, CallerOther}

// LocalSystemSID is the SID of LocalSystem.
const LocalSystemSID = "S-1-5-18"

// systemCommands: the guard task only asks for the status, every minute,
// and is not logged as an administrator's action.
var systemCommands = []Command{CmdStatus}

// Identity names the two accounts the gate knows, written at setup.
type Identity struct {
	OwnerSID   string `json:"owner_sid"`
	SupportSID string `json:"support_sid"`
}

// Classify sorts a caller by its token's user SID and whether the token
// holds the Administrators group enabled. jules-support is checked first: it
// is an administrator, and the pipe checks the SID, not only the group.
func Classify(id Identity, callerSID string, elevatedAdmin bool) CallerClass {
	switch {
	case callerSID == "":
		return CallerOther
	case callerSID == id.SupportSID:
		return CallerSupport
	case callerSID == id.OwnerSID:
		return CallerOwner
	case callerSID == LocalSystemSID:
		return CallerSystem
	case elevatedAdmin:
		return CallerOtherAdmin
	default:
		return CallerOther
	}
}

// Decision is the answer to one command from one caller.
type Decision struct {
	Allowed bool
	Logged  bool // written to the history she sees: another administrator acted
}

// Authorize decides whether a caller of class c may send cmd.
func Authorize(c CallerClass, cmd Command) Decision {
	switch c {
	case CallerOwner:
		return Decision{Allowed: contains(windowCommands, cmd) || contains(helperCommands, cmd)}
	case CallerOtherAdmin:
		ok := contains(windowCommands, cmd)
		return Decision{Allowed: ok, Logged: ok}
	case CallerSupport:
		return Decision{Allowed: contains(supportCommands, cmd)}
	case CallerSystem:
		return Decision{Allowed: contains(systemCommands, cmd)}
	default:
		return Decision{}
	}
}

var sidPattern = regexp.MustCompile(`^S-1-\d+(-\d+)+$`)

// ValidSID reports whether s looks like a SID string, so it can go into an SDDL.
func ValidSID(s string) bool { return sidPattern.MatchString(s) }

// accountSIDPattern: a user account, local or domain (S-1-5-21-…), or an
// Entra account (S-1-12-1-…). Well-known SIDs (LocalSystem, groups) are
// not accounts the gate may name as her or as jules-support.
var accountSIDPattern = regexp.MustCompile(`^S-1-(5-21|12-1)(-\d+){2,}$`)

// ValidAccountSID reports whether s is the SID of a user account.
func ValidAccountSID(s string) bool { return accountSIDPattern.MatchString(s) }

// pipeAccess is the access the pipe grants to everyone but SYSTEM: read,
// write and synchronize, without FILE_CREATE_PIPE_INSTANCE, which GRGW
// would include, so no caller can add a server instance of the gate's name.
const pipeAccess = "0x12019b"

// ValidAddressSpec reports whether s is an IP address, a CIDR, or a range
// "a-b" of two addresses: the only forms a firewall rule's remote address
// takes from the gate.
func ValidAddressSpec(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	if _, _, err := net.ParseCIDR(s); err == nil {
		return true
	}
	if a, b, ok := strings.Cut(s, "-"); ok {
		return net.ParseIP(a) != nil && net.ParseIP(b) != nil
	}
	return false
}

// PipeSDDL is the pipe's security descriptor: SYSTEM full control, the
// Administrators group, and her SID and jules-support's SID by name, read and
// write. Both are named because a filtered administrator token (her own
// unelevated session, and jules-support if prototype row P3 shows SSH key
// sessions unelevated) holds Administrators only as deny-only. Everyone else
// is refused by the DACL before the gate reads a byte; the gate then checks
// each command against the caller's SID (Authorize).
func PipeSDDL(id Identity) (string, error) {
	if !ValidAccountSID(id.OwnerSID) {
		return "", fmt.Errorf("owner SID %q is not an account's SID", id.OwnerSID)
	}
	if !ValidAccountSID(id.SupportSID) {
		return "", fmt.Errorf("support SID %q is not an account's SID", id.SupportSID)
	}
	return "D:P(A;;GA;;;SY)(A;;" + pipeAccess + ";;;BA)(A;;" + pipeAccess + ";;;" + id.OwnerSID + ")(A;;" + pipeAccess + ";;;" + id.SupportSID + ")", nil
}

func contains[T comparable](xs []T, x T) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
