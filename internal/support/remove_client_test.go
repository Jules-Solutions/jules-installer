package support

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// testRemover runs the user phase against a fake elevated phase: relaunch reads the plan the user phase wrote and
// answers with res (Started set by the caller).
func testRemover(t *testing.T, res elevate.Result, relaunchErr error) (remover, *elevate.Plan) {
	t.Helper()
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	var got elevate.Plan
	return remover{
		tempDir: func() (string, error) { return t.TempDir(), nil },
		relaunch: func(_ context.Context, planPath string) (int, error) {
			b, err := os.ReadFile(planPath)
			if err != nil {
				t.Fatalf("the plan: %v", err)
			}
			if got, err = elevate.ParsePlan(b); err != nil {
				t.Fatalf("the plan: %v", err)
			}
			if err := elevate.Validate(got, herContext(), []elevate.MachineTask{Removal{}}); err != nil {
				t.Fatalf("the elevated phase refuses the plan: %v", err)
			}
			res.RunID = elevate.RunID(b)
			return 0, relaunchErr
		},
		dataDir: func() (string, error) { return "data", nil },
		readResult: func(dataDir, runID string) (elevate.Result, error) {
			if dataDir != "data" || runID != res.RunID {
				return elevate.Result{}, os.ErrNotExist
			}
			return res, nil
		},
		now: func() time.Time { return now },
	}, &got
}

func TestRemoveElevated(t *testing.T) {
	launched := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	done := elevate.StepResult{Step: RemoveStep, Lines: []engine.Line{reportLine(StepReport{N: 1, Outcome: Done})}}
	r, plan := testRemover(t, elevate.Result{V: elevate.ResultVersion, Started: launched.Add(time.Second), Steps: []elevate.StepResult{done}}, nil)
	s, err := r.remove(context.Background())
	if err != nil || s.Step != RemoveStep || len(s.Lines) != 1 {
		t.Fatalf("permit: %+v %v", s, err)
	}
	if len(*plan) != 1 || (*plan)[0].Step != RemoveStep || len((*plan)[0].Args) != 0 {
		t.Errorf("plan %+v", *plan)
	}

	// she cancels the prompt
	r, _ = testRemover(t, elevate.Result{}, elevate.ErrCancelled)
	if _, err := r.remove(context.Background()); !errors.Is(err, elevate.ErrCancelled) {
		t.Errorf("cancelled: %v", err)
	}

	// the same run id's result file from an earlier removal: never taken for this one
	r, _ = testRemover(t, elevate.Result{V: elevate.ResultVersion, Started: launched.Add(-time.Hour), Steps: []elevate.StepResult{done}}, nil)
	if _, err := r.remove(context.Background()); err == nil || !strings.Contains(err.Error(), "no result of its own") {
		t.Errorf("an old result passes: %v", err)
	}

	// refused
	r, _ = testRemover(t, elevate.Result{V: elevate.ResultVersion, Started: launched, Refused: &elevate.Refusal{Index: 0, Step: RemoveStep, Reason: "x"}}, nil)
	if _, err := r.remove(context.Background()); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("refused: %v", err)
	}

	// a step failed: the error names it
	failed := elevate.StepResult{Step: RemoveStep, Exit: 1, Error: "support removal, steps failed: 7 (x)",
		Lines: []engine.Line{reportLine(StepReport{N: 7, Outcome: Failed, Err: errors.New("x")})}}
	r, _ = testRemover(t, elevate.Result{V: elevate.ResultVersion, Started: launched, Steps: []elevate.StepResult{failed}}, nil)
	if _, err := r.remove(context.Background()); !errors.Is(err, ErrRemovalIncomplete) || !strings.Contains(err.Error(), "steps 7:") {
		t.Errorf("failed step: %v", err)
	}

	// no step result at all
	r, _ = testRemover(t, elevate.Result{V: elevate.ResultVersion, Started: launched}, nil)
	if _, err := r.remove(context.Background()); err == nil {
		t.Error("a result without the removal's step passes")
	}
}

// FinishesAtBoot is true for a Pending step's line and for no other outcome's; the lines come from reportLine.
func TestFinishesAtBoot(t *testing.T) {
	for o, want := range map[Outcome]bool{Done: false, Kept: false, Left: false, Pending: true, OnClose: false, Failed: false} {
		s := elevate.StepResult{Lines: []engine.Line{reportLine(StepReport{N: 1, Outcome: Done}), reportLine(StepReport{N: 3, Outcome: o})}}
		if got := FinishesAtBoot(s); got != want {
			t.Errorf("%s: at boot %t, want %t", o, got, want)
		}
	}
}

// The plan file the user phase wrote is gone after the run.
func TestRemoveElevatedCleansItsPlan(t *testing.T) {
	launched := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	r, _ := testRemover(t, elevate.Result{V: elevate.ResultVersion, Started: launched, Steps: []elevate.StepResult{{Step: RemoveStep}}}, nil)
	var dir string
	inner := r.tempDir
	r.tempDir = func() (string, error) {
		d, err := inner()
		dir = filepath.Join(d, "plan")
		return dir, err
	}
	if _, err := r.remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the plan folder is still there: %v", err)
	}
}
