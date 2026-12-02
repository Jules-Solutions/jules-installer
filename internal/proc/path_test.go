package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// recorder is a Runner that only notes the program it was asked to run.
type recorder struct{ bin string }

func (r *recorder) Run(_ context.Context, bin string, _ []string, _ []byte) ([]byte, error) {
	r.bin = bin
	return nil, nil
}

// program writes a runnable file named like the program name stands for.
func program(t *testing.T, dir, name string) string {
	t.Helper()
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	p := filepath.Join(dir, file)
	if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A program installed after the process started is found through the PATH
// as it is now; an absolute bin runs as given.
func TestFreshFindsByCurrentPath(t *testing.T) {
	empty, holds := t.TempDir(), t.TempDir()
	want := program(t, holds, "tool")
	path := strings.Join([]string{empty, holds}, string(os.PathListSeparator))
	r := &recorder{}
	f := Fresh{Runner: r, Path: func() string { return path }}
	if _, err := f.Run(context.Background(), "tool", nil, nil); err != nil {
		t.Fatal(err)
	}
	if r.bin != want {
		t.Errorf("ran %q, want %q", r.bin, want)
	}
	abs := filepath.Join(empty, "elsewhere")
	if _, err := f.Run(context.Background(), abs, nil, nil); err != nil || r.bin != abs {
		t.Errorf("absolute bin: ran %q, err %v; want it as given", r.bin, err)
	}
}

// Not on the PATH, or only in a relative entry (the working directory): not
// found, and nothing runs.
func TestFreshRefuses(t *testing.T) {
	dir := t.TempDir()
	program(t, dir, "tool")
	t.Chdir(dir)
	for name, path := range map[string]string{
		"missing":        t.TempDir(),
		"relative entry": ".",
	} {
		r := &recorder{}
		f := Fresh{Runner: r, Path: func() string { return path }}
		_, err := f.Run(context.Background(), "tool", nil, nil)
		if !errors.Is(err, exec.ErrNotFound) || r.bin != "" {
			t.Errorf("%s: err %v, ran %q; want ErrNotFound and nothing run", name, err, r.bin)
		}
	}
}

// Only https reaches the browser; a file path or another scheme could start
// a program instead.
func TestOpenURLOnlyHTTPS(t *testing.T) {
	var opened []string
	open := func(u string) error { opened = append(opened, u); return nil }
	const ok = "https://auth.example/installer/authorize?state=s&code_challenge=c"
	if err := openWith(ok, open); err != nil || len(opened) != 1 || opened[0] != ok {
		t.Fatalf("https: err %v, opened %q", err, opened)
	}
	for _, bad := range []string{
		"http://auth.example/x",
		"file:///C:/Windows/System32/calc.exe",
		`C:\Windows\System32\calc.exe`,
		"javascript:alert(1)",
		"https:///no-host",
		"https://user:pw@auth.example/",
		"",
	} {
		if err := openWith(bad, open); !errors.Is(err, ErrNotHTTPS) {
			t.Errorf("%q: err %v, want ErrNotHTTPS", bad, err)
		}
	}
	if len(opened) != 1 {
		t.Errorf("opened %q; only the https address may be opened", opened)
	}
}
