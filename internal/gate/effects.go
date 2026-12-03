package gate

import (
	"errors"
	"fmt"
	"time"
)

// Time bounds of everything the gate asks of the machine. A call that does
// not return in time counts as failed: a failed close step is logged and
// the next step still runs; a failed opening step closes.
const (
	// EffectTimeout bounds one effect (an sshd start or stop, the rule, ending
	// processes, starting her helper).
	EffectTimeout = 20 * time.Second
	// ObserveTimeout bounds one tamper observation or repair (several
	// PowerShell reads of the firewall).
	ObserveTimeout = 90 * time.Second
	// ReadTimeout bounds one read of the watch (process list, event source,
	// EventLog's state); a read that hangs counts as unreadable.
	ReadTimeout = 2 * time.Second
	// ShutdownWait bounds how long the service waits for its close effects
	// when it stops.
	ShutdownWait = 45 * time.Second
	// CloseHeadStart is how long a close step runs before the next one
	// starts anyway (support-gate.md r5: "a hung step never holds the next
	// one back"). The block rule, the slowest step, takes about 2 s (P8).
	CloseHeadStart = 3 * time.Second
)

// ErrTimeout: a call to the machine did not return within its bound.
var ErrTimeout = errors.New("no answer within the time bound")

// bounded runs f and waits at most d for it. On a timeout f keeps running in
// its goroutine (a hung system call cannot be cancelled), and its result is
// dropped; the caller goes on as if it failed.
func bounded[T any](d time.Duration, f func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := f()
		ch <- result{v, err}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-t.C:
		var zero T
		return zero, fmt.Errorf("%w (%s)", ErrTimeout, d)
	}
}

// boundedErr is bounded for a call with no value.
func boundedErr(d time.Duration, f func() error) error {
	_, err := bounded(d, func() (struct{}, error) { return struct{}{}, f() })
	return err
}

// Timeouts are an engine's time bounds; tests shorten them.
type Timeouts struct {
	Effect, Observe, Read, Shutdown, HeadStart time.Duration
}

// DefaultTimeouts are the production bounds.
var DefaultTimeouts = Timeouts{Effect: EffectTimeout, Observe: ObserveTimeout, Read: ReadTimeout, Shutdown: ShutdownWait, HeadStart: CloseHeadStart}

// NamedStep is one step of a close done without the engine (the guard, a
// service that refuses to start).
type NamedStep struct {
	Name string
	Run  func() error
}

// RunInOrder runs the steps in order. Each starts when the one before has
// finished or has had headStart, whichever comes first, so a hung step never
// holds the next one back; each is bounded by deadline. It returns once
// every step has finished or met its deadline, with each failure.
func RunInOrder(steps []NamedStep, headStart, deadline time.Duration) []error {
	results := make([]chan error, len(steps))
	for i, s := range steps {
		ch := make(chan error, 1)
		results[i] = ch
		go func() { ch <- boundedErr(deadline, s.Run) }()
		t := time.NewTimer(headStart)
		select {
		case err := <-ch:
			ch <- err // keep it for the collection below
		case <-t.C:
		}
		t.Stop()
	}
	var errs []error
	for i, ch := range results {
		if err := <-ch; err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", steps[i].Name, err))
		}
	}
	return errs
}
