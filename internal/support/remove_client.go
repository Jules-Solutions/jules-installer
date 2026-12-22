package support

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
)

// The user phase of "Fernwartung entfernen": her window (gate window) calls RemoveElevated through
// cmd/jules-setup/gate.go. It asks once for an administrator and runs the removal in the elevated phase.

// ErrRemovalIncomplete is a removal that ran and left steps failed; the error names them.
var ErrRemovalIncomplete = errors.New("the removal did not finish every step")

// resultSkew is how far a result's start may lie before the launch and still be this run's: the elevated phase reads
// the same clock a moment later. The removal's plan is always the same bytes, so its run id, and its result file's
// name, repeat; an older removal's file must not pass for this one.
const resultSkew = 2 * time.Second

// remover is RemoveElevated with its machine parts replaceable in tests.
type remover struct {
	tempDir    func() (string, error)
	relaunch   func(ctx context.Context, planPath string) (int, error)
	dataDir    func() (string, error)
	readResult func(dataDir, runID string) (elevate.Result, error)
	now        func() time.Time
}

// RemoveElevated runs the removal: one administrator prompt, then the ten steps. It returns elevate.ErrCancelled when
// she cancels the prompt, ErrRemovalIncomplete (wrapped, with the failed steps) when a step failed, and nil when every
// step is done or pending until the next boot (the window says so from the result's lines).
func RemoveElevated(ctx context.Context) (elevate.StepResult, error) {
	return remover{
		tempDir:    func() (string, error) { return os.MkdirTemp("", "jules-fernwartung-entfernen-") },
		relaunch:   elevate.Relaunch,
		dataDir:    elevate.DefaultDataDir,
		readResult: elevate.ReadResult,
		now:        time.Now,
	}.remove(ctx)
}

// FinishesAtBoot reports whether a removal left something for the next boot (a Pending step: the profile of
// jules-support, or files her open window still uses).
func FinishesAtBoot(s elevate.StepResult) bool {
	for _, l := range s.Lines {
		if l.Kind == pendingKind {
			return true
		}
	}
	return false
}

func (r remover) remove(ctx context.Context) (elevate.StepResult, error) {
	dir, err := r.tempDir()
	if err != nil {
		return elevate.StepResult{}, err
	}
	defer os.RemoveAll(dir)
	planPath, runID, err := elevate.WritePlan(dir, elevate.Plan{{Step: RemoveStep, Args: map[string]string{}}})
	if err != nil {
		return elevate.StepResult{}, err
	}
	launched := r.now().UTC()
	code, err := r.relaunch(ctx, planPath)
	if err != nil {
		return elevate.StepResult{}, err // elevate.ErrCancelled among them
	}
	data, err := r.dataDir()
	if err != nil {
		return elevate.StepResult{}, err
	}
	res, err := r.readResult(data, runID)
	if err != nil {
		return elevate.StepResult{}, fmt.Errorf("the removal (exit %d) left no result: %w", code, err)
	}
	if res.Started.Before(launched.Add(-resultSkew)) {
		return elevate.StepResult{}, fmt.Errorf("the removal (exit %d) wrote no result of its own: the result file is from %s",
			code, res.Started.Format(time.RFC3339))
	}
	if res.Refused != nil {
		return elevate.StepResult{}, fmt.Errorf("the removal was refused: %s", res.Refused.Error())
	}
	for _, s := range res.Steps {
		if s.Step != RemoveStep {
			continue
		}
		if s.Exit == 0 && s.Error == "" {
			return s, nil
		}
		var failed []string
		for _, l := range s.Lines {
			if l.Kind == "miss" {
				failed = append(failed, l.Args["schritt"])
			}
		}
		return s, fmt.Errorf("%w: steps %s: %s", ErrRemovalIncomplete, strings.Join(failed, ", "), s.Error)
	}
	return elevate.StepResult{}, fmt.Errorf("the removal (exit %d) has no result for its step", code)
}
