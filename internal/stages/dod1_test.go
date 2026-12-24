package stages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

// envOf reads one variable from an environment list.
func envOf(env []string, name string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// argAfter is the value after a flag in a step's arguments.
func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// A step runs from her checked copy of the engine with Windows PowerShell 5.1 by its absolute path, the protocol's
// arguments and her environment with TEMP and TMP moved; a copy someone changed is put right before the next run;
// a script that is not one of the engine's steps never runs.
func TestEngineRunsFromItsCheckedCopy(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Local"))
	t.Setenv("SystemRoot", filepath.Join(root, "Windows"))
	temp := filepath.Join(root, "Local", "JulesSolutions", "installer", "temp")
	var calls [][]string
	var envs [][]string
	e := &Engine{Version: "1.2.3", Temp: temp, Exec: func(_ context.Context, exe string, args, env []string, line func(string)) (int, string, error) {
		calls = append(calls, append([]string{exe}, args...))
		envs = append(envs, env)
		line("##JS x")
		return 0, "", nil
	}}
	var got []string
	if _, _, err := e.Run(ctx(t), "00-Preflight.ps1", []string{"-Client", "c.psd1"}, func(l string) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(root, "Local", "JulesSolutions", "installer", "engine", "1.2.3")
	want := []string{filepath.Join(root, "Windows", "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(copyDir, "steps", "00-Preflight.ps1"),
		"-Report", "json", "-Scope", "User", "-Client", "c.psd1"}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("ran %q\nwant %q", calls, want)
	}
	if !slices.Equal(got, []string{"##JS x"}) {
		t.Errorf("lines %q", got)
	}
	if envOf(envs[0], "TEMP") != temp || envOf(envs[0], "TMP") != temp || envOf(envs[0], "LOCALAPPDATA") == "" {
		t.Errorf("TEMP %q, TMP %q; want %s, and her other variables kept", envOf(envs[0], "TEMP"), envOf(envs[0], "TMP"), temp)
	}
	// Windows PowerShell's module analysis cache goes into the same folder (#18 review, finding 3, REQ-GI-003).
	if got, want := envOf(envs[0], "PSModuleAnalysisCachePath"), filepath.Join(temp, "ModuleAnalysisCache"); got != want {
		t.Errorf("PSModuleAnalysisCachePath %q; want %s", got, want)
	}
	_, m, err := engine.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Verify(m, copyDir); err != nil {
		t.Fatalf("her copy: %v", err)
	}
	// Someone changes a library file of her copy: the next run puts it right first.
	lib := filepath.Join(copyDir, "lib", "Common.ps1")
	if err := os.WriteFile(lib, []byte("Write-Host 'changed'"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Run(ctx(t), "20-Install-Toolchain.ps1", []string{"-WhatIf"}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Verify(m, copyDir); err != nil {
		t.Errorf("a changed copy ran: %v", err)
	}
	// Only the engine's steps run.
	for _, bad := range []string{`..\lib\Common.ps1`, "nope.ps1", "../steps/00-Preflight.ps1", ""} {
		if _, _, err := e.Run(ctx(t), bad, nil, func(string) {}); err == nil {
			t.Errorf("script %q ran", bad)
		}
	}
	if len(calls) != 2 {
		t.Errorf("%d runs; want 2, none for a script that is not a step", len(calls))
	}
}

// stepHelperEnv makes this test binary act as a step (TestStepHelper).
const stepHelperEnv = "JULES_STAGES_STEP_HELPER"

// TestStepHelper is not a test: started by TestExecStep as a child process, it prints like a step and exits 1.
func TestStepHelper(t *testing.T) {
	if os.Getenv(stepHelperEnv) != "1" {
		t.Skip("a helper process for TestExecStep")
	}
	fmt.Println(`##JS {"v":1,"step":"00","kind":"check","id":"windows"}`)
	fmt.Println(strings.Repeat("x", maxLine+10)) // over the line bound: the rest must still drain
	// More than a pipe's buffer after it, so a step whose output is not drained blocks (#18 review, finding 8).
	for i := 0; i < 64; i++ {
		fmt.Println(strings.Repeat("y", 32<<10))
	}
	fmt.Println("after the long line")
	// A key that the cut at stderrKeep would divide: its end has no dck_ left to mask it by.
	tail := "\nFullyQualifiedErrorId : UnauthorizedAccess"
	fmt.Fprint(os.Stderr, "dck_"+strings.Repeat("0123456789abcdef", 4)+strings.Repeat("z", stderrKeep-len(tail)-32)+tail)
	os.Exit(1)
}

// execStep streams the step's stdout line by line, keeps its stderr and returns its exit code; a line over the
// bound does not leave the step blocked on a full pipe.
func TestExecStep(t *testing.T) {
	env := append(os.Environ(), stepHelperEnv+"=1")
	var lines []string
	done := make(chan struct{})
	var exit int
	var stderr string
	var err error
	go func() {
		defer close(done)
		exit, stderr, err = execStep(ctx(t), os.Args[0], []string{"-test.run=^TestStepHelper$"}, env, func(l string) { lines = append(lines, l) })
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the step never ended: blocked on its output")
	}
	if err != nil || exit != 1 {
		t.Fatalf("exit %d, err %v; want 1 and no error", exit, err)
	}
	if len(lines) == 0 || lines[0] != `##JS {"v":1,"step":"00","kind":"check","id":"windows"}` {
		t.Errorf("first line %q", lines)
	}
	if !strings.Contains(stderr, "UnauthorizedAccess") || strings.Contains(stderr, "0123456789abcdef") {
		t.Errorf("stderr %.80q...; want its end, and no part of the key", stderr)
	}
}

// snapshot is every file and folder under root: its path relative to root, with slashes (a folder's ends in "/"),
// and the sha256 of a file's bytes.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel, _ := filepath.Rel(root, p); rel != "." {
				out[filepath.ToSlash(rel)+"/"] = "folder"
			}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		s := sha256.Sum256(b)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(s[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// changed lists the files added or changed from a to b, sorted.
func changed(a, b map[string]string) []string {
	var out []string
	for p, h := range b {
		if a[p] != h {
			out = append(out, p)
		}
	}
	for p := range a {
		if _, ok := b[p]; !ok {
			out = append(out, p+" (removed)")
		}
	}
	sort.Strings(out)
	return out
}

// ours is the program's folder of her side.
const ours = "AppData/Local/JulesSolutions/"

// allowedBeforeConsent is what REQ-GI-003 lets the program write before her consent, all inside
// %LOCALAPPDATA%\JulesSolutions: the engine copy, step 00's record, her client file the steps read, and the
// folders that hold them, with the steps' own temp folder.
func allowedBeforeConsent(p string) bool {
	switch p {
	case ours, ours + "installer/", ours + "installer/profile/", ours + "installer/temp/":
		return true
	}
	switch {
	case strings.HasPrefix(p, ours+"installer/engine/"):
		return true
	case p == ours+"installer/profile/beispiel.psd1":
		return true
	case strings.HasPrefix(p, ours+"preflight-") && strings.HasSuffix(p, ".json") && !strings.Contains(strings.TrimPrefix(p, ours), "/"):
		return true
	}
	return false
}

// DoD 1 of t24 (REQ-GI-003): pages 1 to 4 run in the real controller and driver, with the real engine copy and the
// steps faked at the process boundary, in a temp root that stands for her PC, the program's own TEMP and TMP
// included. Before her consent the program writes, files and folders alike, only inside
// %LOCALAPPDATA%\JulesSolutions: the engine copy, step 00's record, her client file. Her consent adds the state
// record, and nothing else. Her key is in no file.
//
// The registry is argued, not diffed: the only step that ran without -WhatIf is step 00, read-only by contract, and
// the program's own code writes one registry key in all, the support gate's, elevated, after her consent:
//
//	git grep -n -E 'registry\.(CreateKey|Set[A-Za-z]*Value|DeleteKey|DeleteValue)|RegSetValue|RegCreateKey' -- '*.go'
//	internal/gate/tamper_windows.go:363: registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\OpenSSH`, ...)
//
// The real diff, files and registry, on a real Windows is the VM run's (t50).
func TestNothingWrittenBeforeHerConsent(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"AppData/Local", "AppData/Roaming", "Users/anna/Documents", "ProgramData", "Program Files", "Windows"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	local := filepath.Join(root, "AppData", "Local")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", filepath.Join(root, "AppData", "Roaming"))
	t.Setenv("USERPROFILE", filepath.Join(root, "Users", "anna"))
	t.Setenv("ProgramData", filepath.Join(root, "ProgramData"))
	t.Setenv("ProgramFiles", filepath.Join(root, "Program Files"))
	t.Setenv("SystemRoot", filepath.Join(root, "Windows"))
	t.Setenv("JULES_SETUP_STATE", "")
	// The program's own temporary files (os.TempDir) land in the root too, so a stray one is seen.
	temp := filepath.Join(local, "Temp")
	if err := os.MkdirAll(temp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Clean(os.TempDir()), filepath.Clean(temp)) {
		t.Fatalf("os.TempDir() is %s, not the root's %s", os.TempDir(), temp)
	}

	// The diff's positive controls (REQ-GI-003): a file, and an empty folder, outside our folder must show.
	start := snapshot(t, root)
	for p := range start {
		if !strings.HasSuffix(p, "/") {
			t.Fatalf("the root holds a file at launch: %v", start)
		}
	}
	planted := filepath.Join(root, "Users", "anna", "Documents", "planted.txt")
	if err := os.WriteFile(planted, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := changed(start, snapshot(t, root)); !slices.Equal(got, []string{"Users/anna/Documents/planted.txt"}) || allowedBeforeConsent(got[0]) {
		t.Fatalf("control: the diff shows %v for a planted file outside our folder", got)
	}
	if err := os.Remove(planted); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "AppData", "Roaming", "planted")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := changed(start, snapshot(t, root)); !slices.Equal(got, []string{"AppData/Roaming/planted/"}) || allowedBeforeConsent(got[0]) {
		t.Fatalf("control: the diff shows %v for a planted empty folder outside our folder", got)
	}
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}

	// The steps, faked where the program starts powershell.exe.
	var mu sync.Mutex
	type stepRun struct {
		script string
		whatIf bool
		temp   string
	}
	var runs []stepRun
	exec := func(_ context.Context, _ string, args, env []string, line func(string)) (int, string, error) {
		script := filepath.Base(argAfter(args, "-File"))
		r := stepRun{script: script, whatIf: slices.Contains(args, "-WhatIf"), temp: envOf(env, "TEMP")}
		mu.Lock()
		runs = append(runs, r)
		mu.Unlock()
		switch script {
		case "00-Preflight.ps1": // step 00 writes its record, as 00-Preflight.ps1:273 does
			rec := filepath.Join(envOf(env, "LOCALAPPDATA"), "JulesSolutions", "preflight-20261213-091500.json")
			if err := os.WriteFile(rec, []byte(`{"client":"beispiel"}`), 0o644); err != nil {
				return 1, "", err
			}
			for _, l := range checkLines("") {
				line(l)
			}
			line(js("00", "change", "bestandesaufnahme", "engine.00.record", map[string]string{"path": rec}))
		default:
			for _, l := range planLines()[script] {
				line(l)
			}
		}
		return 0, "", nil
	}
	b := testBundle(t)
	a := &fakeAuth{}
	si := &SignIn{Auth: a, Profiles: bundleProfiles{b}, Poll: time.Millisecond}
	before := &Engine{Version: "dev", Temp: filepath.Join(local, "JulesSolutions", "installer", "temp"), Exec: exec}
	d := &Driver{SignIn: si,
		Check:   &CheckStage{Steps: before, Bundle: si.Bundle},
		Consent: &ConsentStage{Steps: before, Bundle: si.Bundle, Catalog: "cafe01", Installer: "dev+none"},
		Next:    Unbuilt{}}
	c := toPage4(t, d)

	atConsent := snapshot(t, root)
	written := changed(start, atConsent)
	var outside []string
	for _, p := range written {
		if !allowedBeforeConsent(p) {
			outside = append(outside, p)
		}
	}
	if len(outside) > 0 {
		t.Errorf("written before her consent, outside what REQ-GI-003 allows: %v", outside)
	}
	// Count is not content: the three things that must be there.
	hasEngine := false
	for _, p := range written {
		hasEngine = hasEngine || strings.HasPrefix(p, ours+"installer/engine/")
	}
	if !hasEngine || !slices.Contains(written, ours+"installer/profile/beispiel.psd1") || !slices.Contains(written, ours+"preflight-20261213-091500.json") {
		t.Errorf("written before her consent: %v; want the engine copy, her client file and step 00's record", written)
	}
	mu.Lock()
	for _, r := range runs {
		if r.script != "00-Preflight.ps1" && !r.whatIf {
			t.Errorf("step %s ran without -WhatIf before her consent", r.script)
		}
		if !strings.HasPrefix(r.temp, filepath.Join(local, "JulesSolutions")) {
			t.Errorf("step %s ran with TEMP %s, outside our folder", r.script, r.temp)
		}
	}
	nRuns := len(runs)
	mu.Unlock()
	if nRuns != 3 {
		t.Errorf("%d step runs before her consent; want 00, then 10 and 20 with -WhatIf", nRuns)
	}

	// Her consent: the state record, nothing else.
	if err := c.Act(gui.ActEinverstanden, ""); err != nil {
		t.Fatal(err)
	}
	if !c.Consented() {
		t.Fatal("her consent is not recorded")
	}
	after := snapshot(t, root)
	if got := changed(atConsent, after); !slices.Equal(got, []string{ours + "setup-state.json"}) {
		t.Errorf("her consent wrote %v; want the state record only", got)
	}
	state, err := os.ReadFile(filepath.Join(local, "JulesSolutions", "setup-state.json"))
	if err != nil || !bytes.Contains(state, []byte(`"support": "auf-anfrage"`)) {
		t.Errorf("state record %s, %v", state, err)
	}
	// Her key is in no file (REQ-GI-006), with a control that the scan reads the files.
	for p := range after {
		if strings.HasSuffix(p, "/") {
			continue // a folder: its files are in the list too
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("dck_stage_test_key")) {
			t.Errorf("her key is in %s", p)
		}
	}
	if !bytes.Contains(state, []byte("cafe01")) {
		t.Error("control: the scan's file reads do not see the record's content")
	}
}
