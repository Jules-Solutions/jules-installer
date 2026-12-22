// Package scripts tests the two download scripts the way a user runs them: the text goes into sh or into iex, and the
// release it downloads is a small server of this test.
package scripts

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const base = "https://github.com/Jules-Solutions/jules-installer/releases/latest/download"

// release serves files, and a checksums.txt over them unless files holds one.
func release(t *testing.T, files map[string][]byte) string {
	t.Helper()
	if _, ok := files["checksums.txt"]; !ok {
		var sums strings.Builder
		for name, data := range files {
			fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
		}
		files["checksums.txt"] = []byte(sums.String())
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok || data == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// script is the text of file with the release's address replaced.
func script(t *testing.T, file, url string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), base); n != 1 {
		t.Fatalf("%s names the release %d times", file, n)
	}
	return strings.Replace(string(b), base, url, 1)
}

func exitCode(err error) int {
	var e *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &e):
		return e.ExitCode()
	}
	return -1
}

func wrongSum(name string) []byte { return []byte(strings.Repeat("0", 64) + "  " + name + "\n") }

func tarGz(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	err := errors.Join(
		w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data))}),
		func() error { _, err := w.Write(data); return err }(),
		w.Close(), z.Close())
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestInstallSh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS and Linux")
	}
	file := fmt.Sprintf("jules-setup_9.9.9_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	program := []byte("#!/bin/sh\necho \"it runs\"\nexit 7\n")
	good := tarGz(t, "jules-setup", program)
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		cut   bool // the script itself arrives without its end
		code  int
		says  string
	}{
		{"the right download", map[string][]byte{file: good, "jules-setup_9.9.9_plan9_mips.tar.gz": []byte("x")}, false, 7, "it runs"},
		{"a wrong checksum", map[string][]byte{file: good, "checksums.txt": wrongSum(file)}, false, 1, "does not match its checksum"},
		{"half the download", map[string][]byte{file: good[:len(good)/2], "checksums.txt": fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(good), file)}, false, 1, "does not match its checksum"},
		{"not for this computer", map[string][]byte{"jules-setup_9.9.9_plan9_mips.tar.gz": good}, false, 1, "There is no installer for " + runtime.GOOS + "/" + runtime.GOARCH},
		{"no list", map[string][]byte{"checksums.txt": nil}, false, 1, "The list of the latest release could not be downloaded"},
		{"the list names a file that is not there", map[string][]byte{"checksums.txt": wrongSum(file)}, false, 1, file + " could not be downloaded"},
		{"the program in a folder", map[string][]byte{file: tarGz(t, "other/jules-setup", program)}, false, 1, "holds no jules-setup"},
		{"half the script", map[string][]byte{file: good}, true, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := script(t, "install.sh", release(t, tc.files))
			if tc.cut {
				text = text[:strings.LastIndex(text, `main "$@"`)]
			}
			tmp := t.TempDir()
			cmd := exec.Command("sh")
			cmd.Stdin = strings.NewReader(text)
			cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
			out, err := cmd.CombinedOutput()
			if exitCode(err) != tc.code || !strings.Contains(string(out), tc.says) || strings.Contains(string(out), "it runs") != (tc.code == 7) {
				t.Errorf("exit code %d, want %d and %q:\n%s", exitCode(err), tc.code, tc.says, out)
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Errorf("left in the temporary folder: %v", left)
			}
		})
	}
}

func zipped(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range files {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// installer builds a program that says in the file $JULES_TEST_RAN that it ran, and ends with 7.
func installer(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "main.go"), filepath.Join(dir, "ran.exe")
	code := "package main\n\nimport \"os\"\n\nfunc main() {\n\t_ = os.WriteFile(os.Getenv(\"JULES_TEST_RAN\"), []byte(os.Args[0]), 0o644)\n\tos.Exit(7)\n}\n"
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestInstallPs1(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows")
	}
	const bare = "Jules-Solutions-Installer.exe"
	exe := installer(t)
	file := fmt.Sprintf("jules-setup_9.9.9_windows_%s.zip", runtime.GOARCH)
	good := zipped(t, map[string][]byte{"jules-setup.exe": exe, "README.md": []byte("x")})
	for _, shell := range []string{"powershell", "pwsh"} {
		if _, err := exec.LookPath(shell); err != nil {
			t.Logf("no %s here", shell)
			continue
		}
		for _, tc := range []struct {
			name  string
			files map[string][]byte
			ran   string // the program that must run, "" for none
			says  string
		}{
			{"the zip", map[string][]byte{file: good, "jules-setup_9.9.9_windows_mips.zip": []byte("x")}, "jules-setup.exe", file},
			{"the bare program", map[string][]byte{bare: exe, "jules-setup_9.9.9_linux_amd64.tar.gz": []byte("x")}, bare, bare},
			{"both: the zip", map[string][]byte{file: good, bare: exe}, "jules-setup.exe", file},
			{"a wrong checksum", map[string][]byte{file: good, "checksums.txt": wrongSum(file)}, "", "does not match its checksum"},
			{"a wrong checksum of the bare program", map[string][]byte{bare: exe, "checksums.txt": wrongSum(bare)}, "", "does not match its checksum"},
			{"not for this PC", map[string][]byte{"jules-setup_9.9.9_windows_mips.zip": good}, "", "There is no installer for windows/" + runtime.GOARCH},
			{"no list", map[string][]byte{"checksums.txt": nil}, "", "Error:"},
			{"the program in a folder", map[string][]byte{file: zipped(t, map[string][]byte{"sub/jules-setup.exe": exe})}, "", "holds no jules-setup.exe"},
		} {
			t.Run(shell+", "+tc.name, func(t *testing.T) {
				tmp := t.TempDir()
				text := filepath.Join(tmp, "script.txt")
				if err := os.WriteFile(text, []byte(script(t, "install.ps1", release(t, tc.files))), 0o644); err != nil {
					t.Fatal(err)
				}
				ran := filepath.Join(t.TempDir(), "ran.txt")
				// What the user types, and then: is his window still there, and is anything of the script left in it?
				cmd := exec.Command(shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command",
					"[IO.File]::ReadAllText($env:JULES_TEST_SCRIPT) | iex; \"STILL HERE $LASTEXITCODE\"; "+
						"\"LEFT $((Get-Variable base, dir, file, want, exe -ErrorAction SilentlyContinue).Name) $ErrorActionPreference\"")
				cmd.Env = []string{"JULES_TEST_SCRIPT=" + text, "JULES_TEST_RAN=" + ran, "TEMP=" + tmp, "TMP=" + tmp}
				for _, kv := range os.Environ() {
					switch name, _, _ := strings.Cut(kv, "="); strings.ToUpper(name) {
					case "TEMP", "TMP", "PSMODULEPATH": // PowerShell 7's modules break a 5.1 started below it
					default:
						cmd.Env = append(cmd.Env, kv)
					}
				}
				b, err := cmd.CombinedOutput()
				out := string(b)
				got, _ := os.ReadFile(ran)
				code := "1"
				if tc.ran != "" {
					code = "7"
				}
				if err != nil || !strings.Contains(out, tc.says) || !strings.Contains(out, "STILL HERE "+code) || !strings.Contains(out, "LEFT  Continue") {
					t.Errorf("%v; want %q, the window still there and code %s:\n%s", err, tc.says, code, out)
				}
				if tc.ran == "" && len(got) != 0 || tc.ran != "" && filepath.Base(string(got)) != tc.ran {
					t.Errorf("it ran %q, want %q\n%s", got, tc.ran, out)
				}
				left, _ := filepath.Glob(filepath.Join(tmp, "jules-setup*"))
				if len(left) != 0 {
					t.Errorf("left in the temporary folder: %v", left)
				}
			})
		}
	}
}
