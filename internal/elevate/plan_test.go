package elevate

import (
	"errors"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// Neutral data only: this repository is public (guided-installer hub, section 3).
const (
	annaSID  = "S-1-5-21-1111111111-2222222222-3333333333-1001"
	otherSID = "S-1-5-21-1111111111-2222222222-3333333333-1002"
)

func testContext() Context {
	return Context{UserSID: annaSID, ProfileDir: `C:\Users\anna`, Profiles: []string{`C:\Users\anna`, `C:\Users\admin`}, UsersRoot: `C:\Users`}
}

var testTasks = []MachineTask{VaultAlias{FS: newFakeFS()}}

// permitPlan is built from the allow-list's own tables: every script step with every argument it takes, each value
// the one the rule expects, plus the vault alias.
func permitPlan(c Context) Plan {
	var p Plan
	steps := make([]string, 0, len(scriptSteps))
	for id := range scriptSteps {
		steps = append(steps, id)
	}
	sort.Strings(steps)
	for _, id := range steps {
		args := map[string]string{}
		for name := range scriptSteps[id].Args {
			switch name {
			case "TargetUserSid":
				args[name] = c.UserSID
			case "TargetProfile":
				args[name] = c.ProfileDir
			case "Only":
				args[name] = strings.Join(MachinePackages, ",")
			case UninstallArg:
				args[name] = "true"
			}
		}
		p = append(p, Entry{Step: id, Args: args})
	}
	return append(p, Entry{Step: VaultAliasStep, Args: map[string]string{"link": `C:\Users\altname\Vault`, "target": `C:\Users\anna\Vault`}})
}

func TestValidatePermitsThePlanBuiltFromTheAllowList(t *testing.T) {
	c := testContext()
	p := permitPlan(c)
	if err := Validate(p, c, testTasks); err != nil {
		t.Fatalf("a plan built from the allow-list's constants is refused: %v", err)
	}
	if len(p) != len(scriptSteps)+1 {
		t.Fatalf("control: the permit plan has %d entries", len(p))
	}
}

func TestValidateRefusesForgedEntries(t *testing.T) {
	c := testContext()
	alias := func(link, target string) Entry {
		return Entry{Step: VaultAliasStep, Args: map[string]string{"link": link, "target": target}}
	}
	cases := []struct {
		name  string
		entry Entry
		arg   string
	}{
		{"a profile step in machine scope", Entry{Step: "30", Args: map[string]string{}}, ""},
		{"a command for a step", Entry{Step: "cmd.exe", Args: map[string]string{"/c": "calc"}}, ""},
		{"an empty step id", Entry{Step: "", Args: nil}, ""},
		{"an argument step 20 does not take", Entry{Step: "20", Args: map[string]string{"Only": "node", "Command": "calc"}}, "Command"},
		{"a per-user package", Entry{Step: "20", Args: map[string]string{"Only": "git"}}, "Only"},
		{"a package twice", Entry{Step: "20", Args: map[string]string{"Only": "node,node"}}, "Only"},
		{"a list with a separator of its own", Entry{Step: "20", Args: map[string]string{"Only": "node;calc"}}, "Only"},
		{"an empty list", Entry{Step: "20", Args: map[string]string{"Only": ""}}, "Only"},
		{"step 20 without Only", Entry{Step: "20", Args: map[string]string{}}, "Only"},
		{"another user's SID", Entry{Step: "10", Args: map[string]string{"TargetUserSid": otherSID}}, "TargetUserSid"},
		{"a well-known SID", Entry{Step: "10", Args: map[string]string{"TargetUserSid": "S-1-1-0"}}, "TargetUserSid"},
		{"another profile folder", Entry{Step: "10", Args: map[string]string{"TargetProfile": `C:\Users\admin`}}, "TargetProfile"},
		{"a profile folder reached with ..", Entry{Step: "10", Args: map[string]string{"TargetProfile": `C:\Users\anna\..\admin`}}, "TargetProfile"},
		{"the undo switch with a value", Entry{Step: "10", Args: map[string]string{UninstallArg: "calc"}}, UninstallArg},
		{"the undo switch as false", Entry{Step: "20", Args: map[string]string{"Only": "node", UninstallArg: "false"}}, UninstallArg},
		{"another switch of step 10", Entry{Step: "10", Args: map[string]string{"RemoveSigning": "true"}}, "RemoveSigning"},
		{"vault alias: link in another user's profile", alias(`C:\Users\admin\Vault`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: link in her own profile", alias(`C:\Users\anna\Old`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: link outside the profiles folder", alias(`C:\Windows\Vault`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: link in Public", alias(`C:\Users\Public\Vault`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: link is the profiles folder", alias(`C:\Users`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: link on a share", alias(`\\server\share\Vault`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: link with ..", alias(`C:\Users\altname\..\admin\Vault`, `C:\Users\anna\Vault`), "link"},
		{"vault alias: target outside her profile", alias(`C:\Users\altname\Vault`, `C:\Windows\System32`), "target"},
		{"vault alias: target in another profile", alias(`C:\Users\altname\Vault`, `C:\Users\admin\Vault`), "target"},
		{"vault alias: target is her profile", alias(`C:\Users\altname\Vault`, `C:\Users\anna`), "target"},
		{"vault alias: an argument it does not take", Entry{Step: VaultAliasStep, Args: map[string]string{"link": `C:\Users\altname\Vault`, "target": `C:\Users\anna\Vault`, "force": "1"}}, "force"},
		{"vault alias: no target", Entry{Step: VaultAliasStep, Args: map[string]string{"link": `C:\Users\altname\Vault`}}, "target"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// the forged entry after a valid one: the whole plan is refused, naming the forged entry
			p := Plan{{Step: "00", Args: map[string]string{}}, tc.entry}
			err := Validate(p, c, testTasks)
			var r *Refusal
			if !errors.As(err, &r) {
				t.Fatalf("not refused: %v", err)
			}
			if r.Index != 1 || r.Arg != tc.arg {
				t.Fatalf("refused as entry %d argument %q (%v), want entry 1 argument %q", r.Index, r.Arg, r, tc.arg)
			}
		})
	}
}

// Step 00 takes no undo switch: only steps 10 and 20 revert in machine scope.
func TestValidateRefusesTheUndoSwitchOnStep00(t *testing.T) {
	err := Validate(Plan{{Step: "00", Args: map[string]string{UninstallArg: "true"}}}, testContext(), testTasks)
	var r *Refusal
	if !errors.As(err, &r) || r.Index != 0 || r.Arg != UninstallArg {
		t.Fatalf("step 00 with -%s: %v, want a refusal of the argument", UninstallArg, err)
	}
	if err := Validate(Plan{{Step: "10", Args: map[string]string{UninstallArg: "true"}}}, testContext(), testTasks); err != nil {
		t.Fatalf("control: step 10 with -%s is refused: %v", UninstallArg, err)
	}
}

func TestValidateRefusesThePlanAsAWhole(t *testing.T) {
	c := testContext()
	if err := Validate(Plan{}, c, testTasks); err == nil {
		t.Fatal("an empty plan is accepted")
	}
	twice := Plan{{Step: "10"}, {Step: "10"}}
	if err := Validate(twice, c, testTasks); err == nil {
		t.Fatal("a step twice is accepted")
	}
	bad := c
	bad.UserSID = "S-1-5-18" // SYSTEM is not her
	if err := Validate(Plan{{Step: "10"}}, bad, testTasks); err == nil {
		t.Fatal("a console user that is no account SID is accepted")
	}
	if err := Validate(Plan{{Step: VaultAliasStep, Args: map[string]string{"link": `C:\Users\altname\Vault`, "target": `C:\Users\anna\Vault`}}}, c, nil); err == nil {
		t.Fatal("a Go task that is not registered is accepted")
	}
}

func TestParsePlan(t *testing.T) {
	good := `[{"step":"20","args":{"Only":"node"}},{"step":"10","args":{}}]`
	p, err := ParsePlan([]byte(good))
	if err != nil || len(p) != 2 || p[0].Args["Only"] != "node" {
		t.Fatalf("a good plan: %v %v", p, err)
	}
	for name, s := range map[string]string{
		"an unknown field":      `[{"step":"20","args":{},"run":"calc"}]`,
		"a number for a value":  `[{"step":"20","args":{"Only":1}}]`,
		"a list for a value":    `[{"step":"20","args":{"Only":["node"]}}]`,
		"an object, not a list": `{"step":"20"}`,
		"more after the list":   `[] []`,
		"not JSON":              `step 20`,
	} {
		if _, err := ParsePlan([]byte(s)); err == nil {
			t.Errorf("%s is accepted: %s", name, s)
		}
	}
	if _, err := ParsePlan([]byte("[" + strings.Repeat(" ", MaxPlanBytes) + "]")); err == nil {
		t.Error("a plan over the size limit is accepted")
	}
}

func TestRunID(t *testing.T) {
	a, b := RunID([]byte(`[{"step":"10"}]`)), RunID([]byte(`[{"step":"20"}]`))
	if !runIDPattern.MatchString(a) || a == b || a != RunID([]byte(`[{"step":"10"}]`)) {
		t.Fatalf("run ids %q %q", a, b)
	}
}

// The Go allow-list and the engine agree on which packages are machine-wide: read from the embedded Common.ps1.
func TestMachinePackagesMatchTheEngine(t *testing.T) {
	fsys, _, err := engine.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	b, err := fs.ReadFile(fsys, "lib/Common.ps1")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*@\{ Name = '([^']+)'[^\r\n]*Scope = 'Machine'`)
	var got []string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		got = append(got, m[1])
	}
	sort.Strings(got)
	want := append([]string(nil), MachinePackages...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Common.ps1 marks %v machine-wide, the allow-list has %v", got, want)
	}
	if len(got) == 0 {
		t.Fatal("control: no machine-wide package found in Common.ps1")
	}
}

// Each script step of the allow-list exists in the engine.
func TestScriptStepsExistInTheEngine(t *testing.T) {
	fsys, _, err := engine.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	for id, s := range scriptSteps {
		if _, err := fs.Stat(fsys, "steps/"+s.Script); err != nil {
			t.Errorf("step %s: %s is not in the engine: %v", id, s.Script, err)
		}
	}
}

// Review of #10, finding 6: no script step of the elevated phase takes -OutFile, so an elevated step never writes to a
// path the plan names (her folders among them).
func TestValidateRefusesOutFileOnEveryScriptStep(t *testing.T) {
	c := testContext()
	for step := range scriptSteps {
		args := map[string]string{"OutFile": `C:\Users\anna\AppData\Local\x.json`}
		if step == "20" {
			args["Only"] = "node"
		}
		err := Validate(Plan{{Step: step, Args: args}}, c, testTasks)
		var r *Refusal
		if !errors.As(err, &r) || r.Index != 0 || r.Arg != "OutFile" {
			t.Errorf("step %s with -OutFile: %v, want a refusal of OutFile", step, err)
		}
	}
	if len(scriptSteps) < 3 {
		t.Fatalf("control: %d script steps on the allow-list, want 00, 10 and 20", len(scriptSteps))
	}
}
