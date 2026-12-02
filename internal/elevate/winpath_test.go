package elevate

import "testing"

func TestCleanWinPath(t *testing.T) {
	for in, want := range map[string]string{
		`c:\Users\anna`:   `C:\Users\anna`,
		`C:/Users/anna/`:  `C:\Users\anna`,
		`C:\`:             `C:\`,
		`D:\Data\x y\z.1`: `D:\Data\x y\z.1`,
	} {
		got, err := cleanWinPath(in)
		if err != nil || got != want {
			t.Errorf("cleanWinPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{``, `Users\anna`, `\Users\anna`, `\\server\share\x`, `\\?\C:\x`, `C:\a\..\b`, `C:\a\.\b`,
		`C:\a\\b`, `C:\a\b.`, `C:\a\b `, `C:\a\b:c`, `C:\a\"b`, `C:\a\b|c`, "C:\\a\\b\x01"} {
		if got, err := cleanWinPath(in); err == nil {
			t.Errorf("cleanWinPath(%q) = %q, accepted", in, got)
		}
	}
}

func TestStrictlyUnderAndFirstBelow(t *testing.T) {
	if !strictlyUnder(`C:\Users`, `C:\users\anna\x`) || strictlyUnder(`C:\Users`, `C:\Users`) || strictlyUnder(`C:\Users`, `C:\UsersX\a`) {
		t.Fatal("strictlyUnder")
	}
	if got := firstBelow(`C:\Users`, `C:\Users\anna\x\y`); got != `C:\Users\anna` {
		t.Fatalf("firstBelow = %q", got)
	}
}
