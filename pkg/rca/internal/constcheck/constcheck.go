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

// Missing are the package's numeric constants that the function that makes its
// fingerprint does not reach: by name, through the values of the variables it names,
// or through those named in roots, such as the default parameters it is given. A
// constant with iota for a value
// is one of the names its block lists; only the first is told. A number written in a
// formula has no name, so it is not told.
func Missing(t *testing.T, dir, fingerprint string, roots ...string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	var numbers []string
	starts := map[string][]ast.Node{}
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
					starts[fingerprint] = append(starts[fingerprint], d.Body)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					value, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, v := range value.Values {
						if d.Tok == token.VAR {
							starts[value.Names[i].Name] = append(starts[value.Names[i].Name], v)
						} else if number(v) {
							numbers = append(numbers, value.Names[i].Name)
						}
					}
				}
			}
		}
	}
	named := map[string]bool{}
	var reach func(name string)
	reach = func(name string) {
		if named[name] {
			return
		}
		named[name] = true
		for _, from := range starts[name] {
			ast.Inspect(from, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					reach(id.Name)
				}
				return true
			})
		}
	}
	for _, name := range append(roots, fingerprint) {
		if starts[name] == nil {
			t.Fatalf("%s is not in %s", name, dir)
		}
		reach(name)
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
