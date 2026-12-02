package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/stages"
)

func exeFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "Jules-Solutions-Installer.exe")
	if err := os.WriteFile(p, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// The window gets page 2's sign-in, page 5a's key store fed from it, the
// clipboard the paste clears, and the honest Next for pages not built yet.
// Without a mark on the download it starts in Sie with no name.
func TestWindowConfigWiring(t *testing.T) {
	cfg, err := windowConfig(exeFile(t), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.State.Address != i18n.Sie || cfg.State.Name != "" {
		t.Errorf("no mark: address %q, name %q; want sie and no name", cfg.State.Address, cfg.State.Name)
	}
	d, ok := cfg.Driver.(*stages.Driver)
	if !ok || d.SignIn == nil || d.Key == nil {
		t.Fatalf("driver %T: want *stages.Driver with the sign-in and the key stage", cfg.Driver)
	}
	if _, ok := d.Next.(stages.Unbuilt); !ok {
		t.Errorf("Next %T, want stages.Unbuilt", d.Next)
	}
	if cfg.Clipboard == nil || d.SignIn.Clipboard != cfg.Clipboard {
		t.Error("the sign-in does not clear the window's clipboard")
	}
	if p, ok := d.SignIn.Profiles.(*downloads.Client); !ok || p.APIURL != apiURL {
		t.Errorf("profiles %#v, want jules-api at %s", d.SignIn.Profiles, apiURL)
	}
	op, ok := d.Key.Store.(*keystore.OnePassword)
	if !ok || op.Bin != opBin {
		t.Fatalf("store %T, want 1Password's op", d.Key.Store)
	}
	if _, ok := op.Run.(proc.Fresh); !ok {
		t.Errorf("op runs through %T, want proc.Fresh (5a installs op while the program runs)", op.Run)
	}
	if d.Key.Key == nil || d.Key.Forget == nil {
		t.Error("the key stage does not get the key from the sign-in")
	}
}

// Her name and form of address come from the download's mark (flow.md
// page 1). Windows only: the mark is an NTFS stream.
func TestWindowConfigReadsTheMark(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Mark of the Web is an NTFS alternate data stream")
	}
	exe := exeFile(t)
	zone := "[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://auth.jules.solutions/installer/download?c=beispiel&a=du&n=Anna\r\n"
	if err := os.WriteFile(exe+":Zone.Identifier", []byte(zone), 0o644); err != nil {
		t.Skipf("no alternate data streams here: %v", err)
	}
	cfg, err := windowConfig(exe, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.State.Address != i18n.Du || cfg.State.Name != "Anna" {
		t.Errorf("address %q, name %q; want du and Anna from the mark", cfg.State.Address, cfg.State.Name)
	}
}
