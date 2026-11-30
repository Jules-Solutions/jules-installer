package gate

import "time"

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
