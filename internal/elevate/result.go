package elevate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// ErrCancelled is the administrator prompt cancelled (Windows error 1223): the user phase goes on without the
// machine steps and lists what waits for an administrator (REQ-GI-005).
var ErrCancelled = errors.New("the administrator prompt was cancelled")

var runIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// WritePlan writes the plan the user phase hands to the elevated phase: plan.json in dir. It returns the file's path
// and the run id that names the result file.
func WritePlan(dir string, p Plan) (path, runID string, err error) {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", "", err
	}
	if len(b) > MaxPlanBytes {
		return "", "", fmt.Errorf("the plan is %d bytes, more than %d", len(b), MaxPlanBytes)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	path = filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", "", err
	}
	return path, RunID(b), nil
}

// ReadResult reads the result file of a run from the data folder (%ProgramData%\Jules Solutions).
func ReadResult(dataDir, runID string) (Result, error) {
	if !runIDPattern.MatchString(runID) {
		return Result{}, fmt.Errorf("run id %q is not 16 hex digits", runID)
	}
	b, err := os.ReadFile(filepath.Join(dataDir, "runs", runID+".json"))
	if err != nil {
		return Result{}, err
	}
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return Result{}, err
	}
	if r.V != ResultVersion || r.RunID != runID {
		return Result{}, fmt.Errorf("result file %s is not version %d of run %s", runID, ResultVersion, runID)
	}
	return r, nil
}

// writeResult writes the result next to itself and renames it into place; the runs folder's DACL (Env.DataDir)
// decides who reads it.
func writeResult(p string, r Result) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// DataFolderName is the one folder under %ProgramData% (contracts.md section 1, e4274a8): engine (the machine
// state record), runs (the results of the elevated phase), gate (the support gate), each with a protected DACL.
const DataFolderName = "Jules Solutions"
