package gate

// System is every effect and every reading the gate needs from the machine.
// The Windows implementation uses the service manager for sshd, the
// firewall's NetSecurity cmdlets for the block rule, the TCP table for the
// connections to port 22, OpenSSH/Operational through wevtapi for the accept
// lines, and WTS for her session. Tests use a fake.
type System interface {
	// SshdStart starts sshd (start type Manual, depending on the gate).
	SshdStart() error
	// SshdStop stops sshd.
	SshdStop() error
	// Block switches the block rule "Jules Fernwartung (SSH) sperren": on
	// closes port 22 to the tailnet, off opens it.
	Block(on bool) error
	// EndSupportProcesses ends every process running as jules-support.
	EndSupportProcesses() error

	// EventLogRunning reports whether the EventLog service runs; the watch
	// arms only then.
	EventLogRunning() bool
	// Conns reads the established inbound TCP connections to port 22.
	Conns() ([]TCPConn, error)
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

	// Log writes one line to the gate's log.
	Log(msg string)
}
