package gate

import (
	"strings"
	"testing"
)

var testID = Identity{OwnerSID: "S-1-5-21-1000-2000-3000-1001", SupportSID: "S-1-5-21-1000-2000-3000-1005"}

// The deny side: jules-support may end a grant, never extend it, change the
// mode, repair or remove; anyone else gets nothing.
func TestAuthorizeDeny(t *testing.T) {
	for _, cmd := range []Command{CmdOpen, CmdMode, CmdRepair, CmdRemove, CmdLock, CmdHistory, CmdHeartbeat, CmdAbsenceAck} {
		if d := Authorize(CallerSupport, cmd); d.Allowed {
			t.Errorf("jules-support allowed %s", cmd)
		}
	}
	for _, cmd := range AllCommands {
		if d := Authorize(CallerOther, cmd); d.Allowed {
			t.Errorf("another account allowed %s", cmd)
		}
	}
	// Her helper's commands come from her session only.
	for _, cmd := range []Command{CmdHeartbeat, CmdAbsenceAck} {
		if d := Authorize(CallerOtherAdmin, cmd); d.Allowed {
			t.Errorf("another administrator allowed her helper's %s", cmd)
		}
	}
	// "fertig" is Jules's word; her way to end access is "lock".
	if d := Authorize(CallerOwner, CmdFertig); d.Allowed {
		t.Error("her account allowed fertig")
	}
	// The guard asks for the status only.
	for _, cmd := range AllCommands {
		if d := Authorize(CallerSystem, cmd); d.Allowed != (cmd == CmdStatus) || d.Logged {
			t.Errorf("LocalSystem %s: %+v, want status only and never logged", cmd, d)
		}
	}
}

// The permit side, with inputs from the code's own lists: what each class
// may send, exactly.
func TestAuthorizePermit(t *testing.T) {
	want := map[CallerClass][]Command{
		CallerOwner:      append(append([]Command{}, windowCommands...), helperCommands...),
		CallerOtherAdmin: windowCommands,
		CallerSupport:    supportCommands,
		CallerSystem:     systemCommands,
		CallerOther:      nil,
	}
	for _, class := range AllCallerClasses {
		for _, cmd := range AllCommands {
			d := Authorize(class, cmd)
			if d.Allowed != contains(want[class], cmd) {
				t.Errorf("%s %s: allowed %t, want %t", class, cmd, d.Allowed, contains(want[class], cmd))
			}
			if d.Logged != (class == CallerOtherAdmin && d.Allowed) {
				t.Errorf("%s %s: logged %t; only another administrator's commands are logged", class, cmd, d.Logged)
			}
		}
	}
	if !contains(supportCommands, CmdFertig) || !contains(supportCommands, CmdStatus) {
		t.Fatal("jules-support must be able to send status and fertig")
	}
	for _, cmd := range []Command{CmdStatus, CmdOpen, CmdLock, CmdHistory, CmdMode, CmdRepair, CmdRemove} {
		if !Authorize(CallerOwner, cmd).Allowed {
			t.Errorf("her account refused %s", cmd)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		sid      string
		elevated bool
		want     CallerClass
	}{
		// jules-support is an administrator; the SID wins over the group.
		{testID.SupportSID, true, CallerSupport},
		{testID.SupportSID, false, CallerSupport},
		// Her own account, elevated or not.
		{testID.OwnerSID, false, CallerOwner},
		{testID.OwnerSID, true, CallerOwner},
		// Another account: an administrator only when elevated.
		{"S-1-5-21-1000-2000-3000-1010", true, CallerOtherAdmin},
		{"S-1-5-21-1000-2000-3000-1010", false, CallerOther},
		{"", true, CallerOther},
		// LocalSystem holds Administrators too; it is the guard, not her IT.
		{LocalSystemSID, true, CallerSystem},
	}
	for _, tc := range cases {
		if got := Classify(testID, tc.sid, tc.elevated); got != tc.want {
			t.Errorf("Classify(%q, elevated %t) = %s, want %s", tc.sid, tc.elevated, got, tc.want)
		}
	}
	// An identity with no SIDs set never makes an empty caller her or him.
	if got := Classify(Identity{}, "", false); got != CallerOther {
		t.Errorf("empty identity, empty caller: %s, want other", got)
	}
}

func TestPipeSDDL(t *testing.T) {
	s, err := PipeSDDL(testID)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"D:P", "(A;;GA;;;SY)", "(A;;" + pipeAccess + ";;;BA)", "(A;;" + pipeAccess + ";;;" + testID.OwnerSID + ")", "(A;;" + pipeAccess + ";;;" + testID.SupportSID + ")"} {
		if !strings.Contains(s, part) {
			t.Errorf("SDDL %s lacks %s", s, part)
		}
	}
	// Nothing for Everyone, Authenticated Users or Users.
	for _, bad := range []string{";;;WD)", ";;;AU)", ";;;BU)"} {
		if strings.Contains(s, bad) {
			t.Errorf("SDDL %s grants %s", s, bad)
		}
	}
	// A value that is not a SID never reaches the SDDL.
	for _, id := range []Identity{
		{OwnerSID: "S-1-5-21-1)(A;;GA;;;WD", SupportSID: testID.SupportSID},
		{OwnerSID: testID.OwnerSID, SupportSID: ""},
		{OwnerSID: "Anna", SupportSID: testID.SupportSID},
	} {
		if _, err := PipeSDDL(id); err == nil {
			t.Errorf("PipeSDDL(%+v) accepted a value that is not a SID", id)
		}
	}
}

func TestCommandsKnown(t *testing.T) {
	for _, c := range AllCommands {
		if !c.Known() {
			t.Errorf("%s not known", c)
		}
	}
	if Command("shell").Known() {
		t.Error("an invented command is known")
	}
	// Every command is in exactly one of the lists the policy uses, or in
	// both window and support lists (status).
	for _, c := range AllCommands {
		if !contains(windowCommands, c) && !contains(helperCommands, c) && !contains(supportCommands, c) {
			t.Errorf("%s is in no caller's list", c)
		}
	}
}
