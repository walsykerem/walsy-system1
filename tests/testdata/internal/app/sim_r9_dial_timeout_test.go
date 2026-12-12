//go:build archive

package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// R9: the upstream unix dial must be bounded. An unbounded net.Dial parks a
// unixMaxConns slot, fills the sem, and stalls the accept loop so the listener
// can never close.
func TestSimR9DialTimeout(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "internal/app/main.go", nil, 0)
	if err != nil {
		// go test may already run inside the package directory.
		if f, err = parser.ParseFile(fset, "main.go", nil, 0); err != nil {
			t.Fatal(err)
		}
	}

	var unixDials, unixDialTimeouts int
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "net" {
			return true
		}
		if len(call.Args) < 2 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Value != `"unix"` {
			return true
		}
		switch sel.Sel.Name {
		case "Dial":
			unixDials++
		case "DialTimeout":
			unixDialTimeouts++
		}
		return true
	})

	if unixDials != 0 {
		t.Fatalf("main.go upstream unix dial uses unbounded net.Dial (%d)", unixDials)
	}
	if unixDialTimeouts != 1 {
		t.Fatalf("main.go upstream unix dials with net.DialTimeout = %d, want 1", unixDialTimeouts)
	}
}
