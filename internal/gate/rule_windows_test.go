//go:build windows

package gate

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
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

	"github.com/Jules-Solutions/jules-installer/internal/winenv/winenvtest"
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
	for name, wantWrites := range map[string]int{"Block(true)": 1, "Block(false)": 1, "ruleState": 0, "repairRule": 8} {
		writes, bad := checkRuleText(parsed[name])
		if len(bad) > 0 {
			t.Errorf("%s:\n  %s\n%s", name, strings.Join(bad, "\n  "), texts[name])
		}
		if len(parsed[name].Commands) == 0 || parsed[name].Commands[0].Name != "Import-Module" {
			t.Errorf("%s does not name its module first: the first call after a start would search for it", name)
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
		"another module":                        "Import-Module Defender",
		"a module and more":                     "Import-Module NetSecurity -Function 'Disable-NetFirewallRule'",
		"a foreign remove":                      "Remove-NetFirewallRule -Name 'Tailscale-In'",
		"a remove of what a read found":         "Get-NetFirewallRule -Name 'JulesFernwartungSSHSperren' | Remove-NetFirewallRule",
		"a policy app id taken off in place":    mine + " -PolicyAppId ''",
		"a stand-in that is set":                "Set-NetFirewallRule -Name 'JulesFernwartungSSHSperrenErsatz' -Enabled False",
		"a CIM write":                           "Get-CimInstance -Namespace root/standardcimv2 MSFT_NetFirewallRule | Set-CimInstance -Property @{Enabled=2}",
		"a filter write":                        "Get-NetFirewallPortFilter | Set-NetFirewallPortFilter -RemotePort 1",
		"COM":                                   "(New-Object -ComObject HNetCfg.FwPolicy2).Rules.Remove('Tailscale-In')",
		"a method":                              "$r.Disable()",
		"a command in a variable":               "& $c -Name 'JulesFernwartungSSHSperren'",
		"a command in a string":                 "Invoke-Expression 'x'",
		"a .NET type":                           "[Activator]::CreateInstance([type]::GetTypeFromProgID('HNetCfg.FwPolicy2'))",
		"a method called by its name":           "$ExecutionContext.InvokeCommand | ForEach-Object InvokeScript 'Disable-NetFirewallRule -Name x'",
		"a method called by -MemberName":        "$r | ForEach-Object -MemberName Disable",
		"a new meaning for a read":              "${alias:Get-NetFirewallRule} = 'Disable-NetFirewallRule'; Get-NetFirewallRule -Name 'Tailscale-In'",
		"a new body for a command":              "${function:Out-Null} = 'netsh advfirewall reset'; 1 | Out-Null",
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
				call := s.Sel.Name
				if x, _ := s.X.(*ast.Ident); x != nil && (x.Name == "exec" || x.Name == "winenv") && strings.HasPrefix(call, "Command") {
					call = x.Name + "." + call
				} else if call != "ps" && call != "runPS" {
					return true
				}
				got[call] = append(got[call], fn.Name.Name)
				return true
			})
		}
	}
	for _, v := range got {
		sort.Strings(v)
	}
	want := map[string][]string{
		"ps":             {"Block", "repairRule", "ruleState"},
		"runPS":          {"ps"},
		"winenv.Command": {"guardTaskSHA256", "runPS"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the gate's calls that run a program: %v, want %v", got, want)
	}
}

// psText is one PowerShell text taken apart by PowerShell's own parser.
type psText struct {
	Errors   []string    // parse errors
	Commands []psCommand // every command, at any depth
	Members  []string    // method calls, static members, redirections, assignments to a drive: none is allowed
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
	Block bool   // the value is a script block, whose commands are in the list too
	Text  string
}

// ruleReads are the commands that only read or shape what was read.
var ruleReads = []string{
	"Get-NetFirewallRule", "Get-NetFirewallAddressFilter", "Get-NetFirewallPortFilter", "Get-NetFirewallApplicationFilter",
	"Get-NetFirewallServiceFilter", "Get-NetFirewallInterfaceTypeFilter", "Get-NetFirewallInterfaceFilter", "Get-NetFirewallSecurityFilter",
	"ConvertTo-Json", "Out-Null",
}

// ruleLoops run the script blocks they are given, and nothing else: with a
// name in the place of a block they call that method.
var ruleLoops = []string{"Where-Object", "ForEach-Object"}

// ruleWriteParams are the parameters a rule-changing statement may take: the
// block rule's Name and the rule's own properties, spelled out. No other
// selector, store or session is among them.
var ruleWriteParams = []string{
	"Name", "Enabled", "Direction", "Action", "Protocol", "LocalPort", "RemotePort", "LocalAddress", "RemoteAddress", "Profile",
	"Program", "Package", "Service", "InterfaceAlias", "InterfaceType", "LocalUser", "RemoteUser", "RemoteMachine",
	"Authentication", "Encryption", "Platform", "Owner", "EdgeTraversalPolicy", "ErrorAction",
	"DynamicTarget", "LocalOnlyMapping", "LooseSourceMapping", "PackageFamilyName", "RemoteDynamicKeywordAddresses",
}

// checkRuleText counts the statements that change a rule, and lists what
// contracts §6 does not allow: anything but the reads above and a Set-, New-
// or Remove-NetFirewallRule that begins its statement and names exactly the
// block rule, by -Name, as a constant. New and Remove may name its stand-in.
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
		if slices.Contains(ruleLoops, c.Name) {
			if len(c.Args) != 1 || !c.Args[0].Block {
				bad = append(bad, "runs something else than one script block: "+c.Text)
			}
			continue
		}
		if c.Name == "Import-Module" {
			if len(c.Args) != 1 || c.Args[0].Const != "NetSecurity" {
				bad = append(bad, "loads something else than the firewall's module: "+c.Text)
			}
			continue
		}
		writes++
		mine := []string{BlockRuleName, BlockRuleStandInName}
		switch c.Name {
		case "New-NetFirewallRule", "Remove-NetFirewallRule":
		case "Set-NetFirewallRule":
			mine = mine[:1]
		default:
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
		if len(names) != 1 || !slices.Contains(mine, names[0]) {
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
	t     *testing.T
	file  string
	fail  string   // the cmdlet whose calls fail before they change anything; for a read also "cmdlet Name", that Name only
	lacks []string // the properties this Windows does not have
	guard bool     // a change that leaves no block rule where one stood is an error
}

func newFakeFirewall(t *testing.T, rules ...fakeRule) (*winSystem, *fakeFirewall) {
	t.Helper()
	winenvtest.Elevated(t)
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
		guard := ""
		if f.guard {
			guard = "on"
		}
		prelude := strings.NewReplacer("@FILE@", f.file, "@FAIL@", f.fail, "@LACKS@", strings.Join(f.lacks, ","), "@GUARD@", guard).Replace(fakeFirewallPS1)
		// The real runPS. That the text did not load the real module is
		// checked after every run.
		return (&winSystem{powershell: ps}).runPS(time.Minute, prelude+"\n"+command+"\nif (Get-Module NetSecurity) { throw 'the real NetSecurity module is loaded' }")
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
		"DynamicTarget": "Any", "LocalOnlyMapping": false, "LooseSourceMapping": false, "PolicyAppId": "", "PackageFamilyName": "",
		"RemoteDynamicKeywordAddresses": []string{},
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
// firewall each group is applied in its order, because Windows takes some of
// them only beside others: a protocol puts the ports back to Any, a user list
// does not go with a service, authentication, encryption and remote users
// need a rule that allows, a dynamic target needs any port and any address,
// and a mapping flag needs UDP. The two flags show as nothing of their own:
// what they need shows, and Repair fails on a flag it does not take off.
type narrowing struct {
	prop, value, field string // value: a text, or PowerShell's $true
}

// plain is the value as the fake firewall's file has it.
func (n narrowing) plain() any {
	if n.value == "$true" {
		return true
	}
	return n.value
}

var narrowings = [][]narrowing{{
	{"RemotePort", "1", "rule_shape"}, // the finding's own case: only connections from source port 1
	{"LocalPort", "2222", "rule_shape"},
	{"Profile", "Domain", "rule_shape"},
	{"Program", `C:\x.exe`, "rule_shape"},
	{"Package", "S-1-15-2-1", "rule_shape"},
	{"Service", "x", "rule_shape"},
}, {
	{"Protocol", "UDP", "rule_shape"},
	{"LocalOnlyMapping", "$true", ""},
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
}, {
	// Taking these two off in place stalled a whole Windows (measured):
	// Repair replaces this rule.
	{"LocalUser", "D:(A;;CC;;;S-1-5-19)", "rule_shape"},
	{"PolicyAppId", "x", "rule_shape"},
}, {
	{"PackageFamilyName", "x_8wekyb3d8bbwe", "rule_shape"},
	{"RemoteDynamicKeywordAddresses", "{11111111-2222-3333-4444-555555555555}", "rule_shape"},
}, {
	{"LocalPort", "Any", "rule_shape"},
	{"RemoteAddress", "Any", "rule_remote"},
	{"DynamicTarget", "WifiDirectDisplay", "rule_shape"},
}, {
	{"Protocol", "UDP", "rule_shape"},
	{"RemoteAddress", "Any", "rule_remote"},
	{"Action", "Allow", "rule_shape"},
	{"Direction", "Outbound", "rule_shape"},
	{"LooseSourceMapping", "$true", ""},
}}

// newerProps are the properties an older Windows does not have.
var newerProps = []string{"PolicyAppId", "PackageFamilyName", "RemoteDynamicKeywordAddresses"}

// anAlias stands for an interface's name; Windows takes only one it has.
const anAlias = "an interface"

// Each narrowing alone is a drift on its field, and Repair takes all but the
// policy app id off in place, beside a foreign rule it leaves as it was.
func TestRuleNarrowingsShowAndRepair(t *testing.T) {
	// One rule per narrowing, each read by the gate's own text under its Name.
	all := blockRule()
	for _, group := range narrowings {
		names, rules, texts := []string{"plain"}, []fakeRule{}, []string{}
		for _, n := range group {
			if n.prop != "PolicyAppId" {
				all[n.prop] = n.plain()
			}
			names = append(names, "narrowed-"+n.prop)
		}
		for i, name := range names {
			r := blockRule()
			r["Name"] = name
			if i > 0 {
				r[group[i-1].prop] = group[i-1].plain()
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
			} else if n := group[i-1]; !driftsOn(d, n.field) {
				t.Errorf("%s %s: drift %+v, want one on %q", n.prop, n.value, d, n.field)
			}
		}
	}

	// All of them at once, beside a foreign rule.
	want := ruleWant
	want.OtherPort22Rules = []string{"OpenSSH-Server-In-TCP"}
	foreign := plainRule("OpenSSH-Server-In-TCP", "Allow", "22")
	w, f := newFakeFirewall(t, all, foreign)
	f.fail = "New-NetFirewallRule" // in place: Repair makes no rule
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

// driftsOn tells whether d is one finding on field, or none when field is "".
func driftsOn(d []Drift, field string) bool {
	if field == "" {
		return len(d) == 0
	}
	return len(d) == 1 && d[0].Field == field
}

// A rule with a policy app id, or with the condition that one leaves behind
// in LocalUser, cannot be mended. Repair puts a new one in its place, and a
// block rule stands at every moment: the fake firewall refuses the change
// that would end that. A repair that fails or is cut short leaves a block
// rule too, and the next one finishes.
func TestRepairReplacesATaggedRule(t *testing.T) {
	tagged, cleared, standIn, stale := blockRule(), blockRule(), blockRule(), blockRule()
	tagged["PolicyAppId"], tagged["LocalUser"] = "x", "O:SYG:SYD:(XA;;CC;;;WD;(Exists POLICYAPPID://x))"
	cleared["LocalUser"] = "O:SYG:SYD:(XA;;CC;;;WD;(Exists POLICYAPPID://))"
	cleared["Profile"] = "Domain"
	standIn["Name"], stale["Name"] = BlockRuleStandInName, BlockRuleStandInName
	// Left while the gate was open, and narrowed since: no use as a stand-in.
	stale["Enabled"], stale["Profile"] = "False", "Domain"
	foreign := plainRule("OpenSSH-Server-In-TCP", "Allow", "22")
	want := ruleWant
	want.OtherPort22Rules = []string{"OpenSSH-Server-In-TCP"}
	for name, rules := range map[string][]fakeRule{
		"a policy app id":                {tagged},
		"what one leaves behind":         {cleared},
		"cut short before the removal":   {tagged, standIn},
		"cut short after the removal":    {standIn},
		"cut short before the last step": {blockRule(), standIn},
		"an old stand-in, disabled":      {tagged, stale},
		"an old stand-in alone":          {blockRule(), stale},
	} {
		w, f := newFakeFirewall(t, append([]fakeRule{foreign}, rules...)...)
		f.guard = true
		if len(rules) == 2 {
			got := observedRule(t, w)
			if !strings.HasSuffix(got.RuleShape, StandInLeft) || !slices.Equal(got.OtherPort22Rules, want.OtherPort22Rules) {
				t.Errorf("%s: shape %q, other rules %q; want the stand-in in the shape", name, got.RuleShape, got.OtherPort22Rules)
			}
		}
		if err := w.repairRule(want); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if n := len(f.rules()); n != 2 {
			t.Errorf("%s: %d rules after the repair, want 2: %v", name, n, f.rules())
		}
		sameRule(t, f.rules()[BlockRuleName], blockRule())
		sameRule(t, f.rules()["OpenSSH-Server-In-TCP"], foreign)
		if d := Compare(want, observedRule(t, w)); len(d) != 0 {
			t.Errorf("%s: drift after the repair: %+v", name, d)
		}
	}
	// A rule whose Name only begins like the stand-in's: not shown, not touched.
	other := blockRule()
	other["Name"] = BlockRuleStandInName + "2"
	w, f := newFakeFirewall(t, blockRule(), other)
	if d := Compare(ruleWant, observedRule(t, w)); len(d) != 0 {
		t.Errorf("a rule named %s: drift %+v", other["Name"], d)
	}
	if err := w.repairRule(ruleWant); err != nil {
		t.Errorf("a rule named %s: %v", other["Name"], err)
	}
	sameRule(t, f.rules()[BlockRuleStandInName+"2"], other)

	// Whether a stand-in is left cannot be told, or it cannot be removed: the
	// repair says so and does not report success.
	for _, fail := range []string{"Get-NetFirewallRule " + BlockRuleStandInName + "*", "Remove-NetFirewallRule"} {
		w, f := newFakeFirewall(t, blockRule(), standIn)
		f.guard, f.fail = true, fail
		if err := w.repairRule(ruleWant); err == nil || !strings.Contains(err.Error(), "planted failure") {
			t.Errorf("%s fails, a stand-in is left: repair says %v", fail, err)
		}
		if f.rules()[BlockRuleStandInName] == nil {
			t.Errorf("%s fails: the stand-in is gone", fail)
		}
	}
	for _, fail := range []string{"New-NetFirewallRule", "Remove-NetFirewallRule"} {
		w, f := newFakeFirewall(t, tagged)
		f.guard, f.fail = true, fail
		if err := w.repairRule(ruleWant); err == nil || !strings.Contains(err.Error(), "planted failure of "+fail) {
			t.Errorf("%s fails: repair says %v", fail, err)
		}
		sameRule(t, f.rules()[BlockRuleName], tagged)
	}
}

// Closing sets the block rule, opening takes it off.
func TestBlockSwitchesTheRule(t *testing.T) {
	foreign := plainRule("OpenSSH-Server-In-TCP", "Allow", "22")
	w, f := newFakeFirewall(t, blockRule(), foreign)
	for _, on := range []bool{false, true} {
		if err := w.Block(on); err != nil {
			t.Fatal(err)
		}
		want := blockRule()
		if !on {
			want["Enabled"] = "False"
		}
		sameRule(t, f.rules()[BlockRuleName], want)
		sameRule(t, f.rules()["OpenSSH-Server-In-TCP"], foreign)
	}
}

// A Windows without the newer properties: the rule reads in the same shape,
// and Repair, in place or from nothing, uses no parameter it does not have.
func TestRepairOnAnOlderWindows(t *testing.T) {
	old := func(r fakeRule) fakeRule {
		for _, p := range newerProps {
			delete(r, p)
		}
		return r
	}
	drifted := old(blockRule())
	drifted["Profile"] = "Domain"
	for _, rules := range [][]fakeRule{{drifted}, nil} {
		w, f := newFakeFirewall(t, rules...)
		f.lacks = newerProps
		if err := w.repairRule(ruleWant); err != nil {
			t.Fatalf("%d rules before: %v", len(rules), err)
		}
		sameRule(t, f.rules()[BlockRuleName], old(blockRule()))
		if d := Compare(ruleWant, observedRule(t, w)); len(d) != 0 {
			t.Errorf("%d rules before: drift after the repair: %+v", len(rules), d)
		}
	}
}

// Repair takes off every condition that Set-NetFirewallRule can put on a
// rule. The list is the cmdlet's own, so a parameter that a later Windows
// adds turns this red until Repair names it or it is given a reason here.
func TestRepairNamesEveryCondition(t *testing.T) {
	no := map[string]string{
		"Description":        "a text for people",
		"IcmpType":           "for ICMP only: Protocol TCP takes it off (measured)",
		"OverrideBlockRules": "for a rule that allows, with authentication: Action Block without it takes it off (measured)",
		"PolicyAppId":        "never comes off (measured): Repair replaces a rule that carries it",
	}
	for _, p := range []string{"DisplayName", "DisplayGroup", "Group", "PolicyStore", "GPOSession", "InputObject", "CimSession", "ThrottleLimit", "AsJob", "PassThru"} {
		no[p] = "which rules, where or how: no property of the rule"
	}
	named := map[string]bool{}
	for _, c := range parsePS(t, map[string]string{"repairRule": ruleTexts(t)["repairRule"]})["repairRule"].Commands {
		for _, a := range c.Args {
			if c.Name == "Set-NetFirewallRule" && a.Param != "" {
				named[a.Param] = true
			}
		}
	}
	winenvtest.Elevated(t)
	// Reads the cmdlet, runs none.
	out, err := (&winSystem{powershell: testPowerShell(t)}).ps(time.Minute, `$ErrorActionPreference = 'Stop'
$common = [Management.Automation.Cmdlet]::CommonParameters + [Management.Automation.Cmdlet]::OptionalCommonParameters
(Get-Command Set-NetFirewallRule).Parameters.Keys | Where-Object { $common -notcontains $_ }`)
	if err != nil {
		t.Fatal(err)
	}
	has := strings.Fields(out)
	if !slices.Contains(has, "RemotePort") {
		t.Fatalf("this is not the cmdlet's parameter list: %q", out)
	}
	for _, p := range has {
		if !named[p] && no[p] == "" {
			t.Errorf("Set-NetFirewallRule takes -%s, and Repair does not name it", p)
		}
	}
}

// An IPv4 network reads back in the prefix it was written with, whichever it
// is, so a rule whose addresses were narrowed never reads as untouched.
func TestRemoteAddressesReadBack(t *testing.T) {
	for in, want := range map[string]string{
		"100.64.0.0/255.192.0.0":       "100.64.0.0/10",
		"100.64.0.0/255.255.0.0":       "100.64.0.0/16",
		"100.64.7.0/255.255.255.0":     "100.64.7.0/24",
		"100.64.7.8/255.255.255.255":   "100.64.7.8/32",
		"0.0.0.0/0.0.0.0":              "0.0.0.0/0",
		"100.64.0.0/255.0.255.0":       "100.64.0.0/255.0.255.0", // no prefix
		"100.64.0.0/10":                "100.64.0.0/10",
		"192.0.2.1":                    "192.0.2.1",
		"192.0.2.1-192.0.2.9":          "192.0.2.1-192.0.2.9",
		"fd7a:115c:a1e0::/48":          "fd7a:115c:a1e0::/48",
		"fd7a:115c:a1e0::1-fd7a::ffff": "fd7a:115c:a1e0::1-fd7a::ffff",
		"LocalSubnet":                  "LocalSubnet",
	} {
		r, err := parseRuleReading(`{"remote":"` + in + `"}`)
		if err != nil || !slices.Equal(r.Remote, []string{want}) {
			t.Errorf("%s reads as %v (%v), want %s", in, r.Remote, err, want)
		}
	}
	w, _ := newFakeFirewall(t, func() fakeRule {
		r := blockRule()
		r["RemoteAddress"] = []string{"100.64.0.0/255.255.0.0", "fd7a:115c:a1e0::/48"}
		return r
	}())
	if d := Compare(ruleWant, observedRule(t, w)); !driftsOn(d, "rule_remote") {
		t.Errorf("a rule for 100.64.0.0/16 only: drift %+v, want one on rule_remote", d)
	}
}

// Repair writes nothing but addresses into its text: anything else ends it
// before PowerShell runs.
func TestRepairRefusesWhatIsNoAddress(t *testing.T) {
	ran := 0
	w := &winSystem{shell: func(time.Duration, string) (string, error) { ran++; return "", nil }}
	for _, remote := range [][]string{
		nil, {""}, {"Any"}, {"LocalSubnet"}, {"100.64.0.0/10", "x"}, {"100.64.0.0/255.0.255.0"},
		{"192.0.2.1'); Disable-NetFirewallRule -Name 'Tailscale-In"},
	} {
		if err := w.repairRule(Fingerprint{BlockEnabled: true, RuleRemote: remote}); err == nil {
			t.Errorf("Repair takes the remote addresses %q", remote)
		}
	}
	if ran != 0 {
		t.Errorf("PowerShell ran %d times for refused addresses", ran)
	}
	if err := w.repairRule(ruleWant); err != nil || ran != 1 {
		t.Errorf("setup's own addresses: %v, PowerShell ran %d times", err, ran)
	}
}

// Repair repairs the rule among its other parts, and a part that fails stops
// none of the others. Only the rule's part runs here: the others write to
// this machine.
func TestRepairRunsEveryPart(t *testing.T) {
	drifted := blockRule()
	drifted["Profile"] = "Domain"
	w, f := newFakeFirewall(t, drifted)
	var names []string
	for _, s := range w.repairSteps() {
		names = append(names, s.name)
		if s.name == "firewall" {
			if err := s.run(ruleWant); err != nil {
				t.Fatal(err)
			}
		}
	}
	if want := []string{"sshd config", "firewall", "DefaultShell", "baseline"}; !slices.Equal(names, want) {
		t.Errorf("Repair's parts are %q, want %q", names, want)
	}
	sameRule(t, f.rules()[BlockRuleName], blockRule())

	var ran []string
	step := func(name string, err error) repairStep {
		return repairStep{name, func(want Fingerprint) error {
			if !want.BlockEnabled {
				t.Errorf("%s did not get the fingerprint", name)
			}
			ran = append(ran, name)
			return err
		}}
	}
	err := runRepairs([]repairStep{step("a", errors.New("one")), step("b", nil), step("c", errors.New("two"))}, ruleWant)
	if !slices.Equal(ran, []string{"a", "b", "c"}) || err == nil || err.Error() != "a: one\nc: two" {
		t.Errorf("ran %q, error %q", ran, err)
	}
}

// r3 finding 4 (Art 8): a repair that fails leaves the block rule that
// stood; there is no moment without one.
func TestRepairFailureKeepsTheRule(t *testing.T) {
	drifted := blockRule()
	// The read-back judges the shape alone, so it cannot see this one: the
	// failure itself has to end the repair.
	drifted["RemoteAddress"] = []string{"192.0.2.1"}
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

// claimRuleNames makes sure that no rule has one of the names and returns
// what removes them again. While one exists, or when the firewall cannot be
// read, it returns an error and nothing that could remove a rule: a test
// never removes a rule it did not make.
func claimRuleNames(w *winSystem, names ...string) (remove func() error, err error) {
	for _, n := range names {
		out, err := w.ps(2*time.Minute, fmt.Sprintf(`try { Get-NetFirewallRule -Name '%s' -ErrorAction Stop | Out-Null; 'taken' }
catch { if ($_.CategoryInfo.Category -ne 'ObjectNotFound') { throw }; 'free' }`, n))
		if err != nil {
			return nil, err
		}
		if out != "free" {
			return nil, fmt.Errorf("a rule named %s: %s", n, out)
		}
	}
	return func() error {
		var errs []error
		for _, n := range names {
			_, err := w.ps(2*time.Minute, fmt.Sprintf(`$ErrorActionPreference = 'Stop'
if (Get-NetFirewallRule -Name '%[1]s' -ErrorAction SilentlyContinue) { Remove-NetFirewallRule -Name '%[1]s' }`, n))
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}, nil
}

func TestClaimRuleNames(t *testing.T) {
	foreign := plainRule("OpenSSH-Server-In-TCP", "Allow", "22")
	w, f := newFakeFirewall(t, blockRule(), foreign)
	if remove, err := claimRuleNames(w, "free", BlockRuleName); err == nil || remove != nil {
		t.Errorf("a machine with the block rule was claimed (%v)", err)
	}
	w, f = newFakeFirewall(t, foreign)
	f.fail = "Get-NetFirewallRule"
	if remove, err := claimRuleNames(w, BlockRuleName); err == nil || remove != nil {
		t.Errorf("a firewall that cannot be read was claimed (%v)", err)
	}
	f.fail = ""
	remove, err := claimRuleNames(w, BlockRuleName, "never made")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.repairRule(ruleWant); err != nil {
		t.Fatal(err)
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if got := f.rules(); len(got) != 1 {
		t.Errorf("rules left: %v, want the foreign one alone", got)
	}
	sameRule(t, f.rules()["OpenSSH-Server-In-TCP"], foreign)
}

// The real cmdlets, on GitHub's runner: elevated, thrown away after the job.
// This is the only place where the texts meet a real firewall before the
// VM's run, and it holds BlockRuleShape against what Windows really reads
// back. Everywhere else it is skipped, a runner of our own included: a test
// never writes into a live firewall.
func TestBlockRuleOnTheRunnersFirewall(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Skip("only on GitHub's own runner, which is thrown away: it creates a firewall rule")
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
	remove, err := claimRuleNames(w, BlockRuleName, BlockRuleStandInName, foreign)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := remove(); err != nil {
			t.Errorf("clean-up: %v", err)
		}
	})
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
		start := time.Now()
		if err := w.Block(on); err != nil {
			t.Fatal(err)
		}
		t.Logf("Block(%t) took %.1f s of its %s", on, time.Since(start).Seconds(), psEffectTimeout)
		if observedRule(t, w).BlockEnabled != on {
			t.Errorf("Block(%t) left the rule at %t", on, !on)
		}
	}

	// Narrowed in one way after the other: Windows takes each, each shows,
	// and Repair takes them all off again in one call, back to the recorded
	// baseline.
	// Of the names Windows lists, it takes only those of an interface with an
	// IP address on a rule; index 1 is the loopback, which every Windows has.
	alias := run("(Get-NetIPInterface | Sort-Object InterfaceIndex | Select-Object -First 1).InterfaceAlias")
	has := strings.Fields(run("(Get-Command Set-NetFirewallRule).Parameters.Keys"))
	for i, group := range narrowings {
		group = slices.DeleteFunc(slices.Clone(group), func(n narrowing) bool {
			lacks := slices.Contains(newerProps, n.prop) && !slices.Contains(has, n.prop)
			if lacks {
				t.Logf("this Windows has no -%s", n.prop)
			}
			return lacks
		})
		var steps []string
		for _, n := range group {
			value := n.value
			if n.plain() == any(n.value) {
				value = "'" + strings.Replace(n.value, anAlias, alias, 1) + "'"
			}
			steps = append(steps, fmt.Sprintf("try { Set-NetFirewallRule -Name '%s' -%s %s -ErrorAction Stop; '%[2]s taken' } catch { '%[2]s refused: ' + ($_.Exception.Message -replace '\\s+', ' ') }\n",
				BlockRuleName, n.prop, value)+fmt.Sprintf(ruleScript, BlockRuleName, BlockRuleName))
		}
		lines := strings.Split(strings.ReplaceAll(run(strings.Join(steps, "\n")), "\r", ""), "\n")
		if len(lines) != 2*len(group) {
			t.Fatalf("%d lines, want two per narrowing:\n%s", len(lines), strings.Join(lines, "\n"))
		}
		last := baseline
		for i, n := range group {
			r, err := parseRuleReading(lines[2*i+1])
			if err != nil {
				t.Fatal(err)
			}
			now := Fingerprint{BlockEnabled: r.Enabled, RuleShape: r.Shape, RuleRemote: r.Remote, OtherPort22Rules: r.Others}
			if d := Compare(last, now); lines[2*i] != n.prop+" taken" || !driftsOn(d, n.field) {
				t.Errorf("%s: drift %+v, want one on %q", lines[2*i], d, n.field)
			}
			last = now
		}
		if i == 0 {
			// Once through Repair itself. Its other parts have no setup to
			// restore here, so they may fail; the rule's part may not.
			if err := w.Repair(baseline); err != nil && strings.Contains(err.Error(), "firewall: ") {
				t.Fatalf("Repair: %v", err)
			}
		} else if err := w.repairRule(baseline); err != nil {
			t.Fatalf("repair with the recorded baseline: %v", err)
		}
		if d := Compare(baseline, observedRule(t, w)); len(d) != 0 {
			t.Errorf("drift after the repair: %+v", d)
		}
	}
	// A stand-in that a repair left shows, and the next repair takes it away.
	run("New-NetFirewallRule -Name '" + BlockRuleStandInName + "' -DisplayName 'x' -Direction Inbound -Action Block -Protocol TCP -LocalPort 22 -Enabled False | Out-Null")
	if d := Compare(baseline, observedRule(t, w)); !driftsOn(d, "rule_shape") {
		t.Errorf("a stand-in left behind: drift %+v, want one on rule_shape", d)
	}
	if err := w.repairRule(baseline); err != nil {
		t.Errorf("repair with a stand-in left: %v", err)
	}
	if d := Compare(baseline, observedRule(t, w)); len(d) != 0 {
		t.Errorf("drift after that repair: %+v", d)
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
