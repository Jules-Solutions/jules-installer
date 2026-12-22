package gate

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Fingerprint is what the tamper check compares (support-gate.md, "After
// every session: the tamper check"). Setup records the expected one; the
// gate observes the current one after every visit. Every field is compared,
// so a field added here is checked without further code.
type Fingerprint struct {
	SshdStartType       string   `json:"sshd_start_type"`      // "manual"
	SshdDependsOnGate   bool     `json:"sshd_depends_on_gate"` // DependOnService contains JulesSupportGate
	SshdConfigSHA256    string   `json:"sshd_config_sha256"`
	SupportKeysSHA256   string   `json:"support_keys_sha256"`   // %ProgramData%\ssh\jules_support_authorized_keys
	AdminKeysSHA256     string   `json:"admin_keys_sha256"`     // %ProgramData%\ssh\administrators_authorized_keys; "" when absent
	AdminMembers        []string `json:"admin_members"`         // SIDs of the Administrators group
	BlockEnabled        bool     `json:"block_enabled"`         // the block rule; expected: enabled exactly while the gate is zu
	RuleShape           string   `json:"rule_shape"`            // the block rule's whole shape; expected BlockRuleShape
	RuleRemote          []string `json:"rule_remote"`           // the block rule's remote addresses: 100.64.0.0/10 and fd7a:115c:a1e0::/48 (until P16)
	OtherPort22Rules    []string `json:"other_port22_rules"`    // other enabled inbound ALLOW rules for TCP 22, Tailscale-In never counted; expected none
	DefaultShell        string   `json:"default_shell"`         // HKLM\SOFTWARE\OpenSSH DefaultShell
	EventChannelEnabled bool     `json:"event_channel_enabled"` // OpenSSH/Operational logs (the session witness); expected true
	GuardTaskSHA256     string   `json:"guard_task_sha256"`     // the guard task's XML; "" when absent
	ModeAndGrant        string   `json:"mode_and_grant"`        // the record's mode and grant, as the gate last wrote them
	GateBinarySHA256    string   `json:"gate_binary_sha256"`
}

// Drift is one difference between the expected and the observed fingerprint.
type Drift struct {
	Field string `json:"field"`
	Want  string `json:"want"`
	Got   string `json:"got"`
}

// Normalized returns a copy with the list fields sorted, so order never counts.
func (f Fingerprint) Normalized() Fingerprint {
	out := f
	out.AdminMembers = sortedCopy(f.AdminMembers)
	out.RuleRemote = sortedCopy(f.RuleRemote)
	out.OtherPort22Rules = sortedCopy(f.OtherPort22Rules)
	return out
}

// Compare lists every field where got differs from want. The check is
// tamper-evident, not tamper-proof: an administrator can change both.
func Compare(want, got Fingerprint) []Drift {
	w := reflect.ValueOf(want.Normalized())
	g := reflect.ValueOf(got.Normalized())
	t := w.Type()
	var out []Drift
	for i := 0; i < t.NumField(); i++ {
		wf, gf := w.Field(i).Interface(), g.Field(i).Interface()
		if reflect.DeepEqual(emptyAsNil(wf), emptyAsNil(gf)) {
			continue
		}
		name := t.Field(i).Tag.Get("json")
		if name == "" {
			name = t.Field(i).Name
		}
		out = append(out, Drift{Field: name, Want: clip(fmt.Sprint(wf)), Got: clip(fmt.Sprint(gf))})
	}
	return out
}

// DriftTextMax bounds a drift value's text, so a response stays within MaxLine.
const DriftTextMax = 512

func clip(s string) string {
	if len(s) <= DriftTextMax {
		return s
	}
	return strings.ToValidUTF8(s[:DriftTextMax], "") + "…"
}

// ModeAndGrant renders the record's mode and grant for the fingerprint.
func ModeAndGrant(r Record) string {
	return fmt.Sprintf("%s grant=%t locked=%t", r.Mode, r.Grant, r.LockedByHer)
}

func sortedCopy(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}

// emptyAsNil treats an empty list and a missing list as the same.
func emptyAsNil(v any) any {
	if s, ok := v.([]string); ok && len(s) == 0 {
		return []string(nil)
	}
	return v
}

// BlockRuleShape is the shape of the block rule as setup creates it and
// repair restores it: inbound, block, TCP 22 from any remote port, and no
// filter beyond the remote addresses (r2 review finding 10): any profile,
// program, package, service, interface type, interface, local address, user
// and machine; edge traversal blocked; any dynamic target, and no policy app
// id, package family name or dynamic keyword address. A block rule narrowed
// by any of them blocks less than it says, so each is in the text; one that
// this Windows does not know reads as empty. The rule's state and its remote
// addresses are the fingerprint's own fields.
// Setup records the observed shape as the baseline; this is its expected text.
const BlockRuleShape = "Inbound Block TCP 22 rport=Any profile=Any program=Any package= service=Any iftype=Any if=Any local=Any luser=Any ruser=Any rmachine=Any auth=NotRequired enc=NotRequired platform= owner= edge=Block dyn=Any appid= pfn= keywords="

// StandInLeft follows the shape while the stand-in of an interrupted Repair
// is still there. It keeps the port shut while the gate is open, and only
// Repair takes it away, so it is a drift of the block rule and not one of her
// own rules, which Repair never changes.
const StandInLeft = " stand-in=left"
