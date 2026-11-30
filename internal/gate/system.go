package gate

// System is every effect and every reading the gate needs from the machine.
// The Windows implementation (M2) uses the service manager for sshd, the
// firewall's NetSecurity cmdlets for the rule, the process list with token
// users, OpenSSH/Operational through wevtapi, and WTS for her session. Tests
// use a fake.
type System interface {
	// SshdStart starts sshd (start type Manual, depending on the gate).
	SshdStart() error
	// SshdStop stops sshd.
	SshdStop() error
	// RuleEnable enables or disables the firewall rule "Jules Fernwartung (SSH)".
	RuleEnable(on bool) error
	// EndSupportProcesses ends every process running as jules-support.
	EndSupportProcesses() error

	// EventLogRunning reports whether the EventLog service runs; the watch
	// arms only then.
	EventLogRunning() bool
	// Processes reads the process list with each process's token user.
	Processes() ([]Proc, error)
	// Accepts reads the accept lines of OpenSSH/Operational since the last
	// call. An error means the event source is unreadable.
	Accepts() ([]Accepted, error)

	// EnsureHelper starts her helper in her session if it is not running.
	EnsureHelper(session uint32) error
	// Banner tells her helper to show the banner (non-nil) or hide it (nil).
	Banner(b *Banner) error

	// Observe reads the current fingerprint (its ModeAndGrant field is
	// filled by the engine from the record on disk).
	Observe() (Fingerprint, error)
	// Repair restores the machine to the setup fingerprint.
	Repair(want Fingerprint) error

	// Log writes one line to the gate's log (the Windows event log in production).
	Log(msg string)
}
