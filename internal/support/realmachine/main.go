//go:build windows && realmachine

// Command realmachine runs the real support setup and removal on GitHub's throw-away Windows machine
// (.github/workflows/support-machine.yml, run.ps1). Everything but one thing is the production code: the elevated
// phase, both tasks, and the installed program that serves as gate and guard. The exception is who "she" is: the
// production code takes her from the Windows session, and nobody is signed in on that machine, so she is named here.
//
// It changes the PC it runs on: accounts, services, the firewall. It refuses to start the elevated phase anywhere but
// on a machine that GitHub hosts and throws away.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Jules-Solutions/jules-installer/internal/elevate"
	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/support"
)

// herEnv is the production environment with her named instead of read from the session.
type herEnv struct {
	elevate.Env
	her elevate.Context
}

func (e herEnv) Console() (elevate.Context, error) { return e.her, nil }

func main() { os.Exit(run(os.Args[1:])) }

// openLock opens the lock of the elevated runs and lets go of it at once. Whoever may open it could hold it, and no
// elevated run would ever work again; so she is refused. An administrator's try would refuse a run that starts at that
// moment, so it is a command of its own, for the time between two runs.
func openLock() string {
	dir, err := elevate.DefaultDataDir()
	if err != nil {
		return err.Error()
	}
	f, err := os.Open(filepath.Join(dir, elevate.LockName))
	switch {
	case err == nil:
		_ = f.Close()
		return "opened"
	case errors.Is(err, fs.ErrPermission):
		return "refused"
	}
	return err.Error()
}

func run(args []string) int {
	switch {
	case len(args) >= 1 && args[0] == "gate": // the service, the guard, "status": as cmd/jules-setup does
		return gate.Main(args[1:], os.Stdout, os.Stderr)
	case len(args) == 2 && args[0] == "ask":
		resp, err := gate.Call(gate.Request{Cmd: gate.Command(args[1])}, gate.CallTimeout)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return gate.ExitUnavailable
		}
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
		return gate.ExitOK
	case len(args) == 1 && args[0] == "sees": // what her side of the program sees, whoever runs it
		there, err := support.Installed()
		entry, eerr := support.EntryThere()
		seen := struct {
			There   bool   `json:"there"`
			Entry   bool   `json:"entry"`
			Error   string `json:"error"`
			Working bool   `json:"working"`
		}{There: there, Entry: entry, Working: elevate.Working()}
		if err = errors.Join(err, eerr); err != nil {
			seen.Error = err.Error()
		}
		b, _ := json.Marshal(seen)
		fmt.Println(string(b))
		return gate.ExitOK
	case len(args) == 1 && args[0] == "lock":
		fmt.Println(openLock())
		return gate.ExitOK
	case len(args) == 4 && args[0] == "elevated": // elevated <her SID> <her profile folder> <plan>
		if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
			fmt.Fprintln(os.Stderr, "this program sets up an administrator account and changes the firewall: it runs on a machine hosted by GitHub only")
			return gate.ExitUsage
		}
		return elevate.Elevated{
			Env:     herEnv{elevate.NewSystemEnv(), elevate.Context{UserSID: args[1], ProfileDir: args[2], UsersRoot: filepath.Dir(args[2]), Profiles: []string{args[2]}}},
			Tasks:   []elevate.MachineTask{support.Setup{}, support.Removal{}},
			Version: "realmachine",
			Stderr:  os.Stderr,
		}.Run(context.Background(), args[3])
	}
	fmt.Fprintln(os.Stderr, "usage: gate <command> | ask <command> | sees | lock | elevated <SID> <profile> <plan>")
	return gate.ExitUsage
}
