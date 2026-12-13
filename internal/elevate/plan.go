// Package elevate is the one admin phase of the guided installer (guided-installer hub, sections 3 and 4.3; contracts
// section 1): the user phase writes a plan, the program relaunches itself with runas and --elevated <plan>, and the
// elevated process checks every entry against an allow-list compiled into the binary before the first step runs.
// It determines her SID itself from the active console session, runs the engine's machine-scope scripts only from
// its own admin-only copy, and writes a result file only Administrators, SYSTEM and she can read.
package elevate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// MaxPlanBytes bounds the plan file; a real plan is a few hundred bytes.
const MaxPlanBytes = 64 << 10

// Entry is one machine-scope action: a step id and its arguments, every value a string (contracts.md section 1).
type Entry struct {
	Step string            `json:"step"`
	Args map[string]string `json:"args"`
}

// Plan is the list the user phase writes to plan.json.
type Plan []Entry

// ParsePlan reads a plan: a JSON list of entries with no other fields and string values only.
func ParsePlan(b []byte) (Plan, error) {
	if len(b) > MaxPlanBytes {
		return nil, &Refusal{Index: -1, Reason: fmt.Sprintf("the plan is %d bytes, more than %d", len(b), MaxPlanBytes)}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p Plan
	if err := dec.Decode(&p); err != nil {
		// The decoder's text quotes the file (its first character, an unknown field's name): stderr only, never the
		// result file she reads (review of #13, finding 12).
		return nil, &Refusal{Index: -1, Reason: "the plan is not a list of {step, args} with string values", Detail: err.Error()}
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, &Refusal{Index: -1, Reason: "the plan has more after its list"}
	}
	return p, nil
}

// RunID names one run by its plan: the first 16 hex digits of the plan file's sha256. The user phase computes the
// same id to find the result file.
func RunID(planBytes []byte) string {
	h := sha256.Sum256(planBytes)
	return hex.EncodeToString(h[:8])
}

// Context is what the elevated phase determined itself, never read from the plan.
type Context struct {
	UserSID    string   // the active console session's user: her
	ProfileDir string   // her profile folder, from the registry's ProfileList
	Profiles   []string // every profile folder on this PC (ProfileList), for the vault alias
	UsersRoot  string   // the folder the profiles live in (ProfileList's ProfilesDirectory), C:\Users
}

// Refusal is why the whole plan was refused before its first step: the entry (Index, -1 for the plan itself), its
// step, the argument and the reason.
type Refusal struct {
	Index  int    `json:"index"`
	Step   string `json:"step,omitempty"`
	Arg    string `json:"arg,omitempty"`
	Reason string `json:"reason"`
	// Detail is for stderr only: it may quote the plan file, which the result file never does.
	Detail string `json:"-"`
}

func (r *Refusal) Error() string {
	var b strings.Builder
	b.WriteString("plan refused")
	if r.Index >= 0 {
		fmt.Fprintf(&b, ": entry %d", r.Index)
	}
	if r.Step != "" {
		fmt.Fprintf(&b, " (step %s)", r.Step)
	}
	if r.Arg != "" {
		fmt.Fprintf(&b, ", argument %s", r.Arg)
	}
	return b.String() + ": " + r.Reason
}

// MachineTask is a machine-scope action written in Go (the vault alias; the support setup of internal/gate). It
// validates its own arguments against its own allow-list and runs in the elevated process.
type MachineTask interface {
	Step() string
	Validate(args map[string]string, c Context) error
	Run(ctx context.Context, args map[string]string, c Context, emit func(engine.Line)) error
}

// sidPattern is a local or Entra account (lib/Common.ps1's Test-TargetUserSid has the same pattern).
var sidPattern = regexp.MustCompile(`^S-1-(5-21|12-1)(-\d{1,10}){3,7}$`)

// MachinePackages are step 20's machine-wide packages: the ids lib/Common.ps1 marks Scope = 'Machine' (a test
// reads the embedded Common.ps1 and compares).
var MachinePackages = []string{"node", "tailscale"}

type argRule func(v string, c Context) error

type scriptStep struct {
	Script   string // under steps\ of the engine
	Args     map[string]argRule
	Required []string
	// Switches are the step's switch parameters among Args: the plan gives each as "true", and the runner passes it
	// bare (-Uninstall), never with a value PowerShell would bind to the next positional parameter.
	Switches map[string]bool
}

// UninstallArg is the switch that runs a machine-scope step's -Uninstall: «Rückgängig machen» of the user phase
// reverts what the step recorded in the machine state record (contracts.md section 5).
const UninstallArg = "Uninstall"

// The engine's machine-scope steps and the arguments each may carry. TargetUserSid and TargetProfile are optional
// in the plan (the elevated phase always passes its own), and must name her when present.
var scriptSteps = map[string]scriptStep{
	"00": {Script: "00-Preflight.ps1", Args: targetArgs(nil)},
	"10": {Script: "10-Prepare-Windows.ps1", Args: targetArgs(map[string]argRule{UninstallArg: switchTrue}),
		Switches: map[string]bool{UninstallArg: true}},
	"20": {Script: "20-Install-Toolchain.ps1", Args: targetArgs(map[string]argRule{"Only": onlyMachinePackages, UninstallArg: switchTrue}),
		Required: []string{"Only"}, Switches: map[string]bool{UninstallArg: true}},
}

// switchTrue is the only value of a switch in the plan.
func switchTrue(v string, _ Context) error {
	if v != "true" {
		return fmt.Errorf("%q: a switch is given as \"true\" only", v)
	}
	return nil
}

func targetArgs(extra map[string]argRule) map[string]argRule {
	m := map[string]argRule{
		"TargetUserSid": func(v string, c Context) error {
			if !sidPattern.MatchString(v) {
				return fmt.Errorf("%q is not an account SID", v)
			}
			if v != c.UserSID {
				return fmt.Errorf("%s is not the console session's user %s", v, c.UserSID)
			}
			return nil
		},
		"TargetProfile": func(v string, c Context) error {
			p, err := cleanWinPath(v)
			if err != nil {
				return err
			}
			if !samePath(p, c.ProfileDir) {
				return fmt.Errorf("%s is not her profile folder %s", p, c.ProfileDir)
			}
			return nil
		},
	}
	for k, r := range extra {
		m[k] = r
	}
	return m
}

func onlyMachinePackages(v string, _ Context) error {
	if v == "" {
		return fmt.Errorf("empty")
	}
	seen := map[string]bool{}
	for _, id := range strings.Split(v, ",") {
		known := false
		for _, m := range MachinePackages {
			if id == m {
				known = true
			}
		}
		if !known {
			return fmt.Errorf("%q is not a machine-wide package (%s)", id, strings.Join(MachinePackages, ", "))
		}
		if seen[id] {
			return fmt.Errorf("%q twice", id)
		}
		seen[id] = true
	}
	return nil
}

// Validate checks every entry before anything runs: a known step, at most once, only its allowed arguments with
// allowed values, its required ones present. The first failure refuses the whole plan.
func Validate(p Plan, c Context, tasks []MachineTask) error {
	if !sidPattern.MatchString(c.UserSID) {
		return &Refusal{Index: -1, Reason: fmt.Sprintf("the console session's user %q is not an account SID", c.UserSID)}
	}
	if len(p) == 0 {
		return &Refusal{Index: -1, Reason: "the plan is empty"}
	}
	byStep := map[string]MachineTask{}
	for _, t := range tasks {
		byStep[t.Step()] = t
	}
	seen := map[string]bool{}
	for i, e := range p {
		if seen[e.Step] {
			return &Refusal{Index: i, Step: e.Step, Reason: "the step comes twice"}
		}
		seen[e.Step] = true
		if s, ok := scriptSteps[e.Step]; ok {
			for _, name := range sortedKeys(e.Args) {
				rule, ok := s.Args[name]
				if !ok {
					return &Refusal{Index: i, Step: e.Step, Arg: name, Reason: "not an argument this step takes in machine scope"}
				}
				if err := rule(e.Args[name], c); err != nil {
					return &Refusal{Index: i, Step: e.Step, Arg: name, Reason: err.Error()}
				}
			}
			for _, name := range s.Required {
				if _, ok := e.Args[name]; !ok {
					return &Refusal{Index: i, Step: e.Step, Arg: name, Reason: "missing"}
				}
			}
			continue
		}
		if t, ok := byStep[e.Step]; ok {
			if err := t.Validate(e.Args, c); err != nil {
				var r *Refusal
				if asRefusal(err, &r) {
					r.Index, r.Step = i, e.Step
					return r
				}
				return &Refusal{Index: i, Step: e.Step, Reason: err.Error()}
			}
			continue
		}
		return &Refusal{Index: i, Step: e.Step, Reason: "not a machine-scope step"}
	}
	return nil
}

func asRefusal(err error, r **Refusal) bool {
	x, ok := err.(*Refusal)
	if ok {
		*r = x
	}
	return ok
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
