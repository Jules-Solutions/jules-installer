package gate

import (
	"errors"
	"time"
)

// GuardPipeTimeout is how long the guard task waits for the gate's answer on
// the pipe before it counts the gate as dead or hung.
const GuardPipeTimeout = 5 * time.Second

// GuardVerdict is what the guard task does on one run.
type GuardVerdict struct {
	BlockOn  bool // first, as in CloseOrder
	StopSshd bool
	Record   bool // write the event: the guard closed because the gate did not answer
}

// GuardDecide is the guard task's decision (support-gate.md, Parts, "Guard
// task", every minute as SYSTEM): if sshd runs and the gate does not answer
// its pipe within GuardPipeTimeout, close in CloseOrder (block rule on,
// processes ended, sshd stopped, a sweep) and record it.
// Otherwise do nothing: a stopped sshd needs nothing, and a gate that answers
// is in charge.
func GuardDecide(sshdRunning, gateAnswered bool) GuardVerdict {
	if sshdRunning && !gateAnswered {
		return GuardVerdict{BlockOn: true, StopSshd: true, Record: true}
	}
	return GuardVerdict{}
}

// GuardMachine is what the guard task reads and changes.
type GuardMachine interface {
	Closer
	SshdRunning() (bool, error)
	GateAnswers(timeout time.Duration) bool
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
// is. It closes in CloseOrder (support-gate.md r5, Parts, "Guard task").
func GuardRun(m GuardMachine, headStart, effect time.Duration) GuardResult {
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
	r.Errs = GuardClose(m, headStart, effect)
	if len(r.Errs) > 0 {
		m.Log("guard: " + errors.Join(r.Errs...).Error())
	}
	return r
}

// Closer is what a close without the engine needs: the guard's run, and a
// service that refuses to start.
type Closer interface {
	Block(on bool) error
	EndSupportProcesses() error
	SshdStop() error
}

// GuardClose closes without the engine, in CloseOrder: the block rule on,
// jules-support's processes ended, sshd stopped, a second sweep. Each step
// starts when the one before has finished or had headStart, and each is
// bounded by effect, so a hung firewall never keeps sshd running.
func GuardClose(m Closer, headStart, effect time.Duration) []error {
	byKind := map[ActionKind]func() error{
		ActBlockOn:             func() error { return m.Block(true) },
		ActEndSupportProcesses: m.EndSupportProcesses,
		ActSshdStop:            m.SshdStop,
		ActSweep:               m.EndSupportProcesses,
	}
	steps := make([]NamedStep, 0, len(CloseOrder))
	for _, k := range CloseOrder {
		steps = append(steps, NamedStep{Name: string(k), Run: byKind[k]})
	}
	return RunInOrder(steps, headStart, effect)
}
