package pemanifest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The objects tools/winres wrote for the window (cmd/gi-preview) carry the manifest byte for byte.
func TestReadsTheManifestOfAWinresObject(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "build", "windows", "jules-installer.exe.manifest"))
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		got, err := Read(filepath.Join("..", "..", "cmd", "gi-preview", "rsrc_windows_"+arch+".syso"))
		if err != nil {
			t.Fatalf("%s: %v", arch, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: the object's manifest (%d bytes) is not build/windows/jules-installer.exe.manifest (%d bytes)", arch, len(got), len(want))
		}
	}
}

func TestDirectoryWithoutAManifest(t *testing.T) {
	// one type entry, RT_ICON (3), pointing at a subdirectory: no RT_MANIFEST
	rsrc := make([]byte, 32)
	rsrc[14] = 1                  // one ID entry
	rsrc[16] = 3                  // its type: RT_ICON
	rsrc[20], rsrc[23] = 24, 0x80 // its subdirectory at 24
	if _, err := manifest(rsrc, 0); !errors.Is(err, ErrNoManifest) {
		t.Fatalf("got %v, want ErrNoManifest", err)
	}
}

func TestOutOfRangeOffsetsAreRefused(t *testing.T) {
	rsrc := make([]byte, 24)
	rsrc[14] = 1                                    // one ID entry
	rsrc[16] = rtManifest                           // RT_MANIFEST
	rsrc[20], rsrc[21], rsrc[23] = 0xff, 0xff, 0x80 // a subdirectory far outside the section
	if _, err := manifest(rsrc, 0); err == nil || errors.Is(err, ErrNoManifest) {
		t.Fatalf("got %v, want an out-of-range error", err)
	}
}

func TestNotAPEFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.exe")
	if err := os.WriteFile(p, []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(p); err == nil {
		t.Fatal("a file that is not PE was read")
	}
}
