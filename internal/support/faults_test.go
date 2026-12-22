package support

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

// The rule for everything here: every failure ends with the PC closed, and "removed" is never said of a PC that is not
// as it was. The tests below do not pick the places where something may go wrong: they cut the power before, and fail,
// every single call that a setup and a removal make.

// pcs are the machines setup meets.
var pcs = map[string]func(*testing.T) *fake{
	"fresh": newFake,
	"client folder": func(t *testing.T) *fake { // Windows' SSH client has made %ProgramData%\ssh, empty
		f := newFake(t)
		f.sshDir = true
		return f
	},
	"own OpenSSH":    ownOpenSSH,
	"unused OpenSSH": unusedOpenSSH,
}

// protected fails unless what keeps the access shut is in place: always, or only as far as setup got (setting up).
func protected(t *testing.T, f *fake) {
	t.Helper()
	if !f.services[gate.SshdService].Running {
		return
	}
	if !strings.Contains(string(f.sshFiles[SshdConfigFile]), HeadBegin) || !f.rules[gate.BlockRuleName].Enabled ||
		f.tasks[TaskFolder][GuardTaskName] == "" || !f.services[gate.ServiceName].Exists {
		t.Errorf("sshd runs, and not everything that keeps the access shut is there:\n%s", f.state())
	}
}

// shut fails if sshd runs, or if the block rule is there and off.
func shut(t *testing.T, f *fake) {
	t.Helper()
	if st := f.services[gate.SshdService]; st.Running {
		t.Errorf("sshd runs: %+v", st)
	}
	if r := f.rules[gate.BlockRuleName]; r.Exists && !r.Enabled {
		t.Error("the block rule is off")
	}
}

// Setup, with the power cut before each call in turn (review finding 4). After the restart the PC is closed; a second
// setup finishes; and a removal leaves the PC exactly as it was before, whichever of the two comes next.
func TestPowerCutAnywhereInSetup(t *testing.T) {
	for name, pc := range pcs {
		t.Run(name, func(t *testing.T) {
			f := pc(t)
			if _, err := runSetup(t, f, setupArgs()); err != nil {
				t.Fatal(err)
			}
			n := len(f.calls)
			for at := 1; at <= n; at++ {
				for _, again := range []bool{true, false} {
					f := pc(t)
					before := f.state()
					f.cutAt = at
					var last string
					if !f.cut(func() {
						defer func() { last = f.calls[len(f.calls)-1] }()
						runSetup(t, f, setupArgs())
					}) {
						t.Fatalf("no cut at call %d", at)
					}
					where := fmt.Sprintf("cut at call %d (%s), setup again %v", at, last, again)
					shut(t, f)
					if again {
						if _, err := runSetup(t, f, setupArgs()); err != nil {
							t.Fatalf("%s: %v", where, err)
						}
						shut(t, f)
					}
					reps, _ := runRemoval(t, f)
					if anyFailed(reps) {
						t.Fatalf("%s: removal %v", where, reps)
					}
					if after := f.state(); after != before {
						t.Fatalf("%s: not as before.\nbefore:\n%s\nafter:\n%s", where, before, after)
					}
				}
			}
			t.Logf("%d calls cut", n)
		})
	}
}

// Setup, with each call failing in turn. The PC ends closed, a setup run again finishes, and a removal undoes it all.
func TestEachCallOfSetupFails(t *testing.T) {
	for name, pc := range pcs {
		t.Run(name, func(t *testing.T) {
			f := pc(t)
			if _, err := runSetup(t, f, setupArgs()); err != nil {
				t.Fatal(err)
			}
			n, failed := len(f.calls), 0
			for at := 1; at <= n; at++ {
				f := pc(t)
				before := f.state()
				f.failAt = at
				if _, err := runSetup(t, f, setupArgs()); err != nil {
					failed++
				}
				where := fmt.Sprintf("call %d (%s) fails", at, f.calls[at-1])
				shut(t, f)
				if st := f.services[gate.SshdService]; f.called("AddCapability") && st.Exists && !held(st) {
					t.Errorf("%s: sshd can be started without the gate: %+v", where, st)
				}
				f.failAt, f.calls = 0, nil
				if _, err := runSetup(t, f, setupArgs()); err != nil {
					t.Fatalf("%s: setup again: %v", where, err)
				}
				if reps, _ := runRemoval(t, f); anyFailed(reps) || f.state() != before {
					t.Fatalf("%s: removal %v\nbefore:\n%s\nafter:\n%s", where, reps, before, f.state())
				}
			}
			if failed < n-5 { // the gate is asked for its state more than once, so one failed answer passes
				t.Errorf("only %d of %d failing calls failed the setup", failed, n)
			}
		})
	}
}

// The removal, with the access open and each call failing in turn, or the power cut before it. Either the report names
// a failed step, or the PC is as it was before setup. While sshd runs, what keeps the access shut stays. And a second
// removal always finishes.
func TestFaultsAnywhereInTheRemoval(t *testing.T) {
	for name, pc := range pcs {
		t.Run(name, func(t *testing.T) {
			set := func() (*fake, string) {
				f := pc(t)
				before := f.state()
				if _, err := runSetup(t, f, setupArgs()); err != nil {
					t.Fatal(err)
				}
				f.open()
				f.procs, f.calls = 1, nil
				return f, before
			}
			f, _ := set()
			runRemoval(t, f)
			n := len(f.calls)
			for at := 1; at <= n; at++ {
				f, before := set()
				f.failAt = at
				reps, _ := runRemoval(t, f)
				where := fmt.Sprintf("call %d (%s) fails", at, f.calls[at-1])
				protected(t, f)
				if !anyFailed(reps) && f.state() != before {
					t.Fatalf("%s: no step is reported failed, and the PC is not as before.\nbefore:\n%s\nafter:\n%s", where, before, f.state())
				}
				f.failAt, f.calls = 0, nil
				if reps, _ := runRemoval(t, f); anyFailed(reps) || f.state() != before {
					t.Fatalf("%s: a second removal %v\nbefore:\n%s\nafter:\n%s", where, reps, before, f.state())
				}

				f, before = set()
				f.cutAt = at
				if !f.cut(func() { runRemoval(t, f) }) {
					t.Fatalf("no cut at call %d", at)
				}
				if f.services[gate.SshdService].Running {
					t.Errorf("cut at call %d: sshd runs after the restart", at)
				}
				if reps, _ := runRemoval(t, f); anyFailed(reps) || f.state() != before {
					t.Fatalf("cut at call %d: a second removal %v\nbefore:\n%s\nafter:\n%s", at, reps, before, f.state())
				}
			}
			t.Logf("%d calls failed and cut", n)
		})
	}
}

// refusedWith fails unless setup refused with this reason, in the catalog's words, before it changed anything.
func refusedWith(t *testing.T, f *fake, err error, key string) {
	t.Helper()
	var x *Refused
	if !errors.As(err, &x) || x.Key != key || x.Line().TextKey != "engine.support.abgelehnt."+key {
		t.Fatalf("err %v, want the refusal %q", err, key)
	}
	for _, c := range f.calls {
		for _, effect := range []string{"Set", "Add", "Create", "Write", "Prepare", "Stop", "Start", "Remove", "Delete", "Register", "Make", "End"} {
			if strings.HasPrefix(c, effect) {
				t.Errorf("%q before the refusal", c)
			}
		}
	}
}

// Every reason to refuse is found while nothing is changed yet (review findings 2, 5, 6b, 10).
func TestSetupRefusesBeforeItChangesAnything(t *testing.T) {
	for name, c := range map[string]struct {
		key string
		do  func(*fake)
	}{
		"a comma in her account name": {"kontoname", func(f *fake) { delete(f.users, herName); f.users["muster, anna"] = herSID }},
		"her sshd runs": {"ssh_laeuft", func(f *fake) {
			f.services[gate.SshdService] = ServiceState{Exists: true, Running: true, StartType: "manual"}
		}},
		"her sshd starts with Windows": {"ssh_laeuft", func(f *fake) {
			f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "automatic"}
		}},
		"her sshd lies in an open folder": {"ssh_programm", func(f *fake) {
			f.services[gate.SshdService] = ServiceState{Exists: true, StartType: "manual"}
			f.sshdAt = `C:\OpenSSH\sshd.exe`
		}},
		"an ordinary user owns the ssh folder": {"ssh_ordner", func(f *fake) { f.sshDirErr = errors.New("belongs to S-1-5-21-1") }},
		"her sshd listens on another port":     {"ssh_einstellung", func(f *fake) { f.sshFiles[SshdConfigFile] = []byte("Port 2222\n") }},
		"the firewall is off":                  {"firewall_aus", func(f *fake) { f.firewallOff = []string{"Public"} }},
		"another rule opens port 22":           {"firewall_regel", func(f *fake) { f.otherRules = []string{"My SSH"} }},
	} {
		t.Run(name, func(t *testing.T) {
			f := ownOpenSSH(t)
			c.do(f)
			before := f.state()
			_, err := runSetup(t, f, setupArgs())
			refusedWith(t, f, err, c.key)
			if f.state() != before {
				t.Errorf("before:\n%s\nafter:\n%s", before, f.state())
			}
			if c.key == "firewall_regel" && !strings.Contains(err.Error(), "My SSH") {
				t.Errorf("the rule is not named: %v", err)
			}
		})
	}
	// permit: a PC with its own OpenSSH, stopped, is taken; and a second setup is not refused for its own sshd
	f := ownOpenSSH(t)
	for i := 0; i < 2; i++ {
		if _, err := runSetup(t, f, setupArgs()); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
		f.open()
	}
}

// Local Windows accounts often carry a full name (review finding 5).
func TestSetupTakesOrdinaryAccountNames(t *testing.T) {
	for _, her := range []string{"anna", "anna müller", "anna muster", "jürg", "o'neil", `AzureAD\\AnnaMuster`, "anna.muster", "Анна"} {
		f := newFake(t)
		delete(f.users, herName)
		f.users[her] = herSID
		if _, err := runSetup(t, f, setupArgs()); err != nil {
			t.Errorf("%q: %v", her, err)
		}
		if !f.called("SshdEffective " + her + " ") {
			t.Errorf("%q: sshd is not asked about this name", her)
		}
	}
	for _, bad := range []string{"", "a,b", "a\"b", "a\nb"} {
		if CheckSSHUserName(bad) == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
}

// What sshd answers for a connection decides, from every address in ConnectionAddrs and for both accounts (review
// findings 9, 14 M4 and M5).
func TestSetupJudgesWhatSshdAnswers(t *testing.T) {
	// a Match Address block may hold for the tailnet alone: one address of each of its ranges is asked about
	for _, r := range append([]string{"127.0.0.0/8"}, BlockRemote...) {
		if p := netip.MustParsePrefix(r); !slices.ContainsFunc(ConnectionAddrs, func(a string) bool { return p.Contains(netip.MustParseAddr(a)) }) {
			t.Errorf("sshd is asked about %v: none in %s", ConnectionAddrs, r)
		}
	}
	for _, addr := range ConnectionAddrs {
		for _, user := range []string{SupportUser, herName} {
			f := newFake(t)
			f.effective = func(u, a string, e Effective) {
				if u == user && a == addr {
					e["allowusers"] = []string{SupportUser + " " + herName}
				}
			}
			if _, err := runSetup(t, f, setupArgs()); err == nil || !strings.Contains(err.Error(), "step wirksam:") {
				t.Errorf("%s from %s: %v", user, addr, err)
			}
			shut(t, f)
		}
	}
}

// The block rule is read once more after the gate has started (review finding 14, M20).
func TestSetupReadsTheBlockRuleAfterTheGateStarts(t *testing.T) {
	f := newFake(t)
	now, sleep := testClock()
	x := Setup{M: f, Key: f.key, Now: now, Sleep: sleep}
	if err := x.Prepare(context.Background(), nil, herContext()); err != nil {
		t.Fatal(err)
	}
	m := &ruleOffAfterStart{fake: f}
	x.M = m
	var out lines
	if err := x.Run(context.Background(), setupArgs(), herContext(), out.emit); err == nil || !strings.Contains(err.Error(), "the block rule is not on") {
		t.Fatalf("err %v", err)
	}
	if !f.rules[gate.BlockRuleName].Enabled {
		t.Error("the block rule is still off after the failed setup")
	}
}

// ruleOffAfterStart is a machine whose block rule goes off when the gate answers, while the gate says zu.
type ruleOffAfterStart struct{ *fake }

func (m *ruleOffAfterStart) GateStatus() (gate.Response, error) {
	resp, err := m.fake.GateStatus()
	if resp.Healthy {
		r := m.rules[gate.BlockRuleName]
		r.Enabled = false
		m.rules[gate.BlockRuleName] = r
	}
	return resp, err
}

// A setup run while her grant is open ends it: the PC is closed after every setup, and "zu" is said by a gate whose
// watch is healthy, not by one that has just started (review finding 11). The visits she can look up stay.
func TestSetupAgainEndsAnOpenGrant(t *testing.T) {
	f := installed(t)
	f.open()
	b := strings.Replace(string(f.gateFiles[GateStateFile]), `"history":[]`, `"history":[{"from":"2026-12-01T08:00:00Z","to":"2026-12-01T09:00:00Z","conns":[],"seen_live":true,"ended_away":false,"acked":true}]`, 1)
	b = strings.Replace(b, `"grant":true`, `"grant":true,"visit":{"from":"2026-12-13T07:00:00Z","conns":[{"id":"x","remote":"100.64.0.9","from":"2026-12-13T07:00:00Z"}],"seen_live":true,"ended_away":false,"acked":false}`, 1)
	f.gateFiles[GateStateFile] = []byte(b)
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	shut(t, f)
	for i := 0; i < 3; i++ {
		if resp, err := f.GateStatus(); err != nil || resp.State != gate.Zu || resp.Granted {
			t.Fatalf("a moment later the gate is %+v (%v)", resp, err)
		}
	}
	if s := string(f.gateFiles[GateStateFile]); strings.Count(s, `"from"`) != 3 || strings.Contains(s, `"visit"`) || strings.Contains(s, "0001-01-01") {
		t.Errorf("the visits after the setup:\n%s", s)
	}
	// a gate that never gets healthy is no zu
	f = newFake(t)
	f.fail["GateStatus"] = errors.New("no answer")
	if _, err := runSetup(t, f, setupArgs()); err == nil || !strings.Contains(err.Error(), "healthy") {
		t.Fatalf("err %v", err)
	}
}

// Any signed-in user may create a folder and tasks below the scheduler's root. The guard never lies in one of theirs.
func TestSetupMakesTheTaskFolderItself(t *testing.T) {
	f := newFake(t)
	f.tasks[TaskFolder] = map[string]string{GuardTaskName: "<Task>theirs</Task>", "x’; calc; ‘": "<Task/>"}
	f.loose[TaskFolder] = true
	if _, err := runSetup(t, f, setupArgs()); err != nil {
		t.Fatal(err)
	}
	if f.loose[TaskFolder] || len(f.tasks[TaskFolder]) != 1 || strings.Contains(f.tasks[TaskFolder][GuardTaskName], "theirs") {
		t.Errorf("folder loose %v, tasks %v", f.loose[TaskFolder], f.tasks[TaskFolder])
	}
}
