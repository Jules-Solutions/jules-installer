package dllpath

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// byName are the programs this one starts by their bare names. Go finds each in the PATH and starts the file it found, by
// its full path; it refuses one from the current folder, and so do the programs that these start (dllpath_windows.go). A new
// name belongs here only if the PATH is the right place to find it; one of Windows' own goes by its full path.
var byName = []string{"claude", "cmd", "docker", "git", "node", "open", "osascript", "pnpm", "ssh", "uv"}

func TestProgramsStartedByName(t *testing.T) {
	// The argument that names the program, by the function that starts it or looks for it.
	at := map[string]int{"exec.Command": 0, "exec.CommandContext": 1, "exec.LookPath": 0, "proc.Command": 1, "proc.LookPath": 0}
	var found []string
	root := filepath.Join("..", "..")
	for _, top := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				i, ok := at[pkg.Name+"."+sel.Sel.Name]
				if !ok || i >= len(call.Args) {
					return true
				}
				if lit, ok := call.Args[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if name, err := strconv.Unquote(lit.Value); err == nil && !strings.ContainsAny(name, `/\`) {
						found = append(found, strings.TrimSuffix(name, ".exe"))
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(found)
	if found = slices.Compact(found); !slices.Equal(found, byName) {
		t.Errorf("the program starts %q by their bare names, known are %q", found, byName)
	}
}

// The engine's scripts start a program by the path they found it at. PowerShell never takes one from the current folder;
// icacls.exe is the one bare name, in the administrator phase, whose PATH begins with System32.
func TestTheEngineStartsProgramsByPath(t *testing.T) {
	bare := regexp.MustCompile(`(?m)(?:Invoke-Native(?:Live)?|&)[ \t]+['"]?([A-Za-z][\w.-]*)|^[ \t]*(?:\$\w+[ \t]*=[ \t]*)?((?:git|gh|npm|npx|node|winget|op|claude|uv|msiexec|powershell|pwsh|cmd|icacls|reg|sc)(?:\.exe)?)\s`)
	var found []string
	files := 0
	for _, dir := range []string{"lib", "steps"} {
		names, err := filepath.Glob(filepath.Join("..", "..", "engine", "windows", dir, "*.ps1"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			b, err := os.ReadFile(n)
			if err != nil {
				t.Fatal(err)
			}
			files++
			for _, m := range bare.FindAllStringSubmatch(string(b), -1) {
				found = append(found, filepath.Base(n)+": "+m[1]+m[2])
			}
		}
	}
	if want := []string{"80-Enable-Support.ps1: icacls.exe"}; files < 8 || !slices.Equal(found, want) {
		t.Errorf("%d scripts start %q by a bare name, known is %q", files, found, want)
	}
	for line, sees := range map[string]bool{"    & git status": true, "$r = Invoke-Native winget @('x')": true, "  git -C $v add": true, "{ Invoke-Native uv @('x') }": true,
		"& $exe -NoProfile": false, "$r = Invoke-Native $git.Source @('x')": false, "# git is needed": false} {
		if bare.MatchString(line) != sees {
			t.Errorf("the search sees a bare name in %q: %v", line, !sees)
		}
	}
}
