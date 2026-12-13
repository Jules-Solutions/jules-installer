package gate

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// ServiceName is the gate's Windows service.
const ServiceName = "JulesSupportGate"

// CallTimeout bounds a command-line call to the gate.
const CallTimeout = 10 * time.Second

// Exit codes of the gate's subcommands.
const (
	ExitOK          = 0
	ExitRefused     = 1 // the gate answered and refused
	ExitUsage       = 2
	ExitUnavailable = 3 // the gate could not be asked, or the subcommand is not available here
)

const gateUsage = `usage: jules-installer gate <command>

  status   print the gate's state as JSON
  fertig   declare the work done: ends Jules's access (run in his SSH session)
  run      run as the Windows service JulesSupportGate (started by the service manager)
  guard    the guard task's check (run every minute by the task scheduler)
  helper   her session's helper: the banner and the "war verbunden" window
           (started in her session by the service)
  window   her window «Jules Fernwartung» (the Start-menu entry)
`

// Main runs "jules-installer gate <command>" and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprint(stderr, gateUsage)
		return ExitUsage
	}
	switch args[0] {
	case "status":
		return printCall(Request{Cmd: CmdStatus}, stdout, stderr)
	case "fertig":
		return printCall(Request{Cmd: CmdFertig}, stdout, stderr)
	case "run":
		return runService(stderr)
	case "guard":
		return runGuard(stderr)
	default:
		fmt.Fprint(stderr, gateUsage)
		return ExitUsage
	}
}

// Call sends one request to the running gate and returns its answer. The
// client checks that the pipe is served by the service JulesSupportGate.
func Call(req Request, timeout time.Duration) (Response, error) { return callGate(req, timeout) }

func printCall(req Request, stdout, stderr io.Writer) int {
	resp, err := callGate(req, CallTimeout)
	if err != nil {
		fmt.Fprintf(stderr, "gate %s: %v\n", req.Cmd, err)
		return ExitUnavailable
	}
	b, err := json.MarshalIndent(resp, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "gate %s: %v\n", req.Cmd, err)
		return ExitUnavailable
	}
	fmt.Fprintln(stdout, string(b))
	if !resp.OK {
		return ExitRefused
	}
	return ExitOK
}
