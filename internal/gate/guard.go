package gate

import (
	"errors"
	"fmt"
	"time"
)

// GuardPipeTimeout is how long the guard task waits for the gate's answer on
// the pipe before it counts the gate as dead or hung.
const GuardPipeTimeout = 5 * time.Second

// GuardVerdict is what the guard task does on one run.
type GuardVerdict struct {
	StopSshd bool
	RuleOff  bool
	Record   bool // write the event: the guard closed because the gate did not answer
}

// GuardDecide is the guard task's decision (support-gate.md, Parts, "Guard
// task", every minute as SYSTEM): if sshd runs and the gate does not answer
// its pipe within GuardPipeTimeout, stop sshd, disable the rule, record it.
// Otherwise do nothing: a stopped sshd needs nothing, and a gate that answers
// is in charge.
func GuardDecide(sshdRunning, gateAnswered bool) GuardVerdict {
	if sshdRunning && !gateAnswered {
		return GuardVerdict{StopSshd: true, RuleOff: true, Record: true}
	}
	return GuardVerdict{}
}

// GuardMachine is what the guard task reads and changes.
type GuardMachine interface {
	SshdRunning() (bool, error)
	GateAnswers(timeout time.Duration) bool
	SshdStop() error
	RuleEnable(on bool) error
	Log(msg string)
}

// GuardResult is what one guard run did.
type GuardResult struct {
	Closed bool
	Why    string
	Errs   []error
}

// GuardRun is one run of the guard task. An sshd whose state cannot be read
// counts as running: a guard that cannot see does not leave the door as it
// is. It closes in the spec's order for the guard (support-gate.md, Parts,
// "stops sshd, disables the rule"): sshd first, then the rule, each within
// effect so a hung firewall never keeps sshd running.
func GuardRun(m GuardMachine, effect time.Duration) GuardResult {
	running, err := m.SshdRunning()
	answered := false
	if err == nil && running {
		answered = m.GateAnswers(GuardPipeTimeout)
	}
	v := GuardDecide(running || err != nil, answered)
	if !v.Record {
		return GuardResult{}
	}
	r := GuardResult{Closed: true, Why: "the gate did not answer within " + GuardPipeTimeout.String()}
	if err != nil {
		r.Why = "sshd's state unreadable: " + err.Error()
	}
	m.Log("guard: closing, " + r.Why)
	r.Errs = GuardClose(m, effect)
	if len(r.Errs) > 0 {
		m.Log("guard: " + errors.Join(r.Errs...).Error())
	}
	return r
}

// Closer is what a close without the engine needs: the guard's run, and a
// service that refuses to start.
type Closer interface {
	SshdStop() error
	RuleEnable(on bool) error
}

// GuardClose closes without the engine: sshd first, then the rule, each
// within effect, so a hung firewall never keeps sshd running.
func GuardClose(m Closer, effect time.Duration) []error {
	var errs []error
	if err := boundedErr(effect, m.SshdStop); err != nil {
		errs = append(errs, fmt.Errorf("sshd-stop: %w", err))
	}
	if err := boundedErr(effect, func() error { return m.RuleEnable(false) }); err != nil {
		errs = append(errs, fmt.Errorf("rule-off: %w", err))
	}
	return errs
}
