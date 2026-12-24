package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/pemanifest"
)

// The shipped program runs as her: its manifest says asInvoker, so Windows never
// elevates it for its name (hub section 4.3); the one elevation is t25's runas.
// The objects tools/winres wrote here must carry build/windows/jules-installer.exe.manifest
// byte for byte, for every Windows architecture the release builds (.goreleaser.yml).
func TestObjectsCarryTheManifest(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "build", "windows", "jules-installer.exe.manifest"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(want), `level="asInvoker"`) {
		t.Fatal("build/windows/jules-installer.exe.manifest has no asInvoker execution level")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		got, err := pemanifest.Read("rsrc_windows_" + arch + ".syso")
		if err != nil {
			t.Fatalf("%s: %v (regenerate: go run ./tools/winres -manifest build/windows/jules-installer.exe.manifest cmd/jules-setup)", arch, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: rsrc_windows_%s.syso is stale; regenerate it with tools/winres", arch, arch)
		}
	}
}

// What Windows reads: this test binary is package main linked with the same
// objects, so its own RT_MANIFEST is the shipped program's.
func TestTheLinkedProgramRunsAsInvoker(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the manifest is read from a Windows program")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m, err := pemanifest.Read(exe)
	if err != nil {
		t.Fatalf("the linked program: %v", err)
	}
	if !strings.Contains(string(m), `level="asInvoker"`) || strings.Contains(string(m), "requireAdministrator") {
		t.Fatalf("the linked program's manifest does not say asInvoker:\n%s", m)
	}
	// The manifest stays strict: it asks Windows for nothing the program does not need.
	if strings.Contains(string(m), "dependentAssembly") {
		t.Errorf("the linked program's manifest asks for another assembly:\n%s", m)
	}
}
