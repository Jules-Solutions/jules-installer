//go:build windows

package gate

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// r2 review finding 1: the guard's machine view, built as runGuard builds
// it, ends nothing when jules-support cannot be resolved (as on any machine
// without the account). It never ends a process here: it refuses first.
func TestGuardSystemEndsNothingWithoutAccount(t *testing.T) {
	if id, err := supportIdentity(); err == nil {
		t.Skipf("this machine has a local %s account (%s); the refusal is not reachable here", SupportUser, id.SupportSID)
	}
	sys, err := guardSystem("")
	if err != nil {
		t.Fatal(err)
	}
	if sys.id.SupportSID != "" {
		t.Fatalf("guard identity %+v, want empty without the account", sys.id)
	}
	if err := sys.EndSupportProcesses(); !errors.Is(err, ErrNoSupportSID) {
		t.Fatalf("EndSupportProcesses with no SID: %v, want ErrNoSupportSID", err)
	}
	// The guard's reads work without the gate: sshd's state and a gate
	// that does not answer.
	g := winGuard{sys}
	if _, err := g.SshdRunning(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		t.Fatalf("SshdRunning: %v", err)
	}
	if svcPID, err := servicePID(ServiceName); err == nil && svcPID != 0 {
		t.Skip("the gate runs on this machine")
	}
	start := time.Now()
	if g.GateAnswers(500 * time.Millisecond) {
		t.Fatal("a gate answered on a machine without the gate")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("GateAnswers took %s", d)
	}
}

// r2 review finding 12: the pipe end to end on a private pipe name: the
// server classifies the caller from its token, the client checks the
// server's process, and the policy holds over the pipe.
func TestPipeRoundTrip(t *testing.T) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatal(err)
	}
	u, err := tok.GetTokenUser()
	tok.Close()
	if err != nil {
		t.Fatal(err)
	}
	me := u.User.Sid.String()
	if !ValidAccountSID(me) {
		t.Skipf("the test runs as %s, not an account", me)
	}
	id := Identity{OwnerSID: me, SupportSID: testID.SupportSID}
	sys := &fakeSystem{eventLogOn: true, observed: setupFingerprint()}
	e, err := NewEngine(Config{Identity: id, Offered: []Mode{ModeAufAnfrage}, Baseline: setupFingerprint()},
		sys, &memStore{rec: Record{V: RecordVersion, Mode: ModeAufAnfrage}, has: true}, (&clock{t: t0}).now, testTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	name := `\\.\pipe\JulesSupportGateTest-` + fmt.Sprint(os.Getpid())
	sddl, err := PipeSDDL(id)
	if err != nil {
		t.Fatal(err)
	}
	// The production DACL gives no one but SYSTEM the right to add a pipe
	// instance (r1 finding 4): this process, not SYSTEM, is refused a
	// second instance of a pipe created with it.
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	probe, err := windows.UTF16PtrFromString(name + "-dacl")
	if err != nil {
		t.Fatal(err)
	}
	first, err := windows.CreateNamedPipe(probe, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE, windows.PIPE_REJECT_REMOTE_CLIENTS, windows.PIPE_UNLIMITED_INSTANCES, 4096, 4096, 0, sa)
	if err != nil {
		t.Fatal(err)
	}
	second, err := windows.CreateNamedPipe(probe, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_REJECT_REMOTE_CLIENTS, windows.PIPE_UNLIMITED_INSTANCES, 4096, 4096, 0, nil)
	windows.CloseHandle(first)
	if err == nil {
		windows.CloseHandle(second)
		t.Fatal("a process other than SYSTEM added an instance to the gate's pipe")
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("a second instance: %v, want access denied", err)
	}
	// The test's server runs as this process, so it gets the right to add
	// instances; in production the server is SYSTEM, which PipeSDDL gives GA.
	p, err := newPipeServerAt(e, id, name, sddl+"(A;;GA;;;"+me+")")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- p.Serve() }()
	defer p.Stop()

	self := func() (uint32, error) { return uint32(os.Getpid()), nil }
	call := func(req Request, serverPID func() (uint32, error)) (Response, error) {
		var resp Response
		var err error
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			select {
			case serr := <-served:
				t.Fatalf("the pipe server stopped: %v", serr)
			default:
			}
			resp, err = callPipe(name, serverPID, req, time.Second)
			notYet := errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
			if err == nil || !notYet {
				return resp, err
			}
		}
		return resp, err
	}
	resp, err := call(Request{Cmd: CmdStatus}, self)
	if err != nil || !resp.OK || resp.State != Zu {
		t.Fatalf("status over the pipe: %+v %v, want ok and zu", resp, err)
	}
	// Her account may not send "fertig": refused through the real policy.
	if resp, err = call(Request{Cmd: CmdFertig}, self); err != nil || resp.OK || resp.ErrKey != ErrKeyNotAllowed {
		t.Fatalf("fertig from her account: %+v %v, want refused", resp, err)
	}
	// A server that is not the expected process is refused before a write.
	other := func() (uint32, error) { return uint32(os.Getpid()) + 1, nil }
	if _, err := call(Request{Cmd: CmdStatus}, other); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("a foreign server: %v, want refused", err)
	}
	select {
	case err := <-served:
		t.Fatalf("the pipe server stopped early: %v", err)
	default:
	}
	settle(e, sys)
}

// Contracts §6 (8b807f8): Repair changes only the rule named BlockRuleName.
// A foreign enabled allow rule for TCP 22 (OpenSSH-Server-In-TCP, hers,
// another program's) is read and shown by the tamper check, never changed:
// every cmdlet in Repair's script that changes a rule names the block rule,
// and none takes its rules from a pipeline.
func TestRepairLeavesForeignRulesAlone(t *testing.T) {
	script, err := repairRuleScript(Fingerprint{BlockEnabled: true, RuleRemote: []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}})
	if err != nil {
		t.Fatal(err)
	}
	calls := regexp.MustCompile(`(Set|New|Remove|Enable|Disable|Rename|Copy)-NetFirewallRule[^\n]*`).FindAllString(script, -1)
	if len(calls) != 2 {
		t.Errorf("repair changes %d rules, want 2 (remove and recreate the block rule):\n%s", len(calls), script)
	}
	byName := "-NetFirewallRule -Name '" + BlockRuleName + "'"
	for _, c := range calls {
		if !strings.Contains(c, byName) {
			t.Errorf("repair changes a rule it does not select by the block rule's Name: %q", c)
		}
	}
	if regexp.MustCompile(`\|\s*(Set|Remove|Enable|Disable|Rename|Copy)-NetFirewallRule`).MatchString(script) {
		t.Errorf("repair changes rules taken from a pipeline:\n%s", script)
	}
	// The read stays: the tamper check sees the other enabled allow rules for TCP 22.
	if !strings.Contains(ruleScript, "Get-NetFirewallPortFilter -Protocol TCP") {
		t.Error("the tamper read no longer reads the other rules for TCP 22")
	}
}
