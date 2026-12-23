package winenv

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// notAStart are the names of os/exec that start nothing. Every other one counts as a start.
var notAStart = []string{"ExitError", "Error", "ErrNotFound", "ErrDot", "ErrWaitDelay", "LookPath"}

// startNames are the functions of os, syscall and golang.org/x/sys/windows that start a program, and what a call into
// one of Windows' libraries for it is named.
var startNames = regexp.MustCompile(`^(StartProcess|ForkExec|Exec|CreateProcess\w*|ShellExecute\w*|WinExec)$`)

// programStarts lists what a Go file starts programs with, as "package.Name in function". It goes by the import and not
// by the name the file gives it. src is as parser.ParseFile takes it: nil reads the file.
func programStarts(t *testing.T, name string, src any) (found []string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := map[string]string{} // the name in this file: the import path
	for _, i := range file.Imports {
		p := strings.Trim(i.Path.Value, `"`)
		local := p[strings.LastIndex(p, "/")+1:]
		if i.Name != nil {
			local = i.Name.Name
		}
		pkgs[local] = p
		if strings.HasSuffix(p, "/internal/proc") {
			found = append(found, "the import of internal/proc") // its programs inherit the environment
		}
		if local == "." {
			found = append(found, "a dot import of "+p)
		}
	}
	for _, d := range file.Decls {
		in := "no function"
		if f, ok := d.(*ast.FuncDecl); ok {
			in = f.Name.Name
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if s := strings.Trim(n.Value, "\"`"); n.Kind == token.STRING && startNames.MatchString(s) {
					found = append(found, "the library's "+s+" in "+in)
				}
			case *ast.SelectorExpr:
				x, ok := n.X.(*ast.Ident)
				if !ok {
					return true
				}
				switch p := pkgs[x.Name]; p {
				case "os/exec":
					if !slices.Contains(notAStart, n.Sel.Name) {
						found = append(found, "exec."+n.Sel.Name+" in "+in)
					}
				case "os", "syscall", "golang.org/x/sys/windows":
					if startNames.MatchString(n.Sel.Name) {
						found = append(found, p[strings.LastIndex(p, "/")+1:]+"."+n.Sel.Name+" in "+in)
					}
				}
			}
			return true
		})
	}
	return found
}

// What runs with administrator rights starts its programs through Command. The starts that do not are known here, each
// with its reason; a new one belongs into Command, or into this list with a reason.
func TestTheElevatedPackagesStartProgramsThroughCommand(t *testing.T) {
	for dir, want := range map[string][]string{
		".":          {"exec.Cmd in Command", "exec.CommandContext in Command"},
		"../support": nil,
		// the helper in her session, with her own rights and her own environment
		"../gate": {"windows.CreateProcessAsUser in EnsureHelper"},
		// the engine's steps, with Build's environment; the administrator prompt itself, started by her window
		"../elevate": {"exec.CommandContext in Exec", "the library's ShellExecuteExW in no function"},
	} {
		names, err := filepath.Glob(filepath.Join(filepath.FromSlash(dir), "*.go"))
		if err != nil || len(names) == 0 {
			t.Fatalf("no files in %s: %v", dir, err)
		}
		var got []string
		for _, n := range names {
			if !strings.HasSuffix(n, "_test.go") {
				got = append(got, programStarts(t, n, nil)...)
			}
		}
		slices.Sort(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s starts programs with %q, known are %q", dir, got, want)
		}
	}
}

// The search sees a start however it is written.
func TestProgramStarts(t *testing.T) {
	for src, want := range map[string]string{
		`import "os/exec"; func f() { exec.Command("a") }`:                                        "exec.Command in f",
		`import run "os/exec"; func f() { run.CommandContext(nil, "a") }`:                         "exec.CommandContext in f",
		`import "os/exec"; func f() { _ = &exec.Cmd{Path: "a"} }`:                                 "exec.Cmd in f",
		`import . "os/exec"; func f() { Command("a") }`:                                           "a dot import of os/exec",
		`import "github.com/x/y/internal/proc"; func f() { proc.Command(nil, "a") }`:              "the import of internal/proc",
		`import "os"; func f() { os.StartProcess("a", nil, nil) }`:                                "os.StartProcess in f",
		`import "syscall"; func f() { syscall.StartProcess("a", nil, nil) }`:                      "syscall.StartProcess in f",
		`import w "golang.org/x/sys/windows"; var f = w.CreateProcess`:                            "windows.CreateProcess in no function",
		`import w "golang.org/x/sys/windows"; var f = w.NewLazySystemDLL("a").NewProc("WinExec")`: "the library's WinExec in no function",
		`import "os/exec"; func f(err error) bool { _, ok := err.(*exec.ExitError); return ok }`:  "",
		`import "os"; func f() { os.Exit(1) }`:                                                    "",
	} {
		if got := strings.Join(programStarts(t, "x.go", "package x; "+src), "; "); got != want {
			t.Errorf("%s\n got %q\nwant %q", src, got, want)
		}
	}
}
