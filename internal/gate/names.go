package gate

// Names on the machine (contracts.md section 6; support-gate.md, Parts and Machine setup). The gate, the guard, setup
// and the removal (internal/support) read them from here, on every OS.
const (
	SshdService     = "sshd"
	EventLogService = "EventLog"
	// BlockRuleName is the block rule's Name, which never changes with the
	// language; its DisplayName is "Jules Fernwartung (SSH) sperren" (setup
	// item 6, support-gate.md r5). Enabled means closed.
	BlockRuleName = "JulesFernwartungSSHSperren"
	// BlockRuleDisplayName is what she sees in the firewall's list.
	BlockRuleDisplayName = "Jules Fernwartung (SSH) sperren"
	// BlockRuleStandInName is a second block rule that stands only while Repair puts a new block rule in the place of one
	// it cannot mend. An interrupted repair can leave it; the next one, a setup and the removal take it away.
	BlockRuleStandInName = "JulesFernwartungSSHSperrenErsatz"
	// GuardTaskName is the guard task in the task scheduler, in the gate's own
	// task folder GuardTaskFolder: the removal takes every task in that folder.
	GuardTaskName   = "Jules Fernwartung Wächter"
	GuardTaskFolder = `\Jules Fernwartung`
	GuardTaskPath   = GuardTaskFolder + `\` + GuardTaskName
)
