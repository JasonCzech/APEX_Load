// Package constcheck finds the numbers of a package that its fingerprint leaves
// out. Only tests use it.
package constcheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Missing are the package's numeric constants that neither the function that
// makes its fingerprint names nor the start of one of its variables, such as the
// default parameters the fingerprint holds whole. A constant with iota for a value
// is one of the names its block lists; only the first is told.
func Missing(t *testing.T, dir, fingerprint string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	var numbers []string
	named := map[string]bool{}
	names := func(n ast.Node) {
		ast.Inspect(n, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				named[id.Name] = true
			}
			return true
		})
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name.Name == fingerprint {
					names(d.Body)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					value, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, v := range value.Values {
						if d.Tok == token.VAR {
							names(v)
						} else if number(v) {
							numbers = append(numbers, value.Names[i].Name)
						}
					}
				}
			}
		}
	}
	return slices.DeleteFunc(numbers, func(name string) bool { return named[name] })
}

// number reports whether a constant's value is worked out from a number: one of
// text, or another package's constant, is not.
func number(value ast.Expr) bool {
	found, text := false, false
	ast.Inspect(value, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.BasicLit:
			found = found || v.Kind == token.INT || v.Kind == token.FLOAT
			text = text || v.Kind == token.STRING
		case *ast.Ident:
			found = found || v.Name == "iota"
		case *ast.SelectorExpr:
			if of, ok := v.X.(*ast.Ident); ok && of.Name == "time" {
				found = true
			}
			return false
		}
		return true
	})
	return found && !text
}
