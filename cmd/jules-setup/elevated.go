package main

import (
	"context"
	"os"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// machineTasks are the Go actions the elevated phase may run beside the engine's scripts. Each validates its own
// arguments. Another part adds its own in an init of its file (the support gate: cmd/jules-setup/support.go).
var machineTasks = []elevate.MachineTask{elevate.VaultAlias{}}

// runElevated is --elevated <plan>: the one administrator phase (internal/elevate). Its exit code tells the user
// phase what happened; the result file says the rest.
func runElevated(planPath string) int {
	return elevate.Elevated{
		Env:     elevate.NewSystemEnv(),
		Tasks:   machineTasks,
		Version: version.Version,
		Stderr:  os.Stderr,
	}.Run(context.Background(), planPath)
}
