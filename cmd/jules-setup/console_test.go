package main

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/console"
)

// Each verb gets the console it needs in the console-subsystem release (#12
// review, finding 9; the #20 review): the window and every verb that prints
// free a console Windows opened for them alone; the terminal installer keeps
// the console it has.
func TestConsoleMode(t *testing.T) {
	window := "--" + flag.Lookup("window").Name // the flag as main defines it
	for _, tc := range []struct {
		args []string
		want console.Mode
	}{
		{nil, console.Own},
		{[]string{"--resume"}, console.Own},
		{[]string{"--tier", "1"}, console.Own},
		{[]string{"--tier=2", "--local-tools-mcp", "true", "--resume"}, console.Own},
		{[]string{"--headless"}, console.Own},
		{[]string{window}, console.None},
		{[]string{"-window"}, console.None},
		{[]string{"--window=true"}, console.None},
		{[]string{"--window=false"}, console.Own},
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
		if got := consoleMode(tc.args); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.args, got, tc.want)
		}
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
