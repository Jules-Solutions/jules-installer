package motw

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf16"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func zone(lines ...string) []byte {
	s := "[ZoneTransfer]\r\nZoneId=3\r\n"
	for _, l := range lines {
		s += l + "\r\n"
	}
	return []byte(s)
}

func TestParse(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want Hint
	}{
		{"host url", zone("ReferrerUrl=https://jules.solutions/start", "HostUrl=https://auth.jules.solutions/installer/download?c=anna&a=du&n=Anna"),
			Hint{"anna", i18n.Du, "Anna", "HostUrl"}},
		{"referrer only", zone("ReferrerUrl=https://auth.jules.solutions/i/abc?c=muster&a=Sie&n=Peter", "HostUrl=https://github.com/Jules-Solutions/jules-installer/releases/download/v1/Jules-Solutions-Installer.exe"),
			Hint{"muster", i18n.Sie, "Peter", "ReferrerUrl"}},
		{"umlaut and hyphen", zone("HostUrl=https://auth.jules.solutions/d?a=du&n=J%C3%BCrg-Andr%C3%A9"),
			Hint{"", i18n.Du, "Jürg-André", "HostUrl"}},
		{"name only", zone("HostUrl=https://jules.solutions/d?n=Anna%20Lena"), Hint{"", "", "Anna Lena", "HostUrl"}},
		{"bad address dropped", zone("HostUrl=https://jules.solutions/d?a=ihr&n=Anna"), Hint{"", "", "Anna", "HostUrl"}},
		{"bad client dropped", zone("HostUrl=https://jules.solutions/d?c=..%2Fetc&a=du"), Hint{"", i18n.Du, "", "HostUrl"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse(tc.in); got != tc.want {
				t.Errorf("Parse = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The deny side: a hint from anywhere but https://jules.solutions, or a name
// a link could abuse, gives nothing; the page then says "Sie" and no name.
func TestParseRefuses(t *testing.T) {
	for name, in := range map[string][]byte{
		"other site":     zone("HostUrl=https://evil.example/d?a=du&n=Anna"),
		"lookalike":      zone("HostUrl=https://jules.solutions.evil.example/d?a=du&n=Anna"),
		"suffix trick":   zone("HostUrl=https://notjules.solutions/d?a=du&n=Anna"),
		"userinfo trick": zone("HostUrl=https://jules.solutions@evil.example/d?a=du&n=Anna"),
		"plain http":     zone("HostUrl=http://jules.solutions/d?a=du&n=Anna"),
		"no section":     []byte("HostUrl=https://jules.solutions/d?a=du&n=Anna\r\n"),
		"empty":          nil,
		"no params":      zone("HostUrl=https://jules.solutions/download"),
	} {
		if got := Parse(in); !got.Empty() {
			t.Errorf("%s: Parse = %+v, want empty", name, got)
		}
	}
	for _, n := range []string{"Ruf 0900 123 an", "Anna<script>", "Anna.", "-Anna", "Anna ", "A  B", "Anna!", "abcdefghijklmnopqrstuvwxyzabcde"} {
		if nameOK(n) {
			t.Errorf("nameOK(%q) = true", n)
		}
	}
	for _, n := range []string{"Anna", "Anna-Lena", "D'Arcy", "Marie Claire", "Zoë", "Ægir"} {
		if !nameOK(n) {
			t.Errorf("nameOK(%q) = false", n)
		}
	}
}

func TestParseUTF16(t *testing.T) {
	s := string(zone("HostUrl=https://auth.jules.solutions/d?c=anna&a=du&n=Anna"))
	u := utf16.Encode([]rune(s))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	if got := Parse(b); got.Name != "Anna" || got.Address != i18n.Du || got.Client != "anna" {
		t.Errorf("Parse(UTF-16) = %+v", got)
	}
}

// Read on a real file: no stream gives an empty hint; on Windows (NTFS) a
// written Zone.Identifier stream is read back.
func TestRead(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "Jules-Solutions-Installer.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := Read(exe)
	if err != nil || !h.Empty() {
		t.Fatalf("no mark: Read = %+v, %v; want empty, nil", h, err)
	}
	if runtime.GOOS != "windows" {
		return
	}
	if err := os.WriteFile(exe+zoneStream, zone("HostUrl=https://auth.jules.solutions/d?c=anna&a=du&n=Anna"), 0o600); err != nil {
		t.Skipf("this volume has no alternate data streams: %v", err)
	}
	h, err = Read(exe)
	if err != nil || h.Name != "Anna" || h.Address != i18n.Du {
		t.Fatalf("Read = %+v, %v", h, err)
	}
}
