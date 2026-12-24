package main

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/console"
)

// Each verb gets the console it needs in the console-subsystem release (#12
// review, finding 9; the #20 review): the window and every verb that prints
// free a console Windows opened for them alone; the terminal installer keeps
// the console it has. On Windows the window is the default, --resume included
// (#21 review, finding 4: a console stayed open beside it).
func TestConsoleMode(t *testing.T) {
	window := "--" + flag.Lookup("window").Name // the flag as main defines it
	for _, tc := range []struct {
		args []string
		want console.Mode
	}{
		{nil, console.None},
		{[]string{"--resume"}, console.None},
		{[]string{"--tier", "1"}, console.Own},
		{[]string{"--tier=2", "--local-tools-mcp", "true", "--resume"}, console.Own},
		{[]string{"--local-tools-mcp", "true"}, console.None},
		{[]string{"--tier="}, console.None}, // no tier: main opens the window
		{[]string{"--headless"}, console.Own},
		{[]string{"--headless", "--resume"}, console.Own},
		{[]string{"--headless=false"}, console.None},
		{[]string{"--headless", window}, console.None},
		{[]string{"--headless=maybe"}, console.Attach},
		{[]string{window + "=maybe"}, console.Attach},
		{[]string{window}, console.None},
		{[]string{"-window"}, console.None},
		{[]string{"--window=true"}, console.None},
		{[]string{"--window=false"}, console.None}, // still the default
		{[]string{"--window=false", "--headless"}, console.Own},
		{[]string{"gate", "window"}, console.None},
		{[]string{"gate", "status"}, console.Attach},
		{[]string{"gate", "run"}, console.Attach},
		{[]string{"gate", "guard"}, console.Attach},
		{[]string{"gate"}, console.Attach},
		{[]string{"--yes", "--tier", "1"}, console.Own}, // started from a shortcut it would run unseen
		{[]string{"--tier", "1", "--yes"}, console.Own},
		{[]string{"--yes", "--version"}, console.Attach},
		{[]string{"--version"}, console.Attach},
		{[]string{"-v"}, console.Attach},
		{[]string{"--engine-extract"}, console.Attach},
		{[]string{"--elevated"}, console.Attach},
		{[]string{"-h"}, console.Attach},
		{[]string{"--no-such-flag"}, console.Attach},
	} {
		if got := consoleMode("windows", tc.args); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.args, got, tc.want)
		}
	}
	// Elsewhere the terminal installer is the default.
	for _, args := range [][]string{nil, {"--resume"}} {
		if got := consoleMode("darwin", args); got != console.Own {
			t.Errorf("darwin %q: %v, want %v", args, got, console.Own)
		}
	}
}

// Once main has chosen the window, the program ends with it: the terminal
// installer, which is English, never takes over from a window that did not
// open. It would have no console to draw on (consoleMode) and would hand
// go-webview2's variables to every program it starts (leaveWebView2Out).
func TestMainEndsWithTheWindow(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	text := func(n ast.Node) string {
		return string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])
	}
	found := 0
	ast.Inspect(f, func(n ast.Node) bool {
		st, ok := n.(*ast.IfStmt)
		if !ok || !strings.HasPrefix(text(st.Cond), "useWindow(") {
			return true
		}
		found++
		if len(st.Body.List) != 1 || text(st.Body.List[0]) != "os.Exit(windowMain(os.Stderr, *resumeFlag))" {
			t.Errorf("main opens the window and then does something else: %s", text(st.Body))
		}
		return true
	})
	if found != 1 {
		t.Errorf("main asks useWindow %d times, want once", found)
	}
}

// main sets up the console before anything else: before a subcommand or a
// flag writes to os.Stdout or os.Stderr, and before the window opens, so a
// console Windows opened for the program alone is freed at once. Then it
// drops go-webview2's variables and leaves the folder it lies in, before
// anything can start a program. No test
// sees a short-lived verb do either from outside, so this reads main.go.
func TestMainSetsUpTheConsoleFirst(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" || fn.Recv != nil {
			continue
		}
		want := []string{"setupConsole(os.Args[1:])", "leaveWebView2Out(os.Args[1:])", "leaveOwnFolder()"}
		if len(fn.Body.List) < len(want) {
			t.Fatal("main is empty")
		}
		for i, w := range want {
			if name, arg := callText(fn.Body.List[i]); name+"("+arg+")" != w {
				t.Errorf("main's statement %d is not %s", i+1, w)
			}
		}
		return
	}
	t.Fatal("no func main in main.go")
}

// callText is the name and the argument, if any, of a statement that only calls
// a function of this package.
func callText(st ast.Stmt) (name, arg string) {
	x, ok := st.(*ast.ExprStmt)
	if !ok {
		return "", ""
	}
	c, ok := x.X.(*ast.CallExpr)
	if !ok || len(c.Args) > 1 {
		return "", ""
	}
	id, ok := c.Fun.(*ast.Ident)
	if !ok {
		return "", ""
	}
	if len(c.Args) == 0 {
		return id.Name, ""
	}
	return id.Name, exprText(c.Args[0])
}

// exprText prints a slice of a package variable, enough for os.Args[1:].
func exprText(e ast.Expr) string {
	s, ok := e.(*ast.SliceExpr)
	if !ok || s.High != nil {
		return ""
	}
	sel, ok := s.X.(*ast.SelectorExpr)
	lo, ok2 := s.Low.(*ast.BasicLit)
	if !ok || !ok2 {
		return ""
	}
	if pkg, ok := sel.X.(*ast.Ident); ok {
		return pkg.Name + "." + sel.Sel.Name + "[" + lo.Value + ":]"
	}
	return ""
}
