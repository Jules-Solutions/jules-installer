//go:build windows

package gate

import (
	"testing"

	"golang.org/x/sys/windows"
)

// Finding 9: the map from WTS session events to her presence.
func TestPresenceOf(t *testing.T) {
	cases := []struct {
		ev             uint32
		present, known bool
	}{
		{windows.WTS_SESSION_LOGON, true, true},
		{windows.WTS_SESSION_UNLOCK, true, true},
		{windows.WTS_SESSION_LOGOFF, false, true},
		{windows.WTS_SESSION_LOCK, false, true},
		{windows.WTS_CONSOLE_DISCONNECT, false, true},
		{windows.WTS_REMOTE_DISCONNECT, false, true},
		// A connect is followed by an unlock when it matters; alone it says nothing.
		{windows.WTS_CONSOLE_CONNECT, false, false},
		{windows.WTS_REMOTE_CONNECT, false, false},
		{windows.WTS_SESSION_REMOTE_CONTROL, false, false},
		{windows.WTS_SESSION_CREATE, false, false},
		{windows.WTS_SESSION_TERMINATE, false, false},
	}
	for _, c := range cases {
		p, k := presenceOf(c.ev)
		if p != c.present || k != c.known {
			t.Errorf("event %#x: present %t known %t, want %t %t", c.ev, p, k, c.present, c.known)
		}
	}
}
