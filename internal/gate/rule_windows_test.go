//go:build windows

package gate

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The gate's three PowerShell texts about firewall rules, tested in three
// ways: by what their statements name (TestRepairLeavesForeignRulesAlone), by
// what they do to a fake firewall (testdata/fakefirewall.ps1), and once, on
// an ephemeral CI runner only, by what the real cmdlets make of them.

var ruleWant = Fingerprint{BlockEnabled: true, RuleShape: BlockRuleShape, RuleRemote: []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}}

// ruleTexts runs every caller of ps and returns the texts it gave PowerShell.
func ruleTexts(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	var name string
	w := &winSystem{shell: func(_ time.Duration, command string) (string, error) {
		if _, dup := out[name]; dup {
			t.Fatalf("%s runs PowerShell twice; name each text", name)
		}
		out[name] = command
		return `{}`, nil
	}}
	for _, x := range []struct {
		name string
		run  func() error
	}{
		{"Block(true)", func() error { return w.Block(true) }},
		{"Block(false)", func() error { return w.Block(false) }},
		{"ruleState", func() error { _, err := w.ruleState(); return err }},
		{"repairRule", func() error { return w.repairRule(ruleWant) }},
	} {
		name = x.name
		if err := x.run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if out[name] == "" {
			t.Fatalf("%s ran no PowerShell", name)
		}
	}
	return out
}

// Contracts §6 (8b807f8): the gate changes only the rule named BlockRuleName.
// A foreign enabled allow rule for TCP 22 (OpenSSH-Server-In-TCP, hers,
// another program's) is read and shown by the tamper check, never changed.
// PowerShell's own parser takes every text the gate runs apart, statement by
// statement and into every script block, and checkRuleText judges each
// command against a list of what is allowed, so a new way to change a rule
// is refused without being named here.
func TestRepairLeavesForeignRulesAlone(t *testing.T) {
	texts := ruleTexts(t)
	parsed := parsePS(t, texts)
	for name, wantWrites := range map[string]int{"Block(true)": 1, "Block(false)": 1, "ruleState": 0, "repairRule": 2} {
		writes, bad := checkRuleText(parsed[name])
		if len(bad) > 0 {
			t.Errorf("%s:\n  %s\n%s", name, strings.Join(bad, "\n  "), texts[name])
		}
		if writes != wantWrites {
			t.Errorf("%s changes rules in %d statements, want %d:\n%s", name, writes, wantWrites, texts[name])
		}
	}
	// The read stays: the tamper check sees the other enabled allow rules for TCP 22.
	if !slices.ContainsFunc(parsed["ruleState"].Commands, func(c psCommand) bool {
		return c.Name == "Get-NetFirewallPortFilter" && strings.Contains(c.Text, "-Protocol TCP")
	}) {
		t.Error("the tamper read no longer reads the other rules for TCP 22")
	}
}

// The check refuses what it is for. Each text is one a change could bring in:
// the first four are the mutants that the r3 review planted and that the
// test before this one let through.
func TestCheckRuleTextRefuses(t *testing.T) {
	const mine = "Set-NetFirewallRule -Name 'JulesFernwartungSSHSperren' -Enabled True"
	texts := map[string]string{
		"a foreign disable behind ; on the block rule's line": mine + "; Disable-NetFirewallRule -DisplayName 'OpenSSH SSH Server (sshd)'",
		"netsh":                                 mine + "\nnetsh advfirewall firewall set rule name=\"OpenSSH-Server-In-TCP\" new enable=no | Out-Null",
		"the block rule by its DisplayName":     "Set-NetFirewallRule -DisplayName 'Jules Fernwartung (SSH) sperren' -Enabled True",
		"the TCP 22 read disables what it read": "$o = @(Get-NetFirewallPortFilter -Protocol TCP | Get-NetFirewallRule | ForEach-Object { $_ | Disable-NetFirewallRule; $_.Name })",
		"both selectors":                        mine + " -DisplayName 'x'",
		"the Name shortened to a wildcard":      "Set-NetFirewallRule -Name 'Jules*' -Enabled True",
		"the Name in a variable":                "Set-NetFirewallRule -Name $n -Enabled True",
		"two Names":                             "Set-NetFirewallRule -Name 'JulesFernwartungSSHSperren','Tailscale-In' -Enabled True",
		"no Name":                               "Set-NetFirewallRule -Enabled True",
		"the Name by position":                  "Set-NetFirewallRule 'JulesFernwartungSSHSperren' -Enabled True",
		"rules from the pipeline":               "Get-NetFirewallRule | " + mine,
		"splatting":                             "Set-NetFirewallRule @p",
		"a selector cut short":                  "Set-NetFirewallRule -DisplayN 'x' -Enabled True",
		"another store":                         mine + " -PolicyStore ActiveStore",
		"a remove":                              "Remove-NetFirewallRule -Name 'JulesFernwartungSSHSperren'",
		"a CIM write":                           "Get-CimInstance -Namespace root/standardcimv2 MSFT_NetFirewallRule | Set-CimInstance -Property @{Enabled=2}",
		"a filter write":                        "Get-NetFirewallPortFilter | Set-NetFirewallPortFilter -RemotePort 1",
		"COM":                                   "(New-Object -ComObject HNetCfg.FwPolicy2).Rules.Remove('Tailscale-In')",
		"a method":                              "$r.Disable()",
		"a command in a variable":               "& $c -Name 'JulesFernwartungSSHSperren'",
		"a command in a string":                 "Invoke-Expression 'x'",
		"a .NET type":                           "[Activator]::CreateInstance([type]::GetTypeFromProgID('HNetCfg.FwPolicy2'))",
	}
	parsed := parsePS(t, texts)
	for name := range texts {
		if _, bad := checkRuleText(parsed[name]); len(bad) == 0 {
			t.Errorf("%s got through: %s", name, texts[name])
		}
	}
}

// Every command line the gate runs is known here: ps, whose callers
// ruleTexts runs, and the guard task's read. A new caller belongs in
// ruleTexts first.
func TestEveryCommandOfTheGateIsKnown(t *testing.T) {
	got := map[string][]string{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				s, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, _ := s.X.(*ast.Ident); s.Sel.Name == "ps" || x != nil && x.Name == "exec" && strings.HasPrefix(s.Sel.Name, "Command") {
					got[s.Sel.Name] = append(got[s.Sel.Name], fn.Name.Name)
				}
				return true
			})
		}
	}
	for _, v := range got {
		sort.Strings(v)
	}
	want := map[string][]string{
		"ps":             {"Block", "repairRule", "ruleState"},
		"CommandContext": {"guardTaskSHA256", "ps"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the gate's calls that run a program: %v, want %v", got, want)
	}
}

// psText is one PowerShell text taken apart by PowerShell's own parser.
type psText struct {
	Errors   []string    // parse errors
	Commands []psCommand // every command, at any depth
	Members  []string    // method calls and static members: none is allowed
}

type psCommand struct {
	Name     string // "" when the name is not a constant
	Text     string
	Position int     // in its pipeline
	Args     []psArg // in order
}

type psArg struct {
	Param string // "-Name" as "Name"; "" for a value
	Const string // a value's text, when it is one constant
	Text  string
}

// ruleReads are the commands that only read or shape what was read.
var ruleReads = []string{
	"Get-NetFirewallRule", "Get-NetFirewallAddressFilter", "Get-NetFirewallPortFilter", "Get-NetFirewallApplicationFilter",
	"Get-NetFirewallServiceFilter", "Get-NetFirewallInterfaceTypeFilter", "Get-NetFirewallInterfaceFilter", "Get-NetFirewallSecurityFilter",
	"Where-Object", "ForEach-Object", "ConvertTo-Json", "Out-Null",
}

// ruleWriteParams are the parameters a rule-changing statement may take: the
// block rule's Name and the rule's own properties, spelled out. No other
// selector, store or session is among them.
var ruleWriteParams = []string{
	"Name", "Enabled", "Direction", "Action", "Protocol", "LocalPort", "RemotePort", "LocalAddress", "RemoteAddress", "Profile",
	"Program", "Package", "Service", "InterfaceAlias", "InterfaceType", "LocalUser", "RemoteUser", "RemoteMachine",
	"Authentication", "Encryption", "Platform", "Owner", "EdgeTraversalPolicy", "ErrorAction",
}

// checkRuleText counts the statements that change a rule, and lists what
// contracts §6 does not allow: anything but the reads above and Set- or
// New-NetFirewallRule that begins its statement and names exactly the block
// rule, by -Name, as a constant.
func checkRuleText(p psText) (writes int, bad []string) {
	for _, e := range p.Errors {
		bad = append(bad, "does not parse: "+e)
	}
	for _, m := range p.Members {
		bad = append(bad, "calls a member: "+m)
	}
	for _, c := range p.Commands {
		if slices.Contains(ruleReads, c.Name) {
			continue
		}
		writes++
		if c.Name != "Set-NetFirewallRule" && c.Name != "New-NetFirewallRule" {
			bad = append(bad, "not a command the gate may run: "+c.Text)
			continue
		}
		if c.Position != 0 {
			bad = append(bad, "takes its rules from the pipeline: "+c.Text)
		}
		var names []string
		for i, a := range c.Args {
			value := i > 0 && c.Args[i-1].Param != ""
			switch {
			case a.Param == "" && !value:
				bad = append(bad, "an argument without its parameter ("+a.Text+"): "+c.Text)
			case a.Param == "" && c.Args[i-1].Param == "Name":
				names = append(names, a.Const)
			case a.Param == "", slices.Contains(ruleWriteParams, a.Param),
				a.Param == "NewDisplayName" && c.Name == "Set-NetFirewallRule",
				a.Param == "DisplayName" && c.Name == "New-NetFirewallRule": // the new rule's text, not a selector
			default:
				bad = append(bad, "takes -"+a.Param+": "+c.Text)
			}
		}
		if !slices.Equal(names, []string{BlockRuleName}) {
			bad = append(bad, fmt.Sprintf("does not name the block rule alone (-Name %q): %s", names, c.Text))
		}
	}
	return writes, bad
}

//go:embed testdata/parse.ps1
var parsePS1 string

// parsePS takes the texts apart in one Windows PowerShell 5.1, the edition
// the gate runs. It runs none of them.
func parsePS(t *testing.T, texts map[string]string) map[string]psText {
	t.Helper()
	dir := t.TempDir()
	in, err := json.Marshal(texts)
	if err != nil {
		t.Fatal(err)
	}
	inFile, script := filepath.Join(dir, "texts.json"), filepath.Join(dir, "parse.ps1")
	for f, b := range map[string][]byte{inFile: in, script: []byte(parsePS1)} {
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, testPowerShell(t), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, inFile)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("parse.ps1: %v\n%s%s", err, b, stderr.String())
	}
	out := map[string]psText{}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("parse.ps1 wrote %q: %v", b, err)
	}
	for name := range texts {
		if len(out[name].Commands)+len(out[name].Members) == 0 {
			t.Fatalf("parse.ps1 found nothing in %s: %q", name, texts[name])
		}
	}
	return out
}

func testPowerShell(t *testing.T) string {
	t.Helper()
	w, err := newWinSystem(Identity{}, "")
	if err != nil {
		t.Fatal(err)
	}
	return w.powershell
}

// fakeRule is one rule of testdata/fakefirewall.ps1, with every property the
// cmdlets read or write.
type fakeRule map[string]any

//go:embed testdata/fakefirewall.ps1
var fakeFirewallPS1 string

// fakeFirewall runs the gate's texts in Windows PowerShell with every
// firewall cmdlet replaced by one that works on a file. The prelude switches
// module loading off, so a cmdlet it does not replace is an unknown command:
// no text can reach this machine's firewall.
type fakeFirewall struct {
	t    *testing.T
	file string
	fail string // the cmdlet whose next call fails before it changes anything
}

func newFakeFirewall(t *testing.T, rules ...fakeRule) (*winSystem, *fakeFirewall) {
	t.Helper()
	f := &fakeFirewall{t: t, file: filepath.Join(t.TempDir(), "rules.json")}
	b, err := json.Marshal(append([]fakeRule{}, rules...))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	ps := testPowerShell(t)
	return &winSystem{shell: func(_ time.Duration, command string) (string, error) {
		prelude := strings.NewReplacer("@FILE@", f.file, "@FAIL@", f.fail).Replace(fakeFirewallPS1)
		// The real ps, on a view of the machine without a stand-in.
		return (&winSystem{powershell: ps}).ps(time.Minute, prelude+"\n"+command)
	}}, f
}

// rules returns the fake firewall's rules by Name.
func (f *fakeFirewall) rules() map[string]fakeRule {
	f.t.Helper()
	b, err := os.ReadFile(f.file)
	if err != nil {
		f.t.Fatal(err)
	}
	var list []fakeRule
	if err := json.Unmarshal(b, &list); err != nil {
		f.t.Fatalf("%s: %v", b, err)
	}
	out := map[string]fakeRule{}
	for _, r := range list {
		name, _ := r["Name"].(string)
		if _, dup := out[name]; dup {
			f.t.Fatalf("two rules named %s: %s", name, b)
		}
		out[name] = r
	}
	return out
}

// plainRule is a rule as New-NetFirewallRule makes it with no filter given.
func plainRule(name, action string, port string) fakeRule {
	return fakeRule{
		"Name": name, "DisplayName": name, "Enabled": "True", "Direction": "Inbound", "Action": action, "Profile": "Any",
		"Platform": []string{}, "Owner": "", "EdgeTraversalPolicy": "Block",
		"Protocol": "TCP", "LocalPort": port, "RemotePort": "Any", "LocalAddress": "Any", "RemoteAddress": []string{"Any"},
		"Program": "Any", "Package": "", "Service": "Any", "InterfaceAlias": "Any", "InterfaceType": "Any",
		"LocalUser": "Any", "RemoteUser": "Any", "RemoteMachine": "Any", "Authentication": "NotRequired", "Encryption": "NotRequired",
	}
}

func blockRule() fakeRule {
	r := plainRule(BlockRuleName, "Block", "22")
	// Windows keeps ruleWant's addresses in this spelling.
	r["DisplayName"], r["RemoteAddress"] = BlockRuleDisplayName, []string{"100.64.0.0/255.192.0.0", "fd7a:115c:a1e0::/48"}
	return r
}

// observedRule is the fingerprint's rule fields as the gate reads them.
func observedRule(t *testing.T, w *winSystem) Fingerprint {
	t.Helper()
	r, err := w.ruleState()
	if err != nil {
		t.Fatal(err)
	}
	return Fingerprint{BlockEnabled: r.Enabled, RuleShape: r.Shape, RuleRemote: r.Remote, OtherPort22Rules: r.Others}
}

// The rule's narrowings (r3 finding 3), each of which leaves a block rule
// that blocks less than it says, and what shows each one. On the runner's
// firewall each half is applied in its order: Windows takes no user list
// beside a service, and takes authentication, encryption and remote users
// only on a rule that allows.
type narrowing struct {
	prop, value, field string
}

var narrowings = [][]narrowing{{
	{"RemotePort", "1", "rule_shape"}, // the finding's own case: only connections from source port 1
	{"LocalPort", "2222", "rule_shape"},
	{"Protocol", "UDP", "rule_shape"},
	{"Direction", "Outbound", "rule_shape"},
	{"Action", "Allow", "rule_shape"},
	{"Profile", "Domain", "rule_shape"},
	{"Program", `C:\x.exe`, "rule_shape"},
	{"Package", "S-1-15-2-1", "rule_shape"},
	{"Service", "x", "rule_shape"},
	{"InterfaceType", "Wireless", "rule_shape"},
	{"InterfaceAlias", anAlias, "rule_shape"},
	{"LocalAddress", "192.0.2.1", "rule_shape"},
	{"Platform", "6.0", "rule_shape"},
	{"Owner", "S-1-5-19", "rule_shape"},
	{"RemoteAddress", "192.0.2.1", "rule_remote"},
	{"Enabled", "False", "block_enabled"},
}, {
	{"LocalUser", "D:(A;;CC;;;S-1-5-19)", "rule_shape"},
	{"Action", "Allow", "rule_shape"},
	{"Authentication", "Required", "rule_shape"},
	{"Encryption", "Required", "rule_shape"},
	{"RemoteUser", "D:(A;;CC;;;S-1-5-19)", "rule_shape"},
	{"RemoteMachine", "D:(A;;CC;;;S-1-5-19)", "rule_shape"},
}}

// anAlias stands for an interface's name; Windows takes only one it has.
const anAlias = "an interface"

// Each narrowing alone is a drift on its field, and Repair takes all of them
// off in place, together with a foreign rule it leaves as it was.
func TestRuleNarrowingsShowAndRepair(t *testing.T) {
	// One rule per narrowing, each read by the gate's own text under its Name.
	all := blockRule()
	for _, half := range narrowings {
		names, rules, texts := []string{"plain"}, []fakeRule{}, []string{}
		for _, n := range half {
			all[n.prop] = n.value
			names = append(names, "narrowed-"+n.prop)
		}
		for i, name := range names {
			r := blockRule()
			r["Name"] = name
			if i > 0 {
				r[half[i-1].prop] = half[i-1].value
			}
			rules = append(rules, r)
			texts = append(texts, fmt.Sprintf(ruleScript, name, name))
		}
		w, _ := newFakeFirewall(t, rules...)
		out, err := w.ps(time.Minute, strings.Join(texts, "\n"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")
		if len(lines) != len(names) {
			t.Fatalf("%d readings, want %d:\n%s", len(lines), len(names), out)
		}
		for i, line := range lines {
			r, err := parseRuleReading(line)
			if err != nil {
				t.Fatal(err)
			}
			d := Compare(ruleWant, Fingerprint{BlockEnabled: r.Enabled, RuleShape: r.Shape, RuleRemote: r.Remote})
			if i == 0 {
				if len(d) != 0 {
					t.Errorf("the rule as setup makes it drifts: %+v", d)
				}
			} else if n := half[i-1]; len(d) != 1 || d[0].Field != n.field {
				t.Errorf("%s %s: drift %+v, want one on %s", n.prop, n.value, d, n.field)
			}
		}
	}

	// All of them at once, beside a foreign rule.
	want := ruleWant
	want.OtherPort22Rules = []string{"OpenSSH-Server-In-TCP"}
	foreign := plainRule("OpenSSH-Server-In-TCP", "Allow", "22")
	w, f := newFakeFirewall(t, all, foreign)
	if err := w.repairRule(want); err != nil {
		t.Fatal(err)
	}
	sameRule(t, f.rules()[BlockRuleName], blockRule())
	sameRule(t, f.rules()["OpenSSH-Server-In-TCP"], foreign)
	if n := len(f.rules()); n != 2 {
		t.Errorf("%d rules after the repair, want 2", n)
	}
	if d := Compare(want, observedRule(t, w)); len(d) != 0 {
		t.Errorf("drift after the repair: %+v", d)
	}
}

// r3 finding 4 (Art 8): a repair that fails leaves the block rule that
// stood; there is no moment without one.
func TestRepairFailureKeepsTheRule(t *testing.T) {
	drifted := blockRule()
	drifted["Profile"] = "Domain"
	for _, fail := range []string{"New-NetFirewallRule", "Set-NetFirewallRule"} {
		w, f := newFakeFirewall(t, drifted)
		f.fail = fail
		err := w.repairRule(ruleWant)
		got := f.rules()[BlockRuleName]
		if got == nil {
			t.Fatalf("%s failed and the machine has no block rule (repair: %v)", fail, err)
		}
		if fail == "Set-NetFirewallRule" {
			if err == nil || !strings.Contains(err.Error(), "planted failure") {
				t.Errorf("%s failed: repair says %v", fail, err)
			}
			sameRule(t, got, drifted)
			continue
		}
		// Nothing to create: the repair does not call the cmdlet that fails.
		if err != nil {
			t.Errorf("%s fails, but the rule stands: %v", fail, err)
		}
		sameRule(t, got, blockRule())
	}
}

// A missing rule is created, and a rule that does not take the shape is an
// error, not a repair.
func TestRepairCreatesAndReadsBack(t *testing.T) {
	w, f := newFakeFirewall(t)
	if err := w.repairRule(ruleWant); err != nil {
		t.Fatal(err)
	}
	sameRule(t, f.rules()[BlockRuleName], blockRule())

	stuck := blockRule()
	stuck["Profile"], stuck["Stuck"] = "Domain", "Profile"
	w, f = newFakeFirewall(t, stuck)
	if err := w.repairRule(ruleWant); err == nil || !strings.Contains(err.Error(), "profile=Domain") {
		t.Errorf("a rule that keeps profile Domain: repair says %v", err)
	}
	if f.rules()[BlockRuleName] == nil {
		t.Error("the rule is gone")
	}
}

func sameRule(t *testing.T, got, want fakeRule) {
	t.Helper()
	norm := func(r fakeRule) map[string]string {
		out := map[string]string{}
		for k, v := range r {
			b, _ := json.Marshal(v)
			var list []any
			if json.Unmarshal(b, &list) != nil {
				list = []any{v}
			}
			out[k] = fmt.Sprint(list...)
		}
		return out
	}
	if g, w := norm(got), norm(want); !reflect.DeepEqual(g, w) {
		t.Errorf("rule:\n got %v\nwant %v", g, w)
	}
}

// The real cmdlets, on GitHub's runner: elevated, thrown away after the job.
// This is the only place where the texts meet a real firewall before the
// VM's run, and it holds BlockRuleShape against what Windows really reads
// back. Everywhere else it is skipped: a test never writes into a live
// firewall.
func TestBlockRuleOnTheRunnersFirewall(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("only on GitHub's ephemeral runner: it creates a firewall rule")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("the runner is not elevated: this test did not run")
	}
	w, err := newWinSystem(Identity{}, "")
	if err != nil {
		t.Fatal(err)
	}
	const foreign = "JulesTestFremd22"
	run := func(command string) string {
		t.Helper()
		out, err := w.ps(2*time.Minute, "$ErrorActionPreference = 'Stop'\n"+command)
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		return out
	}
	t.Cleanup(func() {
		_, _ = w.ps(2*time.Minute, "Remove-NetFirewallRule -Name '"+BlockRuleName+"','"+foreign+"' -ErrorAction SilentlyContinue")
	})
	if _, err := w.ruleState(); err == nil {
		t.Fatal("the runner already has the block rule")
	}
	run("New-NetFirewallRule -Name '" + foreign + "' -DisplayName 'x' -Direction Inbound -Action Allow -Protocol TCP -LocalPort 22 -RemoteAddress 192.0.2.1 | Out-Null")

	// Missing: created, in the shape BlockRuleShape says.
	if err := w.repairRule(ruleWant); err != nil {
		t.Fatalf("create: %v", err)
	}
	baseline := observedRule(t, w)
	if !baseline.BlockEnabled || baseline.RuleShape != BlockRuleShape || !slices.Contains(baseline.OtherPort22Rules, foreign) {
		t.Fatalf("as created: %+v, want enabled, shape %q and %s among the others", baseline, BlockRuleShape, foreign)
	}
	if d := Compare(Fingerprint{BlockEnabled: true, RuleShape: BlockRuleShape, RuleRemote: ruleWant.RuleRemote, OtherPort22Rules: baseline.OtherPort22Rules}, baseline); len(d) != 0 {
		t.Errorf("as created, against setup's own addresses: %+v", d)
	}
	// Off and on, by the gate's own switch.
	for _, on := range []bool{false, true} {
		if err := w.Block(on); err != nil {
			t.Fatal(err)
		}
		if observedRule(t, w).BlockEnabled != on {
			t.Errorf("Block(%t) left the rule at %t", on, !on)
		}
	}

	// Narrowed in one way after the other: Windows takes each, each shows,
	// and Repair takes them all off again in one call, back to the recorded
	// baseline.
	alias := run("(Get-NetAdapter | Select-Object -First 1).Name")
	for _, half := range narrowings {
		var steps []string
		for _, n := range half {
			steps = append(steps, fmt.Sprintf("try { Set-NetFirewallRule -Name '%s' -%s '%s' -ErrorAction Stop; '%[2]s taken' } catch { '%[2]s refused: ' + ($_.Exception.Message -replace '\\s+', ' ') }\n",
				BlockRuleName, n.prop, strings.Replace(n.value, anAlias, alias, 1))+fmt.Sprintf(ruleScript, BlockRuleName, BlockRuleName))
		}
		lines := strings.Split(strings.ReplaceAll(run(strings.Join(steps, "\n")), "\r", ""), "\n")
		if len(lines) != 2*len(half) {
			t.Fatalf("%d lines, want two per narrowing:\n%s", len(lines), strings.Join(lines, "\n"))
		}
		last := baseline
		for i, n := range half {
			r, err := parseRuleReading(lines[2*i+1])
			if err != nil {
				t.Fatal(err)
			}
			now := Fingerprint{BlockEnabled: r.Enabled, RuleShape: r.Shape, RuleRemote: r.Remote, OtherPort22Rules: r.Others}
			if d := Compare(last, now); lines[2*i] != n.prop+" taken" || len(d) != 1 || d[0].Field != n.field {
				t.Errorf("%s: drift %+v, want one on %s", lines[2*i], d, n.field)
			}
			last = now
		}
		if err := w.repairRule(baseline); err != nil {
			t.Fatalf("repair with the recorded baseline: %v", err)
		}
		if d := Compare(baseline, observedRule(t, w)); len(d) != 0 {
			t.Errorf("drift after the repair: %+v", d)
		}
	}
	if got := run("(Get-NetFirewallRule -Name '" + foreign + "').Enabled"); got != "True" {
		t.Errorf("the foreign rule is %q after the repair", got)
	}

	// A repair Windows refuses leaves the rule that stands (r3 finding 4).
	bad := baseline
	bad.RuleRemote = []string{"192.0.2.9-192.0.2.1"} // a range backwards
	if err := w.repairRule(bad); err == nil {
		t.Error("Windows took a backwards range")
	}
	if d := Compare(baseline, observedRule(t, w)); len(d) != 0 {
		t.Errorf("a refused repair changed the rule: %+v", d)
	}
}
