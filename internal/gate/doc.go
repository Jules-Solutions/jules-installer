// Package gate is the support gate: the Windows service JulesSupportGate that
// keeps SSH support access closed until the client lets Jules in, open until
// Jules declares the work done or she locks it, and that shows her every
// active connection, and nothing while there is none.
//
// The design is docs/units/guided-installer/support-gate.md in the platform
// repository (guided installer revision 5, package v2.1, tasks t30 to t32).
//
// Layout:
//
//   - state.go: the pure state machine, Step(core, event) -> (core, actions).
//   - close.go: the order of the steps that end access (CloseOrder, OpenOrder).
//   - record.go: the persisted record and its atomic store.
//   - policy.go: which caller may send which pipe command, and the pipe's SDDL.
//   - protocol.go: the pipe's JSON lines.
//   - watch.go: the fail-closed watch (event source, process list, her helper).
//   - sessions.go: connections of jules-support, from the event line and the process tree.
//   - tamper.go: the fingerprint recorded at setup and its comparison.
//   - guard.go: the decision of the guard task.
//   - engine.go: the loop that ties the state machine to a System.
//   - system.go: the effects on the machine, as an interface.
//   - *_windows.go: the service, the pipe server and client.
//
// Everything outside the *_windows.go files is pure Go and tested on every OS.
// Values a VM measurement settles are named constants whose comments say which
// prototype row (P3, P7, P8) decides them.
package gate
