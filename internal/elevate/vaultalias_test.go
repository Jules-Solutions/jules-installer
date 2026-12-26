package elevate

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// fakeFS is a Windows-like file system in memory: keys are clean paths, lower case. It writes only below folders that
// are held, and removes none that is.
type fakeFS struct {
	dirs      map[string]bool
	hers      string // a folder that not administrators alone may change
	junctions map[string]string
	held      map[string]bool
}

func newFakeFS(dirs ...string) *fakeFS {
	f := &fakeFS{dirs: map[string]bool{}, junctions: map[string]string{}, held: map[string]bool{}}
	for _, d := range dirs {
		f.dirs[strings.ToLower(d)] = true
	}
	return f
}

func (f *fakeFS) Stat(p string) (bool, bool, bool, error) {
	k := strings.ToLower(p)
	if _, ok := f.junctions[k]; ok {
		return true, true, true, nil
	}
	return f.dirs[k], f.dirs[k], false, nil
}
func (f *fakeFS) JunctionTarget(p string) (string, error) {
	return f.junctions[strings.ToLower(p)], nil
}
func (f *fakeFS) Hold(p string) (func(), error) {
	k := strings.ToLower(p)
	if _, link := f.junctions[k]; link || !f.dirs[k] || k == strings.ToLower(f.hers) {
		return nil, fmt.Errorf("%s is not a plain folder of the administrators", p)
	}
	f.held[k] = true
	return func() { delete(f.held, k) }, nil
}

// notHeld names a folder above p that could be moved now.
func (f *fakeFS) notHeld(p string) error {
	for q := strings.ToLower(parentWin(p)); len(q) > 3; q = parentWin(q) {
		if !f.held[q] {
			return fmt.Errorf("%s is changed, and nobody holds %s", p, q)
		}
	}
	return nil
}

func (f *fakeFS) Mkdir(p string) error {
	f.dirs[strings.ToLower(p)] = true
	return f.notHeld(p)
}
func (f *fakeFS) MakeJunction(l, t string) error {
	f.junctions[strings.ToLower(l)] = t
	return f.notHeld(l)
}
func (f *fakeFS) RemoveDir(p string) error {
	k := strings.ToLower(p)
	if err := f.notHeld(p); err != nil {
		return err
	}
	if f.held[k] {
		return fmt.Errorf("%s is held", p)
	}
	delete(f.junctions, k)
	delete(f.dirs, k)
	return nil
}

func aliasArgs() map[string]string {
	return map[string]string{"link": `C:\Users\altname\Vault`, "target": `C:\Users\anna\Vault`}
}

func TestVaultAliasCreatesTheJunctionAndRecordsWhatItCreated(t *testing.T) {
	fs := newFakeFS(`C:\Users`, `C:\Users\anna`, `C:\Users\anna\Vault`, `C:\Users\anna\Vault\.git`)
	var lines []engine.Line
	err := VaultAlias{FS: fs}.Run(context.Background(), aliasArgs(), testContext(), func(l engine.Line) { lines = append(lines, l) })
	if err != nil {
		t.Fatal(err)
	}
	if got := fs.junctions[strings.ToLower(`C:\Users\altname\Vault`)]; got != `C:\Users\anna\Vault` {
		t.Fatalf("junction points to %q", got)
	}
	if len(lines) != 1 || lines[0].Kind != "change" || lines[0].Undo == "" || lines[0].Args["created"] != `C:\Users\altname` {
		t.Fatalf("change line: %+v", lines)
	}
	// a second run finds it in place and changes nothing
	lines = nil
	if err := (VaultAlias{FS: fs}).Run(context.Background(), aliasArgs(), testContext(), func(l engine.Line) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Kind != "check" {
		t.Fatalf("second run: %+v", lines)
	}
	// undo: the junction, then the folder it created
	if err := RemoveVaultAlias(fs, `C:\Users\altname\Vault`, []string{`C:\Users\altname`}); err != nil {
		t.Fatal(err)
	}
	if len(fs.junctions) != 0 || fs.dirs[strings.ToLower(`C:\Users\altname`)] || !fs.dirs[strings.ToLower(`C:\Users\anna\Vault`)] {
		t.Fatalf("after undo: junctions %v, dirs %v", fs.junctions, fs.dirs)
	}
	if len(fs.held) != 0 {
		t.Errorf("still held: %v", fs.held)
	}
}

// Folders above the link: some are there and stay, the others are made, and an undo takes away what was made.
func TestVaultAliasBelowSeveralFolders(t *testing.T) {
	fs := newFakeFS(`C:\Users`, `C:\Users\altname`, `C:\Users\anna`, `C:\Users\anna\Vault`, `C:\Users\anna\Vault\.git`)
	args := map[string]string{"link": `C:\Users\altname\a\b\Vault`, "target": `C:\Users\anna\Vault`}
	created := ""
	if err := (VaultAlias{FS: fs}).Run(context.Background(), args, testContext(), func(l engine.Line) { created = l.Args["created"] }); err != nil {
		t.Fatal(err)
	}
	if want := `C:\Users\altname\a;C:\Users\altname\a\b`; created != want {
		t.Fatalf("created %q, want %q", created, want)
	}
	if err := RemoveVaultAlias(fs, args["link"], strings.Split(created, ";")); err != nil {
		t.Fatal(err)
	}
	if len(fs.junctions) != 0 || fs.dirs[`c:\users\altname\a`] || !fs.dirs[`c:\users\altname`] || len(fs.held) != 0 {
		t.Fatalf("after undo: junctions %v, dirs %v, held %v", fs.junctions, fs.dirs, fs.held)
	}
}

func TestVaultAliasRefusesWhatIsInTheWay(t *testing.T) {
	base := []string{`C:\Users`, `C:\Users\anna`, `C:\Users\anna\Vault`, `C:\Users\anna\Vault\.git`}
	run := func(fs *fakeFS) error {
		return VaultAlias{FS: fs}.Run(context.Background(), aliasArgs(), testContext(), func(engine.Line) {})
	}
	plain := newFakeFS(append(base, `C:\Users\altname`, `C:\Users\altname\Vault`)...)
	if err := run(plain); err == nil {
		t.Error("an existing plain folder at the link is replaced")
	}
	elsewhere := newFakeFS(append(base, `C:\Users\altname`)...)
	elsewhere.junctions[strings.ToLower(`C:\Users\altname\Vault`)] = `C:\Windows`
	if err := run(elsewhere); err == nil {
		t.Error("an existing junction that points elsewhere is accepted")
	}
	linkAbove := newFakeFS(base...)
	linkAbove.junctions[strings.ToLower(`C:\Users\altname`)] = `C:\Windows`
	if err := run(linkAbove); err == nil || len(linkAbove.junctions) != 1 {
		t.Errorf("a link above the link is accepted (%v): %v", err, linkAbove.junctions)
	}
	for _, p := range []string{`C:\Users`, `C:\Users\altname`, `C:\Users\altname\a`} {
		hers := newFakeFS(append(base, `C:\Users\altname`, `C:\Users\altname\a`)...)
		hers.hers = p
		n := len(hers.dirs)
		err := VaultAlias{FS: hers}.Run(context.Background(), map[string]string{"link": `C:\Users\altname\a\b\Vault`, "target": `C:\Users\anna\Vault`}, testContext(), func(engine.Line) {})
		if err == nil || len(hers.dirs) != n || len(hers.junctions) != 0 || len(hers.held) != 0 {
			t.Errorf("%s is hers: %v; folders %v, links %v, held %v", p, err, hers.dirs, hers.junctions, hers.held)
		}
	}
	noProfiles := newFakeFS(base[1:]...)
	if err := run(noProfiles); err == nil || noProfiles.dirs[`c:\users`] {
		t.Errorf("the profiles folder is made (%v)", err)
	}
	noGit := newFakeFS(`C:\Users`, `C:\Users\anna`, `C:\Users\anna\Vault`)
	if err := run(noGit); err == nil {
		t.Error("a target without a git repository is accepted")
	}
	noTarget := newFakeFS(`C:\Users`, `C:\Users\anna`)
	if err := run(noTarget); err == nil {
		t.Error("a missing target is accepted")
	}
	linkedTarget := newFakeFS(`C:\Users`, `C:\Users\anna`, `C:\Users\anna\Vault\.git`)
	linkedTarget.junctions[strings.ToLower(`C:\Users\anna\Vault`)] = `C:\Windows`
	if err := run(linkedTarget); err == nil {
		t.Error("a target that is itself a link is accepted")
	}
	// undo works only below folders of the administrators, too
	made := newFakeFS(append(base, `C:\Users\altname`)...)
	made.junctions[`c:\users\altname\vault`], made.hers = `C:\Users\anna\Vault`, `C:\Users\altname`
	if err := RemoveVaultAlias(made, `C:\Users\altname\Vault`, []string{`C:\Users\altname`}); err == nil || len(made.junctions) != 1 {
		t.Errorf("undo in a folder of hers: %v; links %v", err, made.junctions)
	}
	// undo never removes a plain folder at the link
	if err := RemoveVaultAlias(plain, `C:\Users\altname\Vault`, nil); err == nil {
		t.Error("undo removes a plain folder")
	}
}
