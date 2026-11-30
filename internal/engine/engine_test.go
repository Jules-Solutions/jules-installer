package engine

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// The engine's files by name, as jules-setup had them (setup/steps, setup/lib, setup/mcp/ms365). Count is not
// content: each one is asserted.
var wantFiles = []string{
	"steps/00-Preflight.ps1",
	"steps/10-Prepare-Windows.ps1",
	"steps/20-Install-Toolchain.ps1",
	"steps/45-Install-JulesLocal.ps1",
	"steps/50-Set-McpConfig.ps1",
	"steps/80-Enable-Support.ps1", // the support setup, until the gate's machine setup takes it (t32)
	"lib/Common.ps1",
	"lib/JulesLocal.ps1",
	"lib/Preflight.ps1", // step 00's Smart App Control and remote-access readings (t21)
	"lib/Signing.ps1",
	"lib/WtSettings.ps1",
	"mcp/ms365/package.json",
	"mcp/ms365/package-lock.json",
}

func embedded(t *testing.T) (fs.FS, Manifest) {
	t.Helper()
	fsys, m, err := Embedded()
	if err != nil {
		t.Fatalf("Embedded: %v", err)
	}
	return fsys, m
}

func TestEmbeddedHoldsTheEngine(t *testing.T) {
	_, m := embedded(t)
	for _, p := range wantFiles {
		if _, ok := m[p]; !ok {
			t.Errorf("embedded engine lacks %s", p)
		}
	}
	if len(m) != len(wantFiles) {
		t.Errorf("embedded engine has %d files, want exactly %d: %v", len(m), len(wantFiles), m.Paths())
	}
	for _, p := range m.Paths() {
		if strings.HasPrefix(p, "tools/") || strings.HasSuffix(p, ".gitattributes") {
			t.Errorf("%s is embedded; the tests and attributes stay out of the binary", p)
		}
	}
}

// windows/.gitattributes pins the scripts to CRLF in every checkout, so the binary carries jules-setup's bytes on any
// build host. Every line of every embedded script ends in CRLF; step 20 keeps its BOM (5.1 reads it as UTF-8).
func TestEmbeddedScriptsKeepJulesSetupBytes(t *testing.T) {
	fsys, m := embedded(t)
	for _, p := range m.Paths() {
		if !strings.HasSuffix(p, ".ps1") {
			continue
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			t.Fatal(err)
		}
		lf := bytes.Count(b, []byte("\n"))
		crlf := bytes.Count(b, []byte("\r\n"))
		if lf == 0 || crlf != lf {
			t.Errorf("%s: %d line ends, %d of them CRLF; want all CRLF (engine/windows/.gitattributes)", p, lf, crlf)
		}
	}
	b, _ := fs.ReadFile(fsys, "steps/20-Install-Toolchain.ps1")
	if !bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
		t.Errorf("steps/20-Install-Toolchain.ps1 lost its UTF-8 BOM")
	}
}

func TestExtractWritesEveryFileAndVerifies(t *testing.T) {
	fsys, m := embedded(t)
	dir := filepath.Join(t.TempDir(), "engine")
	res, err := Extract(fsys, m, dir)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Written != len(m) || res.Kept != 0 {
		t.Errorf("first Extract: written %d, kept %d; want %d, 0", res.Written, res.Kept, len(m))
	}
	for _, p := range m.Paths() {
		want, _ := fs.ReadFile(fsys, p)
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatalf("%s not written: %v", p, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s on disk differs from the embedded bytes", p)
		}
	}
	if err := Verify(m, dir); err != nil {
		t.Errorf("Verify after Extract: %v", err)
	}
	// The scripts find their library by relative path, as in jules-setup: steps\..\lib\Common.ps1.
	if _, err := os.Stat(filepath.Join(dir, "steps", "..", "lib", "Common.ps1")); err != nil {
		t.Errorf("steps\\..\\lib\\Common.ps1 does not resolve: %v", err)
	}
}

func TestExtractTwiceWritesNothing(t *testing.T) {
	fsys, m := embedded(t)
	dir := t.TempDir()
	if _, err := Extract(fsys, m, dir); err != nil {
		t.Fatal(err)
	}
	res, err := Extract(fsys, m, dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 0 || res.Kept != len(m) {
		t.Errorf("second Extract: written %d, kept %d; want 0, %d", res.Written, res.Kept, len(m))
	}
}

// A file changed on disk is found by Verify, by name, and the next Extract puts the engine's bytes back.
func TestTamperedFileIsFoundAndRewritten(t *testing.T) {
	fsys, m := embedded(t)
	dir := t.TempDir()
	if _, err := Extract(fsys, m, dir); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "lib", "Common.ps1")
	if err := os.WriteFile(victim, []byte("Write-Host 'planted'\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Verify(m, dir)
	if err == nil || !strings.Contains(err.Error(), "lib/Common.ps1 (differs)") {
		t.Fatalf("Verify after tampering: %v; want it to name lib/Common.ps1 (differs)", err)
	}
	res, err := Extract(fsys, m, dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 1 || res.Kept != len(m)-1 {
		t.Errorf("Extract after tampering: written %d, kept %d; want 1, %d", res.Written, res.Kept, len(m)-1)
	}
	if err := Verify(m, dir); err != nil {
		t.Errorf("Verify after the repair: %v", err)
	}
}

func TestVerifyNamesMissingFile(t *testing.T) {
	fsys, m := embedded(t)
	dir := t.TempDir()
	if _, err := Extract(fsys, m, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "steps", "45-Install-JulesLocal.ps1")); err != nil {
		t.Fatal(err)
	}
	err := Verify(m, dir)
	if err == nil || !strings.Contains(err.Error(), "steps/45-Install-JulesLocal.ps1 (missing)") {
		t.Errorf("Verify with a missing step: %v", err)
	}
}

// A write that lands other bytes than the engine's is an error, never a success.
func TestExtractRefusesAWriteThatReadsBackWrong(t *testing.T) {
	fsys, m := embedded(t)
	orig := writeFile
	t.Cleanup(func() { writeFile = orig })
	writeFile = func(name string, data []byte, perm os.FileMode) error {
		return orig(name, append([]byte("# changed on the way\r\n"), data...), perm)
	}
	_, err := Extract(fsys, m, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "reads back as sha256") {
		t.Errorf("Extract with a corrupting write: %v; want a read-back error", err)
	}
}

func TestExtractRefusesManifestPathsOutsideTheDirectory(t *testing.T) {
	fsys := fstest.MapFS{"lib/x.ps1": {Data: []byte("x")}}
	for _, p := range []string{"../escape.ps1", "/abs.ps1", "lib/../../escape.ps1"} {
		m := Manifest{p: hashOf([]byte("x"))}
		if _, err := Extract(fsys, m, t.TempDir()); err == nil || !strings.Contains(err.Error(), "leaves the engine directory") {
			t.Errorf("manifest path %q: %v; want it refused", p, err)
		}
	}
	// permit: the same file under its own name is written
	m := Manifest{"lib/x.ps1": hashOf([]byte("x"))}
	if _, err := Extract(fsys, m, t.TempDir()); err != nil {
		t.Errorf("a plain path was refused: %v", err)
	}
}

func TestVersionDir(t *testing.T) {
	_, m := embedded(t)
	dev, err := VersionDir("dev", m)
	if err != nil || dev != "dev-"+m.Digest()[:12] {
		t.Errorf("VersionDir(dev) = %q, %v; want dev-<12 hex of the digest>", dev, err)
	}
	if empty, _ := VersionDir("", m); empty != dev {
		t.Errorf("VersionDir(\"\") = %q, want %q", empty, dev)
	}
	if v, err := VersionDir("1.0.0", m); err != nil || v != "1.0.0" {
		t.Errorf("VersionDir(1.0.0) = %q, %v", v, err)
	}
	for _, bad := range []string{"../1.0.0", `1.0\..\..`, "a/b", "C:x"} {
		if _, err := VersionDir(bad, m); err == nil {
			t.Errorf("VersionDir(%q) accepted a version that is not a plain directory name", bad)
		}
	}
	// A changed engine changes a development build's directory.
	other := Manifest{}
	for k, v := range m {
		other[k] = v
	}
	other["lib/Common.ps1"] = hashOf([]byte("changed"))
	if d2, _ := VersionDir("dev", other); d2 == dev {
		t.Errorf("a changed engine kept the development directory %s", dev)
	}
}

func TestUserDirIsUnderLocalAppData(t *testing.T) {
	_, m := embedded(t)
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	got, err := UserDir("1.0.0", m)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "JulesSolutions", "installer", "engine", "1.0.0")
	if got != want {
		t.Errorf("UserDir = %s, want %s", got, want)
	}
	t.Setenv("LOCALAPPDATA", "")
	if _, err := UserDir("1.0.0", m); err == nil {
		t.Error("UserDir without LOCALAPPDATA returned a path")
	}
}

func TestLoadRefusesAnEmptyEngine(t *testing.T) {
	if _, err := Load(fstest.MapFS{}); err == nil {
		t.Error("Load of an empty tree returned a manifest")
	}
}
