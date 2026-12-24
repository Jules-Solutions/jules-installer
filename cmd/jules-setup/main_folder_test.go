package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// main leaves the program's own folder before anything else. No test sees that of a short-lived verb from outside, so this
// reads main.go.
func TestMainLeavesItsFolderFirst(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" || fn.Recv != nil {
			continue
		}
		if st, ok := fn.Body.List[0].(*ast.ExprStmt); ok {
			if c, ok := st.X.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "leaveOwnFolder" {
					return
				}
			}
		}
		t.Fatal("main's first statement is not leaveOwnFolder()")
	}
	t.Fatal("no func main in main.go")
}
