package gate

import "testing"

// Her helper cannot read the gate's config: every answer carries her form
// of address from it (t31), also a refusal.
func TestResponseCarriesAddress(t *testing.T) {
	sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
	st := &memStore{rec: Record{V: RecordVersion, Mode: ModeAufAnfrage}, has: true}
	e, err := NewEngine(Config{Identity: testID, Offered: []Mode{ModeAufAnfrage}, Baseline: setupFingerprint(), Address: "sie"},
		sys, st, (&clock{t: t0}).now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	defer settle(e, sys)
	for _, c := range []struct {
		who Caller
		req Request
	}{
		{owner, Request{Cmd: CmdHeartbeat}},
		{owner, Request{Cmd: CmdStatus}},
		{Caller{SID: testID.SupportSID, Class: CallerSupport}, Request{Cmd: CmdOpen}},
	} {
		if r, _ := e.Command(c.who, c.req); r.Address != "sie" {
			t.Errorf("%s from %s: address %q, want sie", c.req.Cmd, c.who.Class, r.Address)
		}
	}
}
