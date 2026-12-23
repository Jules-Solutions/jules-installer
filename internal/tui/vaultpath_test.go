package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVaultPathFrom(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(home, "Jörg Müller", "V.Life")
	for in, want := range map[string]string{
		abs:                 abs,
		"  " + abs + " ":    abs,
		`"` + abs + `"`:     abs,
		"~/V.Life":          filepath.Join(home, "V.Life"),
		"~":                 home,
		"V.Life":            filepath.Join(home, "V.Life"),
		abs + "/../V2.Life": filepath.Join(home, "Jörg Müller", "V2.Life"),
	} {
		if got, err := vaultPathFrom(in); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", `""`, filepath.Join(home, "file")} {
		if got, err := vaultPathFrom(in); err == nil {
			t.Errorf("%q = %q, want a refusal", in, got)
		}
	}
}
