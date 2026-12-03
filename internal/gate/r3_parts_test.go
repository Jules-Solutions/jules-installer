package gate

import (
	"errors"
	"testing"
	"time"
)

// r2 review finding 1: without a valid account SID no process is picked;
// an unreadable user, the idle and the system process never are.
func TestSupportPIDs(t *testing.T) {
	procs := []Proc{
		{PID: 0, Image: "[System Process]"},
		{PID: 4, Image: "System", UserSID: testID.SupportSID},
		{PID: 10, Image: "unreadable.exe", UserSID: ""},
		{PID: 11, Image: "pwsh.exe", UserSID: testID.SupportSID},
		{PID: 12, Image: "explorer.exe", UserSID: testID.OwnerSID},
	}
	for _, bad := range []string{"", LocalSystemSID, "Anna", "S-1-5-21-1"} {
		if got, err := SupportPIDs(procs, bad); !errors.Is(err, ErrNoSupportSID) || len(got) != 0 {
			t.Errorf("SID %q: %v %v, want none and ErrNoSupportSID", bad, got, err)
		}
	}
	got, err := SupportPIDs(procs, testID.SupportSID)
	if err != nil || len(got) != 1 || got[0].PID != 11 {
		t.Fatalf("jules-support's processes: %v %v, want only 11", got, err)
	}
}

// r2 review findings 2 and 11: a connection without an accept line counts
// from UnconfirmedAfter on, flagged NoAccept; before that it does not.
func TestSessionsUnconfirmed(t *testing.T) {
	at := time.Date(2026, 12, 1, 22, 0, 0, 0, time.UTC)
	conns := []TCPConn{{Remote: testRemote, Port: 1}, {Remote: testRemote, Port: 2}}
	first := map[string]time.Time{
		connKey(testRemote, 1): at,
		connKey(testRemote, 2): at.Add(time.Second),
	}
	got := Sessions(conns, nil, first, at.Add(UnconfirmedAfter))
	if len(got) != 1 || got[0].ID != connKey(testRemote, 1) || !got[0].NoAccept || !got[0].From.Equal(at) {
		t.Fatalf("sessions %+v, want only port 1, NoAccept, from its first reading", got)
	}
	confirmed := map[string]time.Time{connKey(testRemote, 2): at}
	got = Sessions(conns, confirmed, first, at.Add(UnconfirmedAfter))
	if len(got) != 2 || got[1].NoAccept {
		t.Fatalf("sessions %+v, want both, port 2 confirmed", got)
	}
}
