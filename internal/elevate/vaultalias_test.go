package elevate

import (
	"context"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// fakeFS is a Windows-like file system in memory: keys are clean paths, lower case.
type fakeFS struct {
	dirs      map[string]bool
	junctions map[string]string
}

func newFakeFS(dirs ...string) *fakeFS {
	f := &fakeFS{dirs: map[string]bool{}, junctions: map[string]string{}}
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
func (f *fakeFS) Mkdir(p string) error           { f.dirs[strings.ToLower(p)] = true; return nil }
func (f *fakeFS) MakeJunction(l, t string) error { f.junctions[strings.ToLower(l)] = t; return nil }
func (f *fakeFS) RemoveDir(p string) error {
	k := strings.ToLower(p)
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
	// undo never removes a plain folder at the link
	if err := RemoveVaultAlias(plain, `C:\Users\altname\Vault`, nil); err == nil {
		t.Error("undo removes a plain folder")
	}
}
