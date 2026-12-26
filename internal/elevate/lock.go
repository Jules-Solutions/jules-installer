package elevate

import (
	"context"
	"errors"
	"time"
)

// One elevated run works at a time. Closing her window ends the waiting, never the elevated run, so the next start could
// ask for a second one beside it: two of them would write over each other's record, and a removal would report that all
// is gone while a setup goes on. The run holds LockName from before it looks at anything until its result is written. The
// file is for Administrators alone, so no program of hers can take it first, which it could with a named mutex.
//
// NoteName says to her side, which cannot ask for the lock, that a run is at work: it names the run's process. It is a
// courtesy: her window waits instead of asking for an administrator. The lock is what holds.
const (
	LockName = "elevated.lock"
	NoteName = "elevated.json"
)

// ErrRunning: an elevated run is at work, so no second one started.
var ErrRunning = errors.New("elevate: another administrator run is still at work")

// exitError is what an elevated run's exit code says beyond the result it left: another run was at work.
func exitError(code int) error {
	if code == ExitRunning {
		return ErrRunning
	}
	return nil
}

// runNote is NoteName's content: the process, by its id and the time it started, and its program's file name.
type runNote struct {
	PID     uint32 `json:"pid"`
	Started string `json:"started"` // RFC 3339, to the 100 nanoseconds Windows keeps
	Program string `json:"program"`
}

// waitEvery is how often Wait looks.
var waitEvery = time.Second

// Wait returns once no elevated run is at work. It calls waiting once if there is one.
func Wait(ctx context.Context, waiting func()) error { return wait(ctx, Working, waiting) }

func wait(ctx context.Context, working func() bool, waiting func()) error {
	for told := false; working(); {
		if !told && waiting != nil {
			waiting()
		}
		told = true
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitEvery):
		}
	}
	return ctx.Err()
}
