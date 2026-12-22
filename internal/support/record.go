package support

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// RecordFile is setup's record of what it found and what it created, in the gate's folder
// (%ProgramData%\Jules Solutions\gate, SYSTEM and Administrators only). The removal undoes exactly what it lists.
const RecordFile = "support-setup.json"

// Baseline files in the gate's folder. baseline\sshd_config and the key files are what the gate's Repair restores
// (gate.restoreFromBaseline); baseline\sshd_config.orig is the file before setup, which the removal restores.
const (
	baselineDir     = "baseline"
	BaselineOrig    = baselineDir + `\` + SshdConfigFile + ".orig"
	BaselineConfig  = baselineDir + `\` + SshdConfigFile
	BaselineSupport = baselineDir + `\` + SupportKeysFile
	BaselineAdmin   = baselineDir + `\` + AdminKeysFile
	GateConfigFile  = "config.json"
	GateStateFile   = "state.json"
	recordVersion   = 1
	ruleAbsent      = "absent"
	ruleEnabled     = "enabled"
	ruleDisabled    = "disabled"
	shortcutArgs    = "gate window"
)

// Record is setup's record. The "before" fields are written once, by the first setup, before that setup changes the
// thing they describe; a re-run keeps them. The other fields say what setup makes, and are on the disk before it makes
// it: after a power cut the record may name something that is not there, which the removal bears, and never misses
// something that is.
type Record struct {
	V       int       `json:"v"`
	Started time.Time `json:"started"`
	Done    bool      `json:"done"`

	// OpenSSHRuleBefore is OpenSSH-Server-In-TCP as found BEFORE the capability install (the install creates it
	// enabled; reading it after made the prototype re-enable an allow-any rule for 22 at removal).
	OpenSSHRuleBefore string `json:"openssh_rule_before,omitempty"`
	CapabilityName    string `json:"capability_name,omitempty"`
	CapabilityAdded   bool   `json:"capability_added"`
	BlockRuleCreated  bool   `json:"block_rule_created"`

	// AccountAnnounced: setup is about to create jules-support, and found none before. AccountCreated and SupportSID
	// follow once it exists.
	AccountAnnounced bool   `json:"account_announced"`
	AccountCreated   bool   `json:"account_created"`
	SupportSID       string `json:"support_sid,omitempty"`
	Hidden           bool   `json:"hidden"`

	SshdBefore        *ServiceState `json:"sshd_before,omitempty"`
	SshdTouched       bool          `json:"sshd_touched"`
	SSHDirBefore      *SSHDirState  `json:"ssh_dir_before,omitempty"`      // nil: not read yet
	StockConfigSHA    string        `json:"stock_config_sha256,omitempty"` // Windows' own sshd_config, which setup put where none was
	SshdConfigOrigSHA string        `json:"sshd_config_orig_sha256,omitempty"`
	SshdConfigSHA     string        `json:"sshd_config_sha256,omitempty"`
	SupportKeysSHA    string        `json:"support_keys_sha256,omitempty"`

	ShellBefore    *string `json:"default_shell_before,omitempty"` // nil: unset before setup
	ShellRecorded  bool    `json:"default_shell_recorded"`
	ShellTouched   bool    `json:"default_shell_touched"`
	ServiceCreated bool    `json:"service_created"`
	ChannelTouched bool    `json:"event_channel_touched"` // setup turned OpenSSH/Operational on
	// Tasks are the tasks setup registered in TaskFolder; the removal takes every task in the folder, these included.
	Tasks           []string `json:"tasks,omitempty"`
	ShortcutCreated bool     `json:"shortcut_created"`
}

// SSHDirState is %ProgramData%\ssh before setup. Windows' SSH client makes the folder too, so it is often there, and
// empty, on a PC that never had an SSH server.
type SSHDirState struct {
	Exists bool     `json:"exists"`
	Names  []string `json:"names,omitempty"`
}

// ownsAccount reports whether the account jules-support with this SID is setup's: created by it, or announced and not
// confirmed yet (a power cut in between). An account that came after setup's own went has another SID.
func (r Record) ownsAccount(sid string) bool {
	if r.AccountCreated {
		return r.SupportSID == sid
	}
	return r.AccountAnnounced
}

func (r *Record) addTask(name string) {
	for _, t := range r.Tasks {
		if t == name {
			return
		}
	}
	r.Tasks = append(r.Tasks, name)
}

// loadRecord reads setup's record; ok is false when there is none.
func loadRecord(m Machine) (Record, bool, error) {
	b, exists, err := m.GateFile(RecordFile)
	if err != nil || !exists {
		return Record{}, false, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, false, fmt.Errorf("%s: %w", RecordFile, err)
	}
	if r.V != recordVersion {
		return Record{}, false, fmt.Errorf("%s: version %d, want %d", RecordFile, r.V, recordVersion)
	}
	return r, true, nil
}

func saveRecord(m Machine, r Record) error {
	r.V = recordVersion
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return m.WriteGateFile(RecordFile, b)
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
