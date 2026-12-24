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
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const base = "https://github.com/Jules-Solutions/jules-installer/releases/latest/download"

// With stubEnv this test binary is the installer that install.ps1 downloads and starts: "old" is a release without
// --headless, "new" one with it. It writes how it was started into the file stubRan, leaves a process running for
// stubLingers, as a server it starts would, and ends with the code in stubCode.
const (
	stubEnv     = "JULES_TEST_STUB"
	stubRan     = "JULES_TEST_RAN"
	stubCode    = "JULES_TEST_CODE"
	stubLingers = 8 * time.Second
)

func TestMain(m *testing.M) {
	if kind := os.Getenv(stubEnv); kind != "" {
		os.Exit(stub(kind))
	}
	os.Exit(m.Run())
}

func stub(kind string) int {
	f := flag.NewFlagSet("jules-setup", flag.ContinueOnError)
	f.Bool("version", false, "Print version and exit")
	if kind == "new" {
		f.Bool("headless", false, "The terminal installer instead of the window")
	}
	if err := f.Parse(os.Args[1:]); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	exe, _ := os.Executable()
	beside, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), "*"))
	ran := fmt.Sprintf("%s %q\n%s", filepath.Base(exe), os.Args[1:], strings.Join(beside, "\n"))
	if err := os.WriteFile(os.Getenv(stubRan), []byte(ran), 0o600); err != nil {
		return 90
	}
	if err := exec.Command("ping", "-n", strconv.Itoa(int(stubLingers/time.Second)+1), "127.0.0.1").Start(); err != nil {
		return 91
	}
	code, _ := strconv.Atoi(os.Getenv(stubCode))
	return code
}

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
		data := files[strings.TrimPrefix(r.URL.Path, "/")]
		if data == nil {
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

// ghOnPath is a folder with a GitHub CLI that nobody is signed in to, and a function that says whether it was started.
// The scripts must work on such a computer, so they leave it alone.
func ghOnPath(t *testing.T) (dir string, asked func() bool) {
	t.Helper()
	dir = t.TempDir()
	mark := filepath.Join(dir, "asked")
	name, text := "gh", "#!/bin/sh\n: > '"+mark+"'\necho 'no oauth token' >&2\nexit 1\n"
	if runtime.GOOS == "windows" {
		name, text = "gh.cmd", "@echo off\r\ntype nul > \""+mark+"\"\r\necho no oauth token 1>&2\r\nexit /b 1\r\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, func() bool { _, err := os.Stat(mark); return err == nil }
}

// environ is this process's environment with set in place of what it holds under the same names, and without
// PSModulePath: Windows PowerShell 5.1 cannot load its own modules with PowerShell 7's value.
func environ(set map[string]string) (env []string) {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := set[strings.ToUpper(name)]; !ok && !strings.EqualFold(name, "PSModulePath") {
			env = append(env, kv)
		}
	}
	for name, value := range set {
		env = append(env, name+"="+value)
	}
	return env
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
			gh, asked := ghOnPath(t)
			cmd := exec.Command("sh")
			cmd.Stdin = strings.NewReader(text)
			cmd.Env = environ(map[string]string{"TMPDIR": tmp, "PATH": gh + string(os.PathListSeparator) + os.Getenv("PATH")})
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil {
				t.Fatal(err)
			}
			if code := cmd.ProcessState.ExitCode(); code != tc.code || !strings.Contains(string(out), tc.says) || strings.Contains(string(out), "it runs") != (tc.code == 7) {
				t.Errorf("exit code %d, want %d and %q:\n%s", code, tc.code, tc.says, out)
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Errorf("left in the temporary folder: %v", left)
			}
			if asked() {
				t.Error("the script started the GitHub CLI")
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

// shells are the PowerShells of this PC.
func shells(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{"5.1": filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		out["7"] = pwsh
	} else {
		t.Logf("pwsh not found: PowerShell 7 not checked here (%v)", err)
	}
	return out
}

// started is one run of install.ps1.
type started struct {
	out  string
	code int
	took time.Duration
	ran  string // the program that ran and its arguments, "" for none
}

// start runs install.ps1 against a release of files. The program in it is the stub of kind, which ends with code. args
// get the script's path in $env:SCRIPT, and stdin is what the user types.
func start(t *testing.T, shell, stdin, kind string, code int, files map[string][]byte, args ...string) started {
	t.Helper()
	tmp, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran.txt")
	path := filepath.Join(t.TempDir(), "install.ps1")
	// What an earlier download left: it must not lie beside the program that starts now.
	earlier := filepath.Join(tmp, "jules-setup")
	err := errors.Join(
		os.WriteFile(path, []byte(script(t, "install.ps1", release(t, files))), 0o600),
		os.Mkdir(earlier, 0o700),
		os.WriteFile(filepath.Join(earlier, "earlier.txt"), nil, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	gh, asked := ghOnPath(t)
	cmd := exec.Command(shell, append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"}, args...)...)
	for i, a := range cmd.Args {
		if a == "SCRIPT" {
			cmd.Args[i] = path
		}
	}
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = environ(map[string]string{"SCRIPT": path, "TEMP": tmp, "TMP": tmp, "PATH": gh + ";" + os.Getenv("PATH"),
		stubEnv: kind, stubRan: ran, stubCode: strconv.Itoa(code)})
	begin := time.Now()
	out, err := cmd.CombinedOutput()
	took := time.Since(begin)
	if cmd.ProcessState == nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ran)
	how, beside, _ := strings.Cut(string(b), "\n")
	if strings.Contains(beside, "earlier.txt") {
		t.Errorf("the program was started in the folder of an earlier download:\n%s", beside)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "jules-setup-*")); len(left) != 0 {
		t.Errorf("left in the temporary folder: %v", left)
	}
	if asked() {
		t.Error("the script started the GitHub CLI")
	}
	return started{string(out), cmd.ProcessState.ExitCode(), took, how}
}

const bare = "Jules-Solutions-Installer.exe"

// thisProgram is the stub, as a file and as the release's zip.
func thisProgram(t *testing.T) (exe, archive []byte, zipName string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("Windows")
	}
	exe, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return exe, zipped(t, map[string][]byte{"jules-setup.exe": exe, "README.md": []byte("x")}),
		fmt.Sprintf("jules-setup_9.9.9_windows_%s.zip", runtime.GOARCH)
}

// The public line, typed at a prompt: which file it takes, how it starts it, and that a failure leaves the window open
// with the message in it and nothing of the script behind.
func TestInstallPs1AtAPrompt(t *testing.T) {
	exe, good, file := thisProgram(t)
	const terminal = `["--headless"]`
	for name, shell := range shells(t) {
		for _, tc := range []struct {
			name  string
			files map[string][]byte
			kind  string
			ran   string // "" for none
			says  string
		}{
			{"the zip", map[string][]byte{file: good, "jules-setup_9.9.9_windows_mips.zip": []byte("x")}, "new", "jules-setup.exe " + terminal, file},
			{"a zip without --headless", map[string][]byte{file: good}, "old", "jules-setup.exe []", file},
			{"the bare program", map[string][]byte{bare: exe, "jules-setup_9.9.9_linux_amd64.tar.gz": []byte("x")}, "new", bare + " " + terminal, bare},
			{"both: the zip", map[string][]byte{file: good, bare: exe}, "new", "jules-setup.exe " + terminal, file},
			{"a wrong checksum", map[string][]byte{file: good, "checksums.txt": wrongSum(file)}, "new", "", "does not match its checksum"},
			{"a wrong checksum of the bare program", map[string][]byte{bare: exe, "checksums.txt": wrongSum(bare)}, "new", "", "does not match its checksum"},
			{"not for this PC", map[string][]byte{"jules-setup_9.9.9_windows_mips.zip": good}, "new", "", "There is no installer for windows/" + runtime.GOARCH},
			{"no list", map[string][]byte{"checksums.txt": nil}, "new", "", "Error:"},
			{"the program in a folder", map[string][]byte{file: zipped(t, map[string][]byte{"sub/jules-setup.exe": exe})}, "new", "", "holds no jules-setup.exe"},
		} {
			t.Run(name+", "+tc.name, func(t *testing.T) {
				// -Command - takes its input line by line, as a prompt does.
				typed := "[IO.File]::ReadAllText($env:SCRIPT) | iex\n" +
					"Write-Host \"STILL HERE, LEFT $((Get-Variable base, dir, file, want, exe, start, failed -ErrorAction SilentlyContinue).Name) $ErrorActionPreference\"\n"
				r := start(t, shell, typed, tc.kind, 7, tc.files, "-Command", "-")
				says := []string{tc.says, "STILL HERE, LEFT  Continue", "jules-setup was not started."}
				if tc.ran != "" {
					says[2] = "ended with exit code 7"
				}
				for _, s := range says {
					if !strings.Contains(r.out, s) {
						t.Errorf("it does not say %q", s)
					}
				}
				if r.ran != tc.ran {
					t.Errorf("it ran %q, want %q", r.ran, tc.ran)
				}
				if r.took >= stubLingers-time.Second {
					t.Errorf("it took %v: the script waited for what the installer left running", r.took)
				}
				if t.Failed() {
					t.Log(r.out)
				}
			})
		}
	}
}

// Nobody is watching: the script ends with a code that says how it went.
func TestInstallPs1Unattended(t *testing.T) {
	_, good, file := thisProgram(t)
	for name, shell := range shells(t) {
		for _, tc := range []struct {
			name             string
			files            map[string][]byte
			installer        int
			ofLine, ofScript int // the code of powershell -Command "irm ... | iex", and of the script as a file
		}{
			{"all is well", map[string][]byte{file: good}, 0, 0, 0},
			{"the installer fails", map[string][]byte{file: good}, 7, 1, 7},
			{"the download fails", map[string][]byte{file: good, "checksums.txt": wrongSum(file)}, 0, 1, 1},
		} {
			t.Run(name+", "+tc.name, func(t *testing.T) {
				if r := start(t, shell, "", "new", tc.installer, tc.files, "-Command", "[IO.File]::ReadAllText($env:SCRIPT) | iex"); r.code != tc.ofLine {
					t.Errorf("the line ended with %d, want %d:\n%s", r.code, tc.ofLine, r.out)
				}
				if r := start(t, shell, "", "new", tc.installer, tc.files, "-File", "SCRIPT"); r.code != tc.ofScript {
					t.Errorf("the file ended with %d, want %d:\n%s", r.code, tc.ofScript, r.out)
				}
			})
		}
	}
}

// install.ps1 reads in the program's help whether it knows --headless. Without that word the public line would open the
// window. So the real program's help has to name it in the form the script looks for.
func TestTheProgramsHelpNamesHeadless(t *testing.T) {
	b, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`ReadAllText\(\$help\) -match '([^']+)'`).FindSubmatch(b)
	if m == nil {
		t.Fatal("install.ps1 does not read the help any more")
	}
	cmd := exec.Command("go", "run", "../cmd/jules-setup", "--help")
	var help bytes.Buffer
	cmd.Stderr = &help // where the script reads it
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v\n%s", err, &help)
	}
	if !regexp.MustCompile(string(m[1])).Match(help.Bytes()) {
		t.Errorf("no %s in the program's help:\n%s", m[1], &help)
	}
}
