//go:build windows

package gate

import (
	"fmt"
	"io"
)

// runService will load the config and the record from
// %ProgramData%\Jules Solutions\gate\, build the Windows System, and call
// RunService. The Windows System (the effects on sshd, the rule, the
// processes, the event source and her session) is slice M2 of t30, built on
// the prototype's measured answers (P7, P8); until then the service refuses
// to start, so nothing half-built can hold the gate.
func runService(stderr io.Writer) int {
	fmt.Fprintln(stderr, "gate run: the Windows system binding is not built yet (t30, slice M2); refusing to start")
	return ExitUnavailable
}

// runGuard will apply GuardDecide with the service manager's view of sshd
// and a status call to the gate; it lands with the Windows System (M2).
func runGuard(stderr io.Writer) int {
	fmt.Fprintln(stderr, "gate guard: not built yet (t30, slice M2)")
	return ExitUnavailable
}
