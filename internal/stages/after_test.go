package stages

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
	"github.com/Jules-Solutions/jules-installer/internal/setupstate"
)

// afterProfile is a profile.json with the four profile steps, in an order other than their numbers.
func afterProfile(twoMachines bool) string {
	tm := "false"
	if twoMachines {
		tm = "true"
	}
	return `{"v":1,"client":"beispiel","name":"Anna","address":"du",` +
		`"vault":{"mode":"clone","repo":"Beispiel/Beispiel.Life","dir":"%BEISPIEL_VAULT%","two_machines":` + tm + `},` +
		`"steps":[{"id":"70","script":"setup/steps/70-Install-Launcher.ps1"},` +
		`{"id":"30","script":"setup/steps/30-New-Vault.ps1","args":{"Mode":"clone"}},` +
		`{"id":"60","script":"setup/steps/60-Install-Terminal.ps1"},` +
		`{"id":"40","script":"setup/steps/40-Set-ClaudeConfig.ps1"}],` +
		`"texts":"i18n/profile.de.toml","support":{"offer":true,"modes":["auf-anfrage"]},` +
		`"settings":{"LauncherName":"js","ShortcutName":"Beispiel","PlatformKeyEnv":"JULES_API_KEY"}}`
}

// zipOf is a zip of files, by name.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[n])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// afterBundle is her bundle as page 2 holds it, with a true sha256.
func afterBundle(t *testing.T, pj string, extra map[string]string) *downloads.Bundle {
	t.Helper()
	files := map[string]string{"profile.json": pj, "clients/beispiel.psd1": psd1,
		"setup/profile/Protocol.ps1": "# protocol", "i18n/profile.de.toml": "",
		"setup/steps/30-New-Vault.ps1": "# 30", "setup/steps/40-Set-ClaudeConfig.ps1": "# 40",
		"setup/steps/60-Install-Terminal.ps1": "# 60", "setup/steps/70-Install-Launcher.ps1": "# 70"}
	for k, v := range extra {
		files[k] = v
	}
	data := zipOf(t, files)
	p, err := profile.Parse([]byte(pj))
	if err != nil {
		t.Fatal(err)
	}
	return &downloads.Bundle{Zip: data, Sha256: hashBytes(data), Profile: p, Version: "1"}
}

// fakeRunner answers each step by its id and mode with scripted lines and an exit code, and records the runs.
type fakeRunner struct {
	mu    sync.Mutex
	out   map[string][]string // by mode(step)
	exit  map[string]int
	fail  map[string]error // a step that does not start
	runs  []Step
	block map[string]chan struct{} // a step that waits until the channel closes or the run ends
}

// mode is a step's id with -Uninstall as "u" and -WhatIf as "w": "30", "30w", "30u", "30uw".
func mode(s Step) string {
	m := s.ID
	if slices.Contains(s.Args, "-Uninstall") {
		m += "u"
	}
	if slices.Contains(s.Args, "-WhatIf") {
		m += "w"
	}
	return m
}

func (f *fakeRunner) RunStep(ctx context.Context, s Step, line func(string)) (int, string, error) {
	f.mu.Lock()
	f.runs = append(f.runs, s)
	out, exit, wait, fail := f.out[mode(s)], f.exit[mode(s)], f.block[mode(s)], f.fail[mode(s)]
	f.mu.Unlock()
	if fail != nil {
		return 0, "", fail
	}
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return 0, "", ctx.Err()
		}
	}
	for _, l := range out {
		line(l)
	}
	return exit, "", nil
}

func (f *fakeRunner) Lib() (string, error) { return `C:\engine\lib`, nil }

func (f *fakeRunner) modes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var m []string
	for _, s := range f.runs {
		m = append(m, mode(s))
	}
	return m
}

func (f *fakeRunner) run(m string) (Step, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.runs {
		if mode(s) == m {
			return s, true
		}
	}
	return Step{}, false
}

// newSetup is the shared part of the stages: her bundle in memory, the state record and the profile folder in a
// temp folder, her key's item found as op://v/i/f.
func newSetup(t *testing.T, b *downloads.Bundle) (*Setup, string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "setup-state.json")
	s := &Setup{
		Profiles: func() (string, error) { return filepath.Join(dir, "profile"), nil },
		Memory:   func() *downloads.Bundle { return b },
		FindKey:  func(context.Context) (keystore.Ref, error) { return "op://v/i/f", nil },
		State:    func() (string, error) { return state, nil },
	}
	return s, state
}

func stagesOf(t *testing.T, state string) map[string]string {
	t.Helper()
	r, err := setupstate.Read(state)
	if err != nil {
		t.Fatal(err)
	}
	return r.Stages
}

// Her bundle goes to disk once she signed in and comes back from disk in a resumed run: each file is checked again
// and a changed one written back; a member outside the bundle refuses the whole bundle.
func TestBundleOnDisk(t *testing.T) {
	base := filepath.Join(t.TempDir(), "profile")
	b := afterBundle(t, afterProfile(false), nil)
	d, err := Unpack(base, b)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(d.Root, "setup", "steps", "30-New-Vault.ps1")); err != nil || string(got) != "# 30" {
		t.Fatalf("step 30 unpacked as %q, %v", got, err)
	}
	if _, err := os.Stat(d.Client); err != nil {
		t.Errorf("her client file: %v", err)
	}
	// A resumed run: nothing in memory. A changed script is written back from the zip.
	if err := os.WriteFile(filepath.Join(d.Root, "setup", "steps", "30-New-Vault.ps1"), []byte("# changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Step 50 wrote her key's reference into the client file: it stays.
	if err := os.WriteFile(d.Client, []byte("PlatformKeyRef = 'op://v/i/f'"), 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := LoadOnDisk(base)
	if err != nil {
		t.Fatal(err)
	}
	if again.Root != d.Root || again.Profile.Client != "beispiel" || again.Sha256 != b.Sha256 {
		t.Errorf("loaded %+v, want the bundle of %s", again, d.Root)
	}
	if got, _ := os.ReadFile(filepath.Join(d.Root, "setup", "steps", "30-New-Vault.ps1")); string(got) != "# 30" {
		t.Errorf("a changed step stays %q", got)
	}
	if got, _ := os.ReadFile(d.Client); !strings.Contains(string(got), "op://v/i/f") {
		t.Errorf("her client file was rewritten: %q", got)
	}
	// No bundle of an earlier run.
	if _, err := LoadOnDisk(t.TempDir()); !errors.Is(err, ErrNoBundleOnDisk) {
		t.Errorf("empty folder: %v, want ErrNoBundleOnDisk", err)
	}
	// A member outside the bundle, or one Windows would write elsewhere than it reads: the download refuses such a
	// name, and so does the bundle on disk, which a resumed run reads without a download (#12 review, finding 15).
	for _, name := range []string{"../evil.ps1", "setup/steps/x.ps1:hidden", "setup/steps/CON.ps1", "setup/steps/x.ps1.", "C:/x.ps1"} {
		evil := afterBundle(t, afterProfile(false), map[string]string{name: "# outside"})
		if _, err := Unpack(filepath.Join(t.TempDir(), "profile"), evil); err == nil {
			t.Errorf("a bundle with %s unpacked", name)
		}
		disk := t.TempDir()
		for file, data := range map[string][]byte{
			"bundle-" + evil.Sha256[:12] + ".zip": evil.Zip,
			bundleCurrent:                         []byte(`{"sha256":"` + evil.Sha256 + `","client":"beispiel.psd1"}`),
		} {
			if err := os.WriteFile(filepath.Join(disk, file), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := LoadOnDisk(disk); err == nil || !strings.Contains(err.Error(), "profile bundle") {
			t.Errorf("a bundle on disk with %s: %v, want the name refused", name, err)
		}
	}
	// A bundle whose bytes are not its sha256.
	bad := afterBundle(t, afterProfile(false), nil)
	bad.Sha256 = strings.Repeat("0", 64)
	if _, err := Unpack(filepath.Join(t.TempDir(), "profile"), bad); err == nil {
		t.Error("a bundle that does not match its sha256 unpacked")
	}
}

// Page 7 runs the profile's steps and step 50 in their number order, each with the protocol's arguments; page 4's
// pass runs the same list with -WhatIf, step 50 without -KeyItem. A profile argument that would set one of the
// protocol's own parameters, or a script outside the bundle, refuses the list.
func TestProfilStepsOrder(t *testing.T) {
	d, err := Unpack(filepath.Join(t.TempDir(), "profile"), afterBundle(t, afterProfile(false), nil))
	if err != nil {
		t.Fatal(err)
	}
	steps, err := profilSteps(d, `C:\engine\lib`, d.ProfileJSON(), false)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range steps {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, []string{"30", "40", "50", "60", "70"}) {
		t.Fatalf("order %v, want 30 40 50 60 70", ids)
	}
	s30 := steps[0]
	if s30.File != filepath.Join(d.Root, "setup", "steps", "30-New-Vault.ps1") || argAfter(s30.Args, "-EngineLib") != `C:\engine\lib` ||
		argAfter(s30.Args, "-ProfileJson") != d.ProfileJSON() || argAfter(s30.Args, "-Client") != d.Client || argAfter(s30.Args, "-Mode") != "clone" {
		t.Errorf("step 30: %+v", s30)
	}
	s50 := steps[2]
	if s50.Script != step50 || argAfter(s50.Args, "-KeyItem") != keystore.ItemTitle || !slices.Contains(s50.Args, "-TestKey") {
		t.Errorf("step 50: %+v", s50)
	}
	plan, err := profilSteps(d, `C:\engine\lib`, d.ProfileJSON(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range plan {
		if !slices.Contains(s.Args, "-WhatIf") || slices.Contains(s.Args, "-KeyItem") || slices.Contains(s.Args, "-TestKey") {
			t.Errorf("-WhatIf pass: step %s %v", s.ID, s.Args)
		}
	}
	for _, bad := range []string{
		strings.Replace(afterProfile(false), `"args":{"Mode":"clone"}`, `"args":{"Force":"true"}`, 1),
		strings.Replace(afterProfile(false), `setup/steps/60-Install-Terminal.ps1`, `../60.ps1`, 1),
		strings.Replace(afterProfile(false), `setup/steps/60-Install-Terminal.ps1`, `setup/steps/61-Missing.ps1`, 1),
	} {
		db, err := Unpack(filepath.Join(t.TempDir(), "profile"), afterBundle(t, bad, nil))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := profilSteps(db, `C:\engine\lib`, db.ProfileJSON(), false); err == nil {
			t.Errorf("profile refused nothing: %s", bad)
		}
	}
}

// PowerShell takes -Forc for -Force: every beginning of a reserved parameter's name is refused with it, in any case,
// and the names the real steps take are not.
func TestReservedArguments(t *testing.T) {
	for _, r := range reservedArgs {
		for n := 1; n <= len(r); n++ {
			if !reserved(r[:n]) || !reserved(strings.ToUpper(r[:n])) {
				t.Errorf("-%s passes, and PowerShell may take it for -%s", r[:n], r)
			}
		}
	}
	// The parameters of jules-setup's steps 30, 40, 60 and 70 that a profile may set (main, 20 December 2026).
	for _, name := range []string{"Mode", "Adopt", "CreateRemote", "GitEmail", "GitName", "VaultParent", "NoCommit", "FontFace",
		"ProfilePath", "SkipTools", "WtSettingsPath", "BinDir", "NoPath", "NoTask", "ShortcutDir", "StateDir"} {
		if reserved(name) {
			t.Errorf("-%s is refused", name)
		}
	}
}

// A stage after her consent is marked partial before its first step and with its own mark after its last; a stage
// that fails, or is killed mid-step, keeps partial, and a restart resumes there (the task's definition of done).
func TestStagesAreMarkedAndResumeWhereKilled(t *testing.T) {
	order := []gui.PageID{gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil, gui.PageClaude, gui.PageFernwartung, gui.PageFertig}
	for kill := range order {
		setup, state := newSetup(t, nil)
		if _, err := setupstate.Update(state, func(r *setupstate.Record) error {
			r.Consent = setupstate.NewConsent(time.Now(), "cafe01", setupstate.SupportOnRequest, true)
			r.Stages[string(gui.PageAnmelden)], r.Stages[string(gui.PageEinverstanden)] = StageDone, StageDone
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		d := &Driver{Setup: setup}
		for i, page := range order {
			st := &stubStage{mark: StageDone}
			if i == kill {
				st.block = true
			}
			d.setStage(page, st)
		}
		// Pages 5 and 9 as this program has them: the machine part and the support setup are not built yet, so neither
		// ever says done. A stub that did would hide where a restart goes.
		if kill > 0 {
			setup.Memory = func() *downloads.Bundle { return afterBundle(t, afterProfile(false), nil) }
			d.Programmes = &ProgrammeStage{Steps: &fakeRunner{}, Setup: setup, ProgramInstalled: func() bool { return false }}
		}
		if order[kill] != gui.PageFernwartung {
			d.Support = SupportNotBuilt{}
		}
		for i, page := range order[:kill+1] {
			c, cancel := context.WithCancel(context.Background())
			st := d.stage(page)
			done := make(chan error, 1)
			go func() { done <- d.enterStage(c, page, st, newLineUpdater()) }()
			if i == kill {
				<-st.(*stubStage).entered
				want := StagePartial
				if page == gui.PageFertig {
					want = "" // it runs no step, and its mark says that it was reached
				}
				if got := stagesOf(t, state)[string(page)]; got != want {
					t.Errorf("kill at %s: mark %q while it runs, want %q", page, got, want)
				}
				cancel() // the program is killed mid-step
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Errorf("kill at %s: %v", page, err)
				}
				break
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			cancel()
		}
		rec, err := setupstate.Read(state)
		if err != nil {
			t.Fatal(err)
		}
		want := Where{Page: order[kill]}
		if order[kill] == gui.PageFertig {
			want = Where{Page: gui.PageProgramme} // two parts wait, and page 10 was not reached
		}
		at, err := Resume(rec, "", "cafe01")
		if err != nil || at != want {
			t.Errorf("killed at %s: goes on with %+v (%v); stages %v", order[kill], at, err, rec.Stages)
		}
	}
}

// stubStage blocks when told to, until its run ends, and answers with its mark.
type stubStage struct {
	mark    string
	block   bool
	entered chan struct{}
}

func (s *stubStage) Enter(ctx context.Context, _ PageUpdater) (string, error) {
	if s.block {
		close(s.entered)
		<-ctx.Done()
		return "", ctx.Err()
	}
	return s.mark, nil
}

func (s *stubStage) Act(context.Context, string, string, PageUpdater) (bool, error) {
	return false, nil
}

func (d *Driver) setStage(page gui.PageID, s *stubStage) {
	s.entered = make(chan struct{})
	switch page {
	case gui.PageProgramme:
		d.Programmes = s
	case gui.PageJulesLocal:
		d.JulesLocal = s
	case gui.PageProfil:
		d.Profil = s
	case gui.PageClaude:
		d.Claude = s
	case gui.PageFernwartung:
		d.Support = s
	case gui.PageFertig:
		d.Fertig = s
	}
}

// An earlier run goes on at the first page after her consent that is not finished, then at the first that waits for
// another part; page 9 only when she chose support; nothing left: page 10. On page 5 it goes on at the sign-in until her
// key is in her 1Password. Page 10, once reached, is offered whatever waits and in every version of the program; for the
// rest a consent for another program or other texts is none. An undo that has not finished comes before everything.
func TestResume(t *testing.T) {
	consent := func(support string) *setupstate.Consent {
		return setupstate.NewConsent(time.Now(), "cafe01", support, true)
	}
	done := func(pages ...gui.PageID) map[string]string {
		m := map[string]string{string(gui.PageAnmelden): StageDone, string(gui.PageEinverstanden): StageDone}
		for _, p := range pages {
			m[string(p)] = StageDone
		}
		return m
	}
	with := func(m map[string]string, p gui.PageID, mark string) map[string]string {
		m[string(p)] = mark
		return m
	}
	at := func(p gui.PageID) Where { return Where{Page: p} }
	last := Where{Last: true}
	for _, c := range []struct {
		name string
		rec  setupstate.Record
		want Where
	}{
		{"nothing after consent", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: with(done(), gui.PageAnmelden, StagePartial)}, at(gui.PageAnmelden)},
		{"stopped on page 5 before her key was stored", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: with(with(done(), gui.PageAnmelden, StagePartial), gui.PageProgramme, StagePartial)}, at(gui.PageAnmelden)},
		{"stopped on page 5 after it", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: with(done(), gui.PageProgramme, StagePartial)}, at(gui.PageProgramme)},
		{"to claude", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: done(gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil)}, at(gui.PageClaude)},
		{"support chosen", setupstate.Record{Consent: consent(setupstate.SupportStanding),
			Stages: done(gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil, gui.PageClaude)}, at(gui.PageFernwartung)},
		{"no support", setupstate.Record{Consent: consent(setupstate.SupportNone),
			Stages: done(gui.PageProgramme, gui.PageJulesLocal, gui.PageProfil, gui.PageClaude)}, last},
		{"all done", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: done(AfterConsent...)}, last},
		{"a waiting part does not hold up the rest", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: with(done(gui.PageJulesLocal), gui.PageProgramme, StageWaiting)}, at(gui.PageProfil)},
		{"finished, two parts wait", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: with(with(done(AfterConsent...), gui.PageProgramme, StageWaiting), gui.PageFernwartung, StageWaiting)}, Where{Page: gui.PageProgramme, Last: true}},
		{"finished once, then stopped on page 7", setupstate.Record{Consent: consent(setupstate.SupportOnRequest),
			Stages: with(done(AfterConsent...), gui.PageProfil, StagePartial)}, Where{Page: gui.PageProfil, Last: true}},
	} {
		c.rec.Installer = "1.0.0+a"
		got, err := Resume(c.rec, "1.0.0+a", "cafe01")
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
		for name, p := range map[string][2]string{"another version": {"1.1.0+b", "cafe01"}, "other texts": {"1.0.0+a", "beef02"}} {
			got, err := Resume(c.rec, p[0], p[1])
			if c.want.Last && (err != nil || got != last) || !c.want.Last && !errors.Is(err, ErrOtherConsent) {
				t.Errorf("%s, %s: %+v, %v; only page 10 needs no new consent", c.name, name, got, err)
			}
			c.rec.Undo = setupstate.NewUndo(time.Now())
			for _, v := range [][2]string{p, {"1.0.0+a", "cafe01"}} {
				if got, err := Resume(c.rec, v[0], v[1]); err != nil || got != (Where{Undo: c.rec.Undo}) {
					t.Errorf("%s, an undo that has not finished: %+v, %v; want only the undo", c.name, got, err)
				}
			}
			c.rec.Undo = nil
		}
	}
	if _, err := Resume(setupstate.Record{Stages: done(gui.PageProgramme)}, "", ""); !errors.Is(err, ErrNothingToResume) {
		t.Errorf("no consent: %v", err)
	}
	if _, err := Resume(setupstate.Record{Consent: consent(setupstate.SupportNone), Stages: map[string]string{}}, "", "cafe01"); !errors.Is(err, ErrNothingToResume) {
		t.Errorf("consent without page 4 marked done: %v", err)
	}
}

// machineLine is a line of step 20 naming a package for the machine scope.
func machineLine(id string) string {
	return js("20", "plan", id, "engine.20.installieren", map[string]string{"scope": "Machine"})
}

// Page 5: the 1Password app and CLI first, her key into 1Password, then steps 10 and 20 in her scope. The machine
// part is not built in this version: the page names what waits for it, and the stage is partial.
func TestProgrammeStage(t *testing.T) {
	b := afterBundle(t, afterProfile(false), nil)
	setup, _ := newSetup(t, b)
	r := &fakeRunner{out: map[string][]string{
		"20": {js("20", "change", "git", "engine.20.installiert", nil), machineLine("node"), machineLine("tailscale")},
	}}
	key := secret.New([]byte("dck_stage_test_key"))
	var stored keystore.Ref
	k := &KeyStage{Store: &keystore.Fake{}, Poll: time.Millisecond, Key: func() *secret.Secret { return key },
		Forget: key.Wipe, Stored: func(ref keystore.Ref) { stored = ref }}
	p := &ProgrammeStage{Steps: r, Setup: setup, Key: k, ProgramInstalled: func() bool { return true }}
	u := newLineUpdater()
	mark, err := p.Enter(ctx(t), u)
	if err != nil {
		t.Fatal(err)
	}
	if mark != StageWaiting || u.st.Programmes.Part != "ohne_admin" || !slices.Equal(u.st.Programmes.Missing, []string{"node", "tailscale"}) {
		t.Errorf("mark %q, part %q, missing %v; want waiting, ohne_admin, node and tailscale", mark, u.st.Programmes.Part, u.st.Programmes.Missing)
	}
	if got := r.modes(); !slices.Equal(got, []string{"20", "10", "20"}) {
		t.Errorf("steps %v, want 20 (1Password), 10, 20", got)
	}
	if first := r.runs[0]; argAfter(first.Args, "-Only") != "1password,op" {
		t.Errorf("5a runs step 20 with %v, want -Only 1password,op", first.Args)
	}
	if stored == "" || !key.Empty() {
		t.Errorf("5a: stored %q, key wiped %v", stored, key.Empty())
	}
	// Nothing for the machine: done.
	r2 := &fakeRunner{}
	p2 := &ProgrammeStage{Steps: r2, Setup: setup, ProgramInstalled: func() bool { return true }}
	none := newLineUpdater()
	none.st.Consent.Support = gui.SupportNone // support chosen needs the machine part too
	if mark, err := p2.Enter(ctx(t), none); err != nil || mark != StageDone {
		t.Errorf("no machine part: %q, %v; want done", mark, err)
	}
	// A failed step fails the page.
	r3 := &fakeRunner{exit: map[string]int{"10": 1}}
	p3 := &ProgrammeStage{Steps: r3, Setup: setup, ProgramInstalled: func() bool { return true }}
	if _, err := p3.Enter(ctx(t), newLineUpdater()); !errors.Is(err, ErrStepFailed) {
		t.Errorf("step 10 failed: %v, want ErrStepFailed", err)
	}
}

// fakeElevated answers the machine part.
type fakeElevated struct {
	cancelled bool
	got       MachineNeeds
}

func (f *fakeElevated) Run(_ context.Context, need MachineNeeds, _ func(string)) (bool, error) {
	f.got = need
	return f.cancelled, nil
}

// With the elevated phase (part 2): done when it runs; when she says no at the prompt, the page waits for «Später
// mit Administrator» and the stage is partial.
func TestProgrammeMachinePart(t *testing.T) {
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	r := &fakeRunner{out: map[string][]string{"20": {machineLine("node")}}}
	m := &fakeElevated{}
	p := &ProgrammeStage{Steps: r, Setup: setup, Machine: m, ProgramInstalled: func() bool { return true }}
	u := newLineUpdater()
	u.st.Consent.Support = gui.SupportOnRequest
	if mark, err := p.Enter(ctx(t), u); err != nil || mark != StageDone {
		t.Errorf("elevated phase ran: %q, %v", mark, err)
	}
	if !slices.Equal(m.got.Packages, []string{"node"}) || m.got.Support != gui.SupportOnRequest {
		t.Errorf("the elevated phase got %+v", m.got)
	}
	no := &ProgrammeStage{Steps: r, Setup: setup, Machine: &fakeElevated{cancelled: true}, ProgramInstalled: func() bool { return true }}
	u2 := newLineUpdater()
	res := make(chan string, 1)
	c := ctx(t)
	go func() { mark, _ := no.Enter(c, u2); res <- mark }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		u2.mu.Lock()
		waiting := u2.st.Programmes.AdminCancelled
		u2.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the page never offered «Später mit Administrator»")
		}
		time.Sleep(time.Millisecond)
	}
	if handled, err := no.Act(ctx(t), gui.ActSpaeter, "", u2); !handled || err != nil {
		t.Fatalf("Später: %v %v", handled, err)
	}
	if mark := <-res; mark != StageWaiting {
		t.Errorf("without the admin: %q, want waiting", mark)
	}
}

// Page 6: step 45 from the logged-in download; her key comes from 1Password through op run, as a reference, never
// as a value on the step's arguments.
func TestJulesLocalStage(t *testing.T) {
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	r := &fakeRunner{}
	j := &JulesLocalStage{Steps: r, Setup: setup, APIURL: "https://api.jules.solutions/"}
	if mark, err := j.Enter(ctx(t), newLineUpdater()); err != nil || mark != StageDone {
		t.Fatalf("%q, %v", mark, err)
	}
	s, ok := r.run("45")
	if !ok {
		t.Fatal("step 45 did not run")
	}
	if argAfter(s.Args, "-Channel") != "https://api.jules.solutions/api/vault/jules-local" || argAfter(s.Args, "-KeyEnv") != keyEnv {
		t.Errorf("step 45 args %v", s.Args)
	}
	if s.Refs[keyEnv] != "op://v/i/f" {
		t.Errorf("step 45 refs %v, want %s from 1Password", s.Refs, keyEnv)
	}
	// Without her key in 1Password the page fails before any step.
	setup2, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	setup2.FindKey = func(context.Context) (keystore.Ref, error) { return "", nil }
	r2 := &fakeRunner{}
	if _, err := (&JulesLocalStage{Steps: r2, Setup: setup2}).Enter(ctx(t), newLineUpdater()); !errors.Is(err, ErrNoKeyRef) || len(r2.modes()) > 0 {
		t.Errorf("no key: %v, runs %v", err, r2.modes())
	}
}

// fakeGitHub answers the sign-in and the last commit.
type fakeGitHub struct {
	mu       sync.Mutex
	signedIn bool
	signIns  int
	at       time.Time
}

func (g *fakeGitHub) SignedIn(context.Context) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.signedIn, nil
}

func (g *fakeGitHub) SignIn(_ context.Context, show func(code, url string)) error {
	show("ABCD-1234", GitHubDevice)
	g.mu.Lock()
	g.signedIn = true
	g.signIns++
	g.mu.Unlock()
	return nil
}

func (g *fakeGitHub) LastCommit(context.Context, string) (time.Time, error) { return g.at, nil }

type fakeGit struct {
	branch string
	clean  bool
}

func (g fakeGit) Status(context.Context, string) (string, bool, error) { return g.branch, g.clean, nil }

// Page 7 for a client with two machines: before the clone, her GitHub sign-in, then the date of origin's last
// commit, and nothing runs until her «Erledigt, weiter»; then 30, 40, 50, 60 and 70, and done when git is clean on
// main.
func TestProfilTwoMachines(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "Beispiel.Life")
	t.Setenv("BEISPIEL_VAULT", vault)
	setup, _ := newSetup(t, afterBundle(t, afterProfile(true), nil))
	r := &fakeRunner{out: map[string][]string{"50": {js("50", "check", "js-mcp", "engine.50.mcp_mit_schluessel", map[string]string{"code": "200"})}}}
	gh := &fakeGitHub{at: time.Date(2026, 12, 12, 18, 5, 0, 0, time.UTC)}
	p := &ProfilStage{Steps: r, Setup: setup, GitHub: gh, Git: fakeGit{"main", true}}
	u := newLineUpdater()
	res := make(chan error, 1)
	var mark string
	c := ctx(t)
	go func() {
		m, err := p.Enter(c, u)
		mark = m
		res <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		u.mu.Lock()
		step, date := u.st.Profil.Step, u.st.Profil.OriginDate
		u.mu.Unlock()
		if step == "zwei_geraete" {
			if date != formatDate(gh.at) || date == "" {
				t.Errorf("origin date %q, want %q", date, formatDate(gh.at))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("page 7 never asked about the other machine")
		}
		time.Sleep(time.Millisecond)
	}
	gh.mu.Lock()
	signIns := gh.signIns
	gh.mu.Unlock()
	if signIns != 1 {
		t.Errorf("GitHub sign-ins %d before the date, want 1", signIns)
	}
	if got := r.modes(); len(got) > 0 {
		t.Errorf("steps ran before her «Erledigt, weiter»: %v", got)
	}
	if handled, err := p.Act(ctx(t), gui.ActZweiGeraeteOK, "", u); !handled || err != nil {
		t.Fatal(handled, err)
	}
	if err := <-res; err != nil {
		t.Fatal(err)
	}
	if got := r.modes(); !slices.Equal(got, []string{"30", "40", "50", "60", "70"}) {
		t.Errorf("steps %v, want 30 40 50 60 70", got)
	}
	if mark != StageDone || u.st.Profil.Step != "fertig" || !u.st.MCPConnected {
		t.Errorf("mark %q, step %q, connected %v", mark, u.st.Profil.Step, u.st.MCPConnected)
	}
}

// Without two machines, or once her vault is cloned, page 7 asks nothing; git not clean on main fails the page.
func TestProfilWithoutTheQuestion(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "Beispiel.Life")
	t.Setenv("BEISPIEL_VAULT", vault)
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	took := func(code string) map[string][]string {
		return map[string][]string{"50": {js("50", "check", "js-mcp", "engine.50.mcp_mit_schluessel", map[string]string{"code": code})}}
	}
	r := &fakeRunner{out: took("200")}
	gh := &fakeGitHub{signedIn: true}
	p := &ProfilStage{Steps: r, Setup: setup, GitHub: gh, Git: fakeGit{"main", true}}
	if mark, err := p.Enter(ctx(t), newLineUpdater()); err != nil || mark != StageDone {
		t.Errorf("one machine: %q, %v", mark, err)
	}
	// Two machines, but the clone is there (a resumed run): no question.
	if err := os.MkdirAll(filepath.Join(vault, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	setup2, _ := newSetup(t, afterBundle(t, afterProfile(true), nil))
	p2 := &ProfilStage{Steps: &fakeRunner{out: took("200")}, Setup: setup2, GitHub: &fakeGitHub{}, Git: fakeGit{"main", true}}
	if mark, err := p2.Enter(ctx(t), newLineUpdater()); err != nil || mark != StageDone {
		t.Errorf("cloned already: %q, %v", mark, err)
	}
	// Not clean.
	u := newLineUpdater()
	p3 := &ProfilStage{Steps: &fakeRunner{out: took("200")}, Setup: setup, GitHub: gh, Git: fakeGit{"main", false}}
	if mark, err := p3.Enter(ctx(t), u); err != nil || mark != StagePartial || u.last() != gui.PhaseFailed {
		t.Errorf("dirty vault: %q, %v, phase %v; want partial and failed", mark, err, u.last())
	}
	if u.st.Notes[gui.PageProfil].Key != noteProfilNichtSauber {
		t.Errorf("note %+v", u.st.Notes[gui.PageProfil])
	}
	// Step 50 ends well, but the platform did not take her key: the page is not done.
	for name, out := range map[string]map[string][]string{"no line": nil, "a 401": took("401")} {
		u := newLineUpdater()
		p := &ProfilStage{Steps: &fakeRunner{out: out}, Setup: setup, GitHub: gh, Git: fakeGit{"main", true}}
		mark, err := p.Enter(ctx(t), u)
		if err != nil || mark != StagePartial || u.last() != gui.PhaseFailed || u.st.MCPConnected || u.st.Notes[gui.PageProfil].Key != noteProfilNichtVerbunden {
			t.Errorf("%s: %q, %v, phase %v, connected %v, note %+v", name, mark, err, u.last(), u.st.MCPConnected, u.st.Notes[gui.PageProfil])
		}
	}
}

// The profile's steps get her key's reference, made on her PC, in a profile.json of their own: step 70 builds the
// launcher with it. The bundle's file and a reference the profile already has stay.
func TestRunProfile(t *testing.T) {
	read := func(p string) map[string]any {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	d, err := setup.Disk()
	if err != nil {
		t.Fatal(err)
	}
	before := read(d.ProfileJSON())
	p, err := d.RunProfile("op://v/i/f")
	if err != nil {
		t.Fatal(err)
	}
	got := read(p)
	settings, _ := got["settings"].(map[string]any)
	if p == d.ProfileJSON() || settings["PlatformKeyRef"] != "op://v/i/f" {
		t.Errorf("%s holds the reference %v", p, settings["PlatformKeyRef"])
	}
	delete(settings, "PlatformKeyRef")
	if was, _ := before["settings"].(map[string]any); was != nil {
		delete(was, "PlatformKeyRef")
	} else if len(settings) == 0 {
		delete(got, "settings")
	}
	if !reflect.DeepEqual(got, before) {
		t.Errorf("beside the reference the file changed: %v, was %v", got, before)
	}
	d.Profile.Settings = map[string]any{"PlatformKeyRef": "op://his/own/ref"}
	if p, err := d.RunProfile("op://v/i/f"); err != nil || p != d.ProfileJSON() {
		t.Errorf("a reference of the profile's own: %q, %v", p, err)
	}
	// Page 7 hands it to its steps.
	t.Setenv("BEISPIEL_VAULT", filepath.Join(t.TempDir(), "Beispiel.Life"))
	setup, _ = newSetup(t, afterBundle(t, afterProfile(false), nil))
	r := &fakeRunner{out: map[string][]string{"50": {js("50", "check", "js-mcp", "engine.50.mcp_mit_schluessel", map[string]string{"code": "200"})}}}
	if _, err := (&ProfilStage{Steps: r, Setup: setup, GitHub: &fakeGitHub{signedIn: true}, Git: fakeGit{"main", true}}).Enter(ctx(t), newLineUpdater()); err != nil {
		t.Fatal(err)
	}
	s70, ok := r.run("70")
	if !ok {
		t.Fatal("step 70 did not run")
	}
	if set, _ := read(argAfter(s70.Args, "-ProfileJson"))["settings"].(map[string]any); set["PlatformKeyRef"] != "op://v/i/f" {
		t.Errorf("step 70 gets the reference %v", set["PlatformKeyRef"])
	}
}

// fakeClaude answers `claude mcp list` from a script, one answer per call, the last one again.
// fakeClaude answers `mcp list` twice over: plain is claude itself, hers the launcher's claude. Each list's last answer
// repeats.
type fakeClaude struct {
	mu          sync.Mutex
	opened      [][]string
	plain, hers []map[string]MCPServer
	plainCalls  int
	hersAt      []int       // how many plain answers she had seen at each check through the launcher
	when        []time.Time // and when that was
	argv        []string
}

func (c *fakeClaude) Open(_ string, argv []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opened = append(c.opened, argv)
	return nil
}

func (c *fakeClaude) Servers(_ context.Context, _ string, argv []string) (map[string]MCPServer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Equal(argv, []string{"claude"}) {
		c.plainCalls++
		if len(c.plain) == 0 {
			return nil, exec.ErrNotFound
		}
		return c.plain[min(c.plainCalls, len(c.plain))-1], nil
	}
	c.argv = argv
	c.hersAt, c.when = append(c.hersAt, c.plainCalls), append(c.when, time.Now())
	return c.hers[min(len(c.hersAt), len(c.hers))-1], nil
}

// mcp is an answer of `mcp list`: the states of JS-MCP and jules-local, c connected, p pending, x neither.
func mcp(states string) map[string]MCPServer {
	m := map[string]MCPServer{}
	for i, n := range claudeServers {
		m[n] = MCPServer{Connected: states[i] == 'c', Pending: states[i] == 'p'}
	}
	return m
}

// Page 8 opens the terminal through her launcher and waits until JS-MCP and jules-local are both connected; the
// check that counts goes through the same launcher, so it has the key her own Claude has, or none. Each such check may
// bring up 1Password, so there is none before she has approved both servers, and few after: six in its 15 minutes. The
// clock is the test's own (synctest), so these are the program's real times, however slow the machine is.
func TestClaudeStage(t *testing.T) { synctest.Test(t, claudeStage) }

func claudeStage(t *testing.T) {
	ctx := func(*testing.T) context.Context { return context.Background() }
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	shim := filepath.Join(local, "JulesSolutions", "bin", "js.cmd")
	if err := os.MkdirAll(filepath.Dir(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shim, []byte("@echo off"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEISPIEL_VAULT", t.TempDir())
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	// She approves the servers at the fourth look. Claude itself says "connected" from then on, which counts for nothing:
	// only the launcher's answer shows that her own Claude has the key.
	cl := &fakeClaude{plain: []map[string]MCPServer{{}, mcp("pp"), mcp("px"), mcp("cc")}, hers: []map[string]MCPServer{mcp("xc"), mcp("cc")}}
	c := &ClaudeStage{Setup: setup, Claude: cl}
	u := newLineUpdater()
	if mark, err := c.Enter(ctx(t), u); err != nil || mark != StageDone {
		t.Fatalf("%q, %v", mark, err)
	}
	if len(cl.opened) != 1 || !slices.Equal(cl.opened[0], []string{shim, "claude"}) {
		t.Errorf("terminal %v, want her launcher's claude", cl.opened)
	}
	if len(cl.hersAt) != 2 || cl.hersAt[0] != 4 || !slices.Equal(cl.argv, []string{shim, "claude"}) {
		t.Errorf("checks through %v after %v looks; want two through her launcher's claude, the first after the fourth look", cl.argv, cl.hersAt)
	}
	for _, s := range u.st.Servers {
		if !s.Checked || !s.Connected {
			t.Errorf("server %+v", s)
		}
	}
	// «Nochmals versuchen» asks again and opens no second terminal; a server that never connects fails the page.
	refused := &fakeClaude{plain: []map[string]MCPServer{mcp("xc")}, hers: []map[string]MCPServer{mcp("xc")}}
	start := time.Now()
	if _, err := (&ClaudeStage{Setup: setup, Claude: refused}).Enter(ctx(t), newLineUpdater()); !errors.Is(err, ErrNotConnected) {
		t.Errorf("never connected: %v", err)
	}
	if took := time.Since(start); took < 15*time.Minute || took > 15*time.Minute+10*time.Second {
		t.Errorf("never connected: the page gave up after %s, want 15 minutes", took)
	}
	// each gap twice the one before, however often the program looks
	var at []int
	for _, w := range refused.when {
		at = append(at, int(w.Sub(start)/time.Second))
	}
	if !slices.Equal(at, []int{0, 20, 60, 140, 300, 620}) || refused.plainCalls < 100 {
		t.Errorf("checks through the launcher after %v seconds, %d looks; want 0, 20, 60, 140, 300 and 620, and a look every 5 seconds", at, refused.plainCalls)
	}
	// She never approves: 1Password is not asked once, and the page does not call a server unconnected.
	waiting := &fakeClaude{plain: []map[string]MCPServer{mcp("pc")}, hers: []map[string]MCPServer{mcp("cc")}}
	u = newLineUpdater()
	if _, err := (&ClaudeStage{Setup: setup, Claude: waiting}).Enter(ctx(t), u); !errors.Is(err, ErrNotConnected) {
		t.Errorf("not approved: %v", err)
	}
	if len(waiting.hersAt) != 0 || u.st.Servers[0].Checked {
		t.Errorf("not approved: %d checks through the launcher, servers %+v; want none, and nothing said of them", len(waiting.hersAt), u.st.Servers)
	}
	// claude itself is not found: the launcher's answer decides, asked for with the same growing gaps.
	npm := &fakeClaude{hers: []map[string]MCPServer{mcp("pp"), mcp("cc")}}
	if mark, err := (&ClaudeStage{Setup: setup, Claude: npm}).Enter(ctx(t), newLineUpdater()); err != nil || mark != StageDone || len(npm.hersAt) != 2 {
		t.Errorf("no claude in the PATH: %q, %v, %d checks through the launcher; want done after two", mark, err, len(npm.hersAt))
	}
	// Without a launcher her Claude is claude itself, and its answer counts.
	if err := os.Remove(shim); err != nil {
		t.Fatal(err)
	}
	bare := &fakeClaude{plain: []map[string]MCPServer{mcp("pp"), mcp("cc")}}
	if mark, err := (&ClaudeStage{Setup: setup, Claude: bare}).Enter(ctx(t), newLineUpdater()); err != nil || mark != StageDone || len(bare.hersAt) != 0 {
		t.Errorf("no launcher: %q, %v, checks %v", mark, err, bare.hersAt)
	}
	if err := os.WriteFile(shim, []byte("@echo off"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Enter(ctx(t), newLineUpdater()); err != nil || len(cl.opened) != 1 {
		t.Errorf("again: %v, terminals %d", err, len(cl.opened))
	}
}

func TestParseMCPList(t *testing.T) {
	out := "Checking MCP server health...\r\n\r\nJS-MCP: https://api.jules.solutions/mcp (HTTP) - ✓ Connected\r\n" +
		"jules-local: C:\\Users\\anna\\.local\\bin\\jules-mcp.exe  - ✗ Failed to connect\r\nother: x - ✓ Connected\r\n"
	got := parseMCPList(out)
	on, off := MCPServer{Connected: true}, MCPServer{}
	if len(got) != 3 || got["JS-MCP"] != on || got["jules-local"] != off || got["other"] != on {
		t.Errorf("parsed %v", got)
	}
	// Claude Code 2.1.357, before she has approved JS-MCP: as it printed it.
	got = parseMCPList("JS-MCP: https://api.jules.solutions/mcp (HTTP) - ⏸ Pending approval (run `claude` here and approve when asked)\n" +
		"jules-local: jules-mcp.exe - ✘ Failed to connect — CONNECTION_CLOSED: Connection closed\n")
	if len(got) != 2 || got["JS-MCP"] != (MCPServer{Pending: true}) || got["jules-local"] != off || approved(got) {
		t.Errorf("parsed %v", got)
	}
}

// «Rückgängig machen»: first the list (-Uninstall -WhatIf), then her second click reverts, both in reverse step
// order; step 30 never gets -Force, so her vault and her repository stay; the marks after her consent go once every
// step reverted, and a failed step does not stop the others.
func TestUndoReverseOrder(t *testing.T) {
	setup, state := newSetup(t, afterBundle(t, afterProfile(false), nil))
	for _, p := range append([]gui.PageID{gui.PageEinverstanden}, AfterConsent...) {
		if err := setup.Mark(p, StageDone); err != nil {
			t.Fatal(err)
		}
	}
	marked := len(AfterConsent) + 1
	if _, err := setupstate.Update(state, func(r *setupstate.Record) error {
		r.Consent = setupstate.NewConsent(time.Now(), "cafe01", setupstate.SupportNone, true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{out: map[string][]string{"45uw": {js("45", "plan", "jules-local", "engine.45.installieren", nil)}}}
	f := &FertigStage{Steps: r, Setup: setup}
	u := newLineUpdater()
	if handled, err := f.Act(ctx(t), gui.ActRueckgaengig, "", u); !handled || err != nil {
		t.Fatal(handled, err)
	}
	want := []string{"70", "60", "50", "45", "40", "30", "20", "10"}
	var w []string
	for _, id := range want {
		w = append(w, id+"uw")
	}
	if got := r.modes(); !slices.Equal(got, w) {
		t.Errorf("the list ran %v, want %v", got, w)
	}
	if u.st.Undo != "liste" || len(stagesOf(t, state)) != marked {
		t.Errorf("after the list: undo %q, stages %v; want the list and nothing changed", u.st.Undo, stagesOf(t, state))
	}
	r.runs = nil
	if handled, err := f.Act(ctx(t), gui.ActRueckgaengigJa, "", u); !handled || err != nil {
		t.Fatal(handled, err)
	}
	var wu []string
	for _, id := range want {
		wu = append(wu, id+"u")
	}
	if got := r.modes(); !slices.Equal(got, wu) {
		t.Errorf("the revert ran %v, want %v", got, wu)
	}
	for _, s := range r.runs {
		if slices.Contains(s.Args, "-Force") {
			t.Errorf("step %s ran with -Force", s.ID)
		}
	}
	// Her consent went with it: nothing runs again before she has given a new one.
	rec, err := setupstate.Read(state)
	if err != nil || u.st.Undo != "fertig" || len(rec.Stages) != 0 || rec.Consent != nil || rec.Undo != nil {
		t.Errorf("after the revert: undo %q, stages %v, consent %+v, %v; want fertig and neither", u.st.Undo, rec.Stages, rec.Consent, err)
	}
	if _, err := Resume(rec, "", "cafe01"); !errors.Is(err, ErrNothingToResume) {
		t.Errorf("after the revert a start goes on: %v", err)
	}
	if err := setup.Mark(gui.PageEinverstanden, StageDone); err != nil {
		t.Fatal(err)
	}
	// A failed step: the others still run, the marks stay, the page says which.
	for _, p := range AfterConsent {
		if err := setup.Mark(p, StageDone); err != nil {
			t.Fatal(err)
		}
	}
	r2 := &fakeRunner{exit: map[string]int{"50u": 1}}
	f2 := &FertigStage{Steps: r2, Setup: setup}
	u2 := newLineUpdater()
	if _, err := f2.Act(ctx(t), gui.ActRueckgaengigJa, "", u2); err != nil {
		t.Fatal(err)
	}
	if got := r2.modes(); !slices.Equal(got, wu) {
		t.Errorf("after a failure the revert ran %v, want all of %v", got, wu)
	}
	if u2.st.Undo != "teilweise" || u2.st.Notes[gui.PageFertig].Vars["schritte"] != "50" || len(stagesOf(t, state)) != marked {
		t.Errorf("failed step: undo %q, note %+v, stages %v", u2.st.Undo, u2.st.Notes[gui.PageFertig], stagesOf(t, state))
	}
	// A step that does not even start stops the others as little.
	r4 := &fakeRunner{fail: map[string]error{"50u": errors.New("powershell.exe is gone")}}
	u4 := newLineUpdater()
	if _, err := (&FertigStage{Steps: r4, Setup: setup}).Act(ctx(t), gui.ActRueckgaengigJa, "", u4); err != nil {
		t.Fatal(err)
	}
	if got := r4.modes(); !slices.Equal(got, wu) || u4.st.Undo != "teilweise" || u4.st.Notes[gui.PageFertig].Vars["schritte"] != "50" {
		t.Errorf("a step did not start: ran %v, undo %q, note %+v", got, u4.st.Undo, u4.st.Notes[gui.PageFertig])
	}
	// The undo that did not finish is marked. The next one finds nothing left to revert: that finishes it.
	if rec, err = setupstate.Read(state); err != nil || rec.Undo == nil || rec.Undo.Time().IsZero() {
		t.Fatalf("after an undo with a failed step: %+v, %v; want its mark, with a time", rec.Undo, err)
	}
	f5 := &FertigStage{Steps: &fakeRunner{}, Setup: setup}
	u5 := newLineUpdater()
	if _, err := f5.Enter(ctx(t), u5); err != nil || u5.st.UndoSince == "" {
		t.Fatalf("page 10 after it: %v, since %q; want when it began", err, u5.st.UndoSince)
	}
	if _, err := f5.Act(ctx(t), gui.ActRueckgaengig, "", u5); err != nil {
		t.Fatal(err)
	}
	if rec, err = setupstate.Read(state); err != nil || u5.st.Undo != "fertig" || u5.st.UndoSince != "" || rec.Undo != nil || rec.Consent != nil || len(rec.Stages) != 0 {
		t.Errorf("nothing left of the undo: undo %q, record %+v, %v; want it finished", u5.st.Undo, rec, err)
	}
	// Nothing recorded: the list says so instead of an empty dialog.
	f3 := &FertigStage{Steps: &fakeRunner{}, Setup: setup}
	u3 := newLineUpdater()
	if _, err := f3.Act(ctx(t), gui.ActRueckgaengig, "", u3); err != nil {
		t.Fatal(err)
	}
	if u3.st.Undo != "" || u3.st.Notes[gui.PageFertig].Key != noteUndoNichts {
		t.Errorf("nothing to revert: undo %q, note %+v", u3.st.Undo, u3.st.Notes[gui.PageFertig])
	}
}

// Page 10: the download may go only with the installed copy there and the program running from her Downloads; it
// goes to the Recycle Bin, never deleted.
func TestFertigDeletesOnlyHerDownload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("BEISPIEL_VAULT", filepath.Join(home, "Beispiel.Life"))
	setup, _ := newSetup(t, afterBundle(t, afterProfile(false), nil))
	exe := filepath.Join(home, "Downloads", "Jules-Solutions-Installer.exe")
	var recycled []string
	installed := false
	f := &FertigStage{Steps: &fakeRunner{}, Setup: setup, Installer: exe, LogPath: `C:\log.txt`,
		ProgramInstalled: func() bool { return installed }, Recycle: func(p string) error { recycled = append(recycled, p); return nil }}
	u := newLineUpdater()
	if mark, err := f.Enter(ctx(t), u); err != nil || mark != StageDone {
		t.Fatal(mark, err)
	}
	if u.st.Fertig.CanDelete || !u.st.NoReport || u.st.Fertig.Shortcut != "Beispiel" || u.st.Fertig.LogPath != `C:\log.txt` {
		t.Errorf("fertig %+v, no report %v", u.st.Fertig, u.st.NoReport)
	}
	if _, err := f.Act(ctx(t), gui.ActLoeschenJa, "", u); err != nil || len(recycled) > 0 {
		t.Errorf("no installed copy: %v, recycled %v", err, recycled)
	}
	installed = true
	if _, err := f.Act(ctx(t), gui.ActLoeschenJa, "", u); err != nil || !slices.Equal(recycled, []string{exe}) {
		t.Errorf("installed copy: %v, recycled %v", err, recycled)
	}
	f.Installer = filepath.Join(home, "Desktop", "Jules-Solutions-Installer.exe")
	if _, err := f.Act(ctx(t), gui.ActLoeschenJa, "", u); err != nil || len(recycled) != 1 {
		t.Errorf("not in Downloads: %v, recycled %v", err, recycled)
	}
}

// Page 4 with her bundle: steps 45, 50 and the profile's steps join the -WhatIf pass, each with -WhatIf, 45 without
// her key and 50 without -KeyItem; their names reach the page.
func TestConsentPlansTheStepsAfterIt(t *testing.T) {
	b := afterBundle(t, afterProfile(false), nil)
	setup, _ := newSetup(t, b)
	steps := &fakeSteps{out: planLines()}
	after := &fakeRunner{out: map[string][]string{"45w": {js("45", "plan", "jules-local", "engine.45.laden_und_installieren", nil)}}}
	c := &ConsentStage{Steps: steps, Bundle: func() *downloads.Bundle { return b },
		Dir: setup.Profiles, After: after, Setup: setup, Channel: "https://api.jules.solutions" + JulesLocalPath,
		ProgramInstalled: func() bool { return true }}
	u := newLineUpdater()
	if err := c.Enter(ctx(t), u); err != nil {
		t.Fatal(err)
	}
	if got := after.modes(); !slices.Equal(got, []string{"45w", "30w", "40w", "50w", "60w", "70w"}) {
		t.Errorf("after-consent -WhatIf pass %v", got)
	}
	for _, s := range after.runs {
		if len(s.Refs) > 0 || slices.Contains(s.Args, "-KeyItem") || slices.Contains(s.Args, "-TestKey") {
			t.Errorf("step %s reads her key before her consent: %v %v", s.ID, s.Args, s.Refs)
		}
	}
	if !slices.Contains(u.st.PlanIDs, "jules-local") {
		t.Errorf("plan ids %v, want jules-local", u.st.PlanIDs)
	}
	// A FEHLT line of a step after it fails the pass.
	bad := &fakeRunner{out: map[string][]string{"30w": {js("30", "miss", "", "", nil)}}}
	c2 := &ConsentStage{Steps: &fakeSteps{out: planLines()}, Bundle: func() *downloads.Bundle { return b },
		Dir: setup.Profiles, After: bad, Setup: setup, ProgramInstalled: func() bool { return true }}
	u2 := newLineUpdater()
	if err := c2.Enter(ctx(t), u2); err != nil || u2.last() != gui.PhaseFailed {
		t.Errorf("a FEHLT line in step 30's plan: %v, phase %v", err, u2.last())
	}
}

// A resumed run has no key in memory: 5a is done when her 1Password holds the item of an earlier run, and fails
// with its note when it does not.
func TestKeyStageResumed(t *testing.T) {
	var stored keystore.Ref
	k := &KeyStage{Store: &keystore.Fake{}, Poll: time.Millisecond, Key: func() *secret.Secret { return nil },
		Find:   func(context.Context) (keystore.Ref, error) { return "op://v/i/f", nil },
		Stored: func(r keystore.Ref) { stored = r }}
	u := newUpdater()
	if err := k.Enter(ctx(t), u); err != nil || stored != "op://v/i/f" || u.st.Programmes.OnePassword != "fertig" {
		t.Errorf("resumed with the item: %v, stored %q, 5a %q", err, stored, u.st.Programmes.OnePassword)
	}
	k.Find = func(context.Context) (keystore.Ref, error) { return "", nil }
	u2 := newUpdater()
	if err := k.Enter(ctx(t), u2); !errors.Is(err, ErrNoKey) || u2.st.Notes[gui.PageProgramme].Key != noteKeinSchluessel {
		t.Errorf("resumed without the item: %v, note %+v", err, u2.st.Notes[gui.PageProgramme])
	}
}

// Every catalog key the stages after her consent name exists, with the placeholders they fill.
func TestAfterTextsInCatalog(t *testing.T) {
	cat, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	for k, vars := range map[i18n.Key][]string{
		noteProfilNichtSauber: {"zweig"}, noteProfilNichtVerbunden: nil, noteUndoTeilweise: {"schritte"},
		noteUndoNichts: nil, noteUndoListe: nil, noteKeinSchluessel: nil,
	} {
		if !cat.Has(k) {
			t.Errorf("%s is not in the catalog", k)
			continue
		}
		if got := cat.Placeholders(k); !slices.Equal(got, vars) && !(len(got) == 0 && len(vars) == 0) {
			t.Errorf("%s needs %v, the stage gives %v", k, got, vars)
		}
	}
}

// A profile step runs by its path in the bundle with the protocol's arguments; a step with references runs under
// op run, which gets the references in its environment and never a value; a value that is not a reference, or a
// profile path that is not absolute, never runs.
func TestEngineRunStep(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Local"))
	t.Setenv("SystemRoot", filepath.Join(root, "Windows"))
	old := lookOp
	lookOp = func() (string, error) { return filepath.Join(root, "op", "op.exe"), nil }
	t.Cleanup(func() { lookOp = old })
	var calls, envs [][]string
	e := &Engine{Version: "1.2.3", Exec: func(_ context.Context, exe string, args, env []string, _ func(string)) (int, string, error) {
		calls = append(calls, append([]string{exe}, args...))
		envs = append(envs, env)
		return 0, "", nil
	}}
	t.Setenv("PSMODULEPATH", `C:\Program Files\PowerShell\7\Modules`) // the program was started from PowerShell 7
	for _, name := range proc.WebView2Env {
		t.Setenv(name, "ours") // the window's library set them in this process
	}
	ps := filepath.Join(root, "Windows", "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	file := filepath.Join(root, "bundle", "setup", "steps", "30-New-Vault.ps1")
	if _, _, err := e.RunStep(ctx(t), Step{ID: "30", File: file, Args: []string{"-Mode", "clone"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	want := []string{ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file,
		"-Report", "json", "-Scope", "User", "-Mode", "clone"}
	if !slices.Equal(calls[0], want) {
		t.Errorf("profile step ran %q\nwant %q", calls[0], want)
	}
	for _, kv := range envs[0] {
		if strings.HasPrefix(strings.ToUpper(kv), "PSMODULEPATH=") {
			t.Errorf("the step gets PowerShell 7's modules: %s", kv)
		}
	}
	if _, _, err := e.RunStep(ctx(t), Step{ID: "45", Script: step45, Args: []string{"-KeyEnv", keyEnv},
		Refs: map[string]string{keyEnv: "op://v/i/f"}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(root, "Local", "JulesSolutions", "installer", "engine", "1.2.3")
	wantOp := []string{filepath.Join(root, "op", "op.exe"), "run", "--", ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy",
		"Bypass", "-File", filepath.Join(copyDir, "steps", step45), "-Report", "json", "-Scope", "User", "-KeyEnv", keyEnv}
	if len(calls) != 2 || !slices.Equal(calls[1], wantOp) {
		t.Fatalf("op run %q\nwant %q", calls, wantOp)
	}
	for i, env := range envs {
		for _, name := range proc.WebView2Env {
			if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), name+"=") }) {
				t.Errorf("step %d gets the window's %s", i, name)
			}
		}
	}
	if envOf(envs[1], keyEnv) != "op://v/i/f" {
		t.Errorf("%s in the step's environment: %q, want the reference", keyEnv, envOf(envs[1], keyEnv))
	}
	for _, bad := range []Step{
		{ID: "45", Script: step45, Refs: map[string]string{keyEnv: "dck_not_a_reference"}},
		{ID: "30", File: filepath.Join("bundle", "30.ps1")},
		{ID: "30", Script: step45, File: file},
		{ID: "99", Script: "99-Nope.ps1"},
	} {
		if _, _, err := e.RunStep(ctx(t), bad, func(string) {}); err == nil {
			t.Errorf("step %+v ran", bad)
		}
	}
	if len(calls) != 2 {
		t.Errorf("%d runs, want 2", len(calls))
	}
	if lib, err := e.Lib(); err != nil || lib != filepath.Join(copyDir, "lib") {
		t.Errorf("Lib %q, %v", lib, err)
	}
}

// git's porcelain status with --branch: the branch from its first line, clean when no other line follows.
func TestParseStatus(t *testing.T) {
	for out, want := range map[string]struct {
		branch string
		clean  bool
	}{
		"## main...origin/main\n":               {"main", true},
		"## main...origin/main [ahead 1]\r\n":   {"main", true},
		"## main...origin/main\n M .mcp.json\n": {"main", false},
		"## feature/x\n?? new.txt\n":            {"feature/x", false},
		"## No commits yet on main\n":           {"main", true},
		"## HEAD (no branch)\n":                 {"HEAD", true},
	} {
		b, c, err := parseStatus([]byte(out))
		if err != nil || b != want.branch || c != want.clean {
			t.Errorf("%q: %q %v %v; want %q %v", out, b, c, err, want.branch, want.clean)
		}
	}
	if _, _, err := parseStatus([]byte(" M x\n")); err == nil {
		t.Error("a status without its branch line read")
	}
}

// The date of origin's last commit comes from the newest commit of GET /repos/{repo}/commits.
func TestLastCommitTime(t *testing.T) {
	body := `[{"sha":"a","commit":{"committer":{"date":"2026-12-12T18:05:00Z"}}},{"sha":"b","commit":{"committer":{"date":"2026-01-01T00:00:00Z"}}}]`
	at, err := lastCommitTime([]byte(body))
	if err != nil || !at.Equal(time.Date(2026, 12, 12, 18, 5, 0, 0, time.UTC)) {
		t.Errorf("%v, %v", at, err)
	}
	if _, err := lastCommitTime([]byte(`[]`)); err == nil {
		t.Error("an empty repository gave a date")
	}
	for _, repo := range []string{"Beispiel/Beispiel.Life", "a-b/c_d.e"} {
		if !repoName.MatchString(repo) {
			t.Errorf("%q refused", repo)
		}
	}
	for _, repo := range []string{"../x", "a/b/c", "a b/c", "-a/b", "a/b?per_page=100"} {
		if repoName.MatchString(repo) {
			t.Errorf("%q taken as owner/name", repo)
		}
	}
}

// The one-time code is read from the GitHub CLI's line.
func TestOneTimeCode(t *testing.T) {
	m := oneTimeCode.FindStringSubmatch("! First copy your one-time code: A1F4-3B3C")
	if m == nil || m[1] != "A1F4-3B3C" {
		t.Errorf("%v", m)
	}
}

// ghHelperEnv makes this test binary act as the GitHub CLI (init below): it takes gh's own arguments, which go test's
// flags would not.
const ghHelperEnv = "JULES_STAGES_GH_HELPER"

func init() {
	if os.Getenv(ghHelperEnv) == "1" {
		fmt.Fprintln(os.Stderr, "! First copy your one-time code: A1F4-3B3C")
		fmt.Fprintln(os.Stderr, "failed to authenticate: the code has expired")
		os.Exit(1)
	}
}

// GitHub's one-time code goes to her page, and neither to the log nor into the error of a sign-in that failed, which
// ends there too.
func TestOneTimeCodeStaysOutOfTheLog(t *testing.T) {
	// A copy under a name of its own on the PATH: were it "gh", a real one could answer.
	dir := t.TempDir()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	file := "gh-helper"
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, file), self, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(ghHelperEnv, "1")
	var log, shown strings.Builder
	g := &GH{Bin: "gh-helper", Open: func(string) error { return nil }, Log: func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) }}
	err = g.SignIn(ctx(t), func(code, url string) { shown.WriteString(code + " " + url) })
	if shown.String() != "A1F4-3B3C "+GitHubDevice {
		t.Errorf("her page shows %q", shown.String())
	}
	if err == nil || !strings.Contains(err.Error(), "the code has expired") || !strings.Contains(log.String(), "First copy your one-time code: ***") {
		t.Errorf("the sign-in: %v; log %q", err, log.String())
	}
	if strings.Contains(fmt.Sprint(err)+log.String(), "A1F4") {
		t.Errorf("the code is in the log: %q, %v", log.String(), err)
	}
}

// The sign-in counts as finished only once her key is in her 1Password: a start before that goes back to it, one after
// it does not, and a key that is gone again takes it back. A new consent comes with a new key.
func TestSignInIsDoneWithHerKeyStored(t *testing.T) {
	setup, state := newSetup(t, nil)
	consent := &ConsentStage{State: setup.State, Catalog: "cafe01", Installer: "1.0.0+a"}
	agree := func() {
		t.Helper()
		u := newLineUpdater()
		u.st.Consent.Support = gui.SupportNone
		if _, err := consent.Act(gui.ActEinverstanden, u, u); err != nil {
			t.Fatal(err)
		}
	}
	goesOn := func(want gui.PageID, when string) {
		t.Helper()
		rec, err := setupstate.Read(state)
		if err != nil {
			t.Fatal(err)
		}
		if w, err := Resume(rec, "1.0.0+a", "cafe01"); err != nil || w != (Where{Page: want}) {
			t.Errorf("%s: goes on with %+v, %v; want %s", when, w, err, want)
		}
	}
	agree()
	goesOn(gui.PageAnmelden, "after her consent")
	if err := setup.Mark(gui.PageProgramme, StagePartial); err != nil {
		t.Fatal(err)
	}
	goesOn(gui.PageAnmelden, "page 5 before her key is stored")

	stored := false
	k := &KeyStage{Store: &keystore.Fake{}, Poll: time.Millisecond, Key: func() *secret.Secret { return nil },
		Find: func(context.Context) (keystore.Ref, error) {
			if stored {
				return "op://v/i/f", nil
			}
			return "", nil
		}, Stored: setup.KeyStored, Lost: setup.KeyLost}
	stored = true
	if err := k.Enter(ctx(t), newUpdater()); err != nil {
		t.Fatal(err)
	}
	goesOn(gui.PageProgramme, "page 5 after her key is stored")
	stored = false
	if err := k.Enter(ctx(t), newUpdater()); !errors.Is(err, ErrNoKey) {
		t.Fatalf("her item is gone: %v", err)
	}
	goesOn(gui.PageAnmelden, "her item is gone")

	setup.KeyStored("op://v/i/f")
	agree()
	goesOn(gui.PageAnmelden, "a new consent, whose key is not stored yet")
}

// undoRecord is a finished run's record with her consent, and the setup it belongs to.
func undoRecord(t *testing.T) (*Setup, string, func() setupstate.Record) {
	t.Helper()
	setup, state := newSetup(t, afterBundle(t, afterProfile(false), nil))
	if _, err := setupstate.Update(state, func(r *setupstate.Record) error {
		r.Consent = setupstate.NewConsent(time.Now(), "cafe01", setupstate.SupportNone, true)
		for _, p := range append([]gui.PageID{gui.PageAnmelden, gui.PageEinverstanden}, AfterConsent...) {
			r.Stages[string(p)] = StageDone
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return setup, state, func() setupstate.Record {
		t.Helper()
		rec, err := setupstate.Read(state)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
}

// Her own work in the workspace keeps it, and only it: step 30 says so with a code of its own, the other steps are
// reverted, and the undo is finished. The same code from another step, and any other code of step 30, is a failure.
func TestUndoKeepsHerWork(t *testing.T) {
	kept := func(m string) *fakeRunner {
		return &fakeRunner{exit: map[string]int{m + "uw": exitKept, m + "u": exitKept},
			out: map[string][]string{"45uw": {js("45", "plan", "jules-local", "engine.45.installieren", nil)}}}
	}
	setup, _, record := undoRecord(t)
	f, u := &FertigStage{Steps: kept("30"), Setup: setup}, newLineUpdater()
	if _, err := f.Act(ctx(t), gui.ActRueckgaengig, "", u); err != nil || u.st.Undo != "liste" || !u.st.UndoKept || record().Consent == nil {
		t.Fatalf("the list: %v, undo %q, kept %v; want the list, and that her workspace stays", err, u.st.Undo, u.st.UndoKept)
	}
	if _, err := f.Act(ctx(t), gui.ActRueckgaengigJa, "", u); err != nil || u.st.Undo != "fertig" || !u.st.UndoKept || u.st.UndoOpen {
		t.Errorf("the revert: %v, undo %q, kept %v, open %v; want it finished without her workspace", err, u.st.Undo, u.st.UndoKept, u.st.UndoOpen)
	}
	if rec := record(); rec.Consent != nil || rec.Undo != nil {
		t.Errorf("after it: consent %+v, undo %+v", rec.Consent, rec.Undo)
	}
	// Nothing but her workspace is left: that is finished too, and no failure.
	setup, _, record = undoRecord(t)
	only, u2 := &fakeRunner{exit: map[string]int{"30uw": exitKept}}, newLineUpdater()
	if _, err := (&FertigStage{Steps: only, Setup: setup}).Act(ctx(t), gui.ActRueckgaengig, "", u2); err != nil || u2.st.Undo != "fertig" || !u2.st.UndoKept || record().Consent != nil {
		t.Errorf("only her workspace is left: %v, undo %q, kept %v", err, u2.st.Undo, u2.st.UndoKept)
	}
	for name, r := range map[string]*fakeRunner{
		"step 30 failed":                      {exit: map[string]int{"30uw": 1, "30u": 1}},
		"another step with step 30's code":    kept("40"),
		"step 30 did not start":               {fail: map[string]error{"30uw": errors.New("no such file"), "30u": errors.New("no such file")}},
		"her workspace stays, step 40 failed": {exit: map[string]int{"30uw": exitKept, "30u": exitKept, "40uw": 1, "40u": 1}},
	} {
		setup, _, record := undoRecord(t)
		f, u := &FertigStage{Steps: r, Setup: setup}, newLineUpdater()
		if _, err := f.Act(ctx(t), gui.ActRueckgaengig, "", u); err != nil || u.st.Undo != "" || u.st.Notes[gui.PageFertig].Key != noteUndoListe || record().Undo != nil {
			t.Errorf("%s, the list: %v, undo %q, note %+v", name, err, u.st.Undo, u.st.Notes[gui.PageFertig])
		}
		if _, err := f.Act(ctx(t), gui.ActRueckgaengigJa, "", u); err != nil || u.st.Undo != "teilweise" || !u.st.UndoOpen || record().Undo == nil || record().Consent == nil {
			t.Errorf("%s, the revert: %v, undo %q; want it marked as not finished", name, err, u.st.Undo)
		}
	}
}

// marksRunner looks at the state record while a step runs.
type marksRunner struct {
	*fakeRunner
	seen func(mode string)
}

func (r *marksRunner) RunStep(ctx context.Context, s Step, line func(string)) (int, string, error) {
	r.seen(mode(s))
	return r.fakeRunner.RunStep(ctx, s, line)
}

// An undo is marked before its first step, never by its list, and stays marked when it is cut off: the next start goes
// to page 10 and offers to finish it, and to nothing that would install again. Without the mark no step runs.
func TestUndoIsMarkedBeforeItsFirstStep(t *testing.T) {
	setup, _, record := undoRecord(t)
	c, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &marksRunner{fakeRunner: &fakeRunner{block: map[string]chan struct{}{"60u": make(chan struct{})},
		out: map[string][]string{"45uw": {js("45", "plan", "jules-local", "engine.45.installieren", nil)}}}}
	r.seen = func(m string) {
		if marked := record().Undo != nil; marked != strings.HasSuffix(m, "u") {
			t.Errorf("while step %s runs the undo is marked: %v", m, marked)
		}
		if m == "60u" {
			cancel() // the program ends in the middle
		}
	}
	f, u := &FertigStage{Steps: r, Setup: setup}, newLineUpdater()
	if _, err := f.Act(c, gui.ActRueckgaengig, "", u); err != nil || u.st.Undo != "liste" {
		t.Fatalf("the list: %v, undo %q", err, u.st.Undo)
	}
	if _, err := f.Act(c, gui.ActRueckgaengigJa, "", u); !errors.Is(err, context.Canceled) {
		t.Fatalf("cut off: %v", err)
	}
	rec := record()
	for _, v := range [][2]string{{"", "cafe01"}, {"9.9.9+z", "beef02"}} {
		if w, err := Resume(rec, v[0], v[1]); err != nil || w.Undo == nil || w.Page != "" || w.Last {
			t.Errorf("the next start of %q: %+v, %v; want only the undo", v, w, err)
		}
	}
	// That start: page 10 says since when, and the undo runs to its end.
	r2, u2 := &fakeRunner{out: map[string][]string{"45uw": {js("45", "plan", "jules-local", "engine.45.installieren", nil)}}}, newLineUpdater()
	f2 := &FertigStage{Steps: r2, Setup: setup}
	if _, err := f2.Enter(ctx(t), u2); err != nil || !u2.st.UndoOpen || u2.st.UndoSince != formatDate(rec.Undo.Time()) {
		t.Errorf("page 10: %v, open %v, since %q; want %s", err, u2.st.UndoOpen, u2.st.UndoSince, formatDate(rec.Undo.Time()))
	}
	for _, act := range []string{gui.ActRueckgaengig, gui.ActRueckgaengigJa} {
		if _, err := f2.Act(ctx(t), act, "", u2); err != nil {
			t.Fatal(err)
		}
	}
	if u2.st.Undo != "fertig" || u2.st.UndoOpen || record().Undo != nil || record().Consent != nil {
		t.Errorf("finished: undo %q, open %v, record %+v", u2.st.Undo, u2.st.UndoOpen, record())
	}

	// The record cannot be written: nothing is reverted.
	setup, _, _ = undoRecord(t)
	r3, u3 := &fakeRunner{}, newLineUpdater()
	setup.State = func() (string, error) { return "", errors.New("no state folder") }
	if _, err := (&FertigStage{Steps: r3, Setup: setup}).Act(ctx(t), gui.ActRueckgaengigJa, "", u3); err == nil || len(r3.modes()) > 0 {
		t.Errorf("without the mark: %v, ran %v; want an error and no step", err, r3.modes())
	}
	if u3.st.Undo != "" || u3.st.Notes[gui.PageFertig].Key != noteUndoListe {
		t.Errorf("without the mark: undo %q, note %+v", u3.st.Undo, u3.st.Notes[gui.PageFertig])
	}
}

// Everything is reverted, and the record cannot be written at the end: the page says that the undo is not finished, and
// her button works.
func TestUndoWhoseEndIsNotRecorded(t *testing.T) {
	setup, _, record := undoRecord(t)
	path := setup.State
	r := &marksRunner{fakeRunner: &fakeRunner{}, seen: func(m string) {
		if m == "10u" { // the last step
			setup.State = func() (string, error) { return "", errors.New("the disk is full") }
		}
	}}
	u := newLineUpdater()
	if _, err := (&FertigStage{Steps: r, Setup: setup}).Act(ctx(t), gui.ActRueckgaengigJa, "", u); err == nil || u.st.Undo != "" || !u.st.UndoOpen {
		t.Errorf("%v, undo %q, open %v; want an error, and an undo to finish", err, u.st.Undo, u.st.UndoOpen)
	}
	setup.State = path
	if rec := record(); rec.Undo == nil {
		t.Error("the undo's mark is gone")
	}
}

// The list is not there to confirm while it is being made.
func TestUndoListWaitsForItsEnd(t *testing.T) {
	setup, _, _ := undoRecord(t)
	r := &marksRunner{fakeRunner: &fakeRunner{out: map[string][]string{"70uw": {js("70", "plan", "launcher", "engine.45.installieren", nil)}}}}
	u := newLineUpdater()
	r.seen = func(m string) {
		var undo string
		u.Read(func(st *gui.State) { undo = st.Undo })
		if undo != "sucht" {
			t.Errorf("while step %s is asked the page is at %q; want «sucht»", m, undo)
		}
	}
	if _, err := (&FertigStage{Steps: r, Setup: setup}).Act(ctx(t), gui.ActRueckgaengig, "", u); err != nil || u.st.Undo != "liste" {
		t.Errorf("the list: %v, undo %q", err, u.st.Undo)
	}
}
